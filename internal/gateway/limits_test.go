package gateway_test

import (
	"context"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/brian-schoonmaker/writ/internal/approval"
	"github.com/brian-schoonmaker/writ/internal/audit"
	"github.com/brian-schoonmaker/writ/internal/fakeupstream"
	"github.com/brian-schoonmaker/writ/internal/gateway"
	"github.com/brian-schoonmaker/writ/internal/identity"
)

// A limit follows the agent and the person it acts for, not the token or the
// session, which an agent can have many of.
func TestCallLimitIsPerAgent(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	iss, err := identity.Open(filepath.Join(dir, "k"), filepath.Join(dir, "t.db"), "writ:mem")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = iss.Close() })
	db := openAudit(t)
	gw := gateway.New(inMemory{fakeupstream.NewServer(fakeupstream.NewStore())}, quiet)
	gw.EnableAudit(db)
	gw.SetLimits(gateway.Limits{CallsPerMinute: 2})
	t.Cleanup(func() { _ = gw.Close() })
	if err := gw.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(gw.HTTPHandler(iss))
	t.Cleanup(ts.Close)
	session := func(agent, person string) *rawSession {
		tok, _, err := iss.Issue(ctx, identity.Grant{Agent: agent, OnBehalfOf: person, Scopes: []string{"*"}})
		if err != nil {
			t.Fatal(err)
		}
		return openRaw(t, ts.URL, tok)
	}
	const limited = "too many calls: the limit is 2 a minute for "

	// A tool that doesn't exist counts too.
	session("bot", "alice").call(t, "list_items", `{}`)
	session("bot", "alice").call(t, "no_such_tool", `{}`)
	if out := session("bot", "alice").call(t, "create_item", `{"name":"x"}`); !strings.Contains(out, limited+"bot for alice; try again in 30s") {
		t.Errorf("third call: %s", out)
	}
	evs, err := db.List(ctx, audit.Query{Tool: "create_item"})
	if err != nil || len(evs) != 1 || evs[0].Outcome != audit.Denied || !strings.Contains(evs[0].Error, limited) || evs[0].Class != "write" {
		t.Errorf("audit: %+v %v", evs, err)
	}

	for _, other := range []*rawSession{session("bot", "bob"), session("bot", ""), session("other", "alice"), openRaw(t, ts.URL, "")} {
		if out := other.call(t, "list_items", `{}`); strings.Contains(out, limited) {
			t.Errorf("someone else's calls were counted: %s", out)
		}
	}
	// Without a token there's no telling callers apart.
	openRaw(t, ts.URL, "").call(t, "list_items", `{}`)
	if out := openRaw(t, ts.URL, "").call(t, "list_items", `{}`); !strings.Contains(out, limited+"callers without a token") {
		t.Errorf("third anonymous call: %s", out)
	}
}

// A flood of refused calls is one record a minute with a count, and names the
// caller makes up are cut, so neither fills the disk.
func TestFloodsDoNotFillTheAuditLog(t *testing.T) {
	ctx := context.Background()
	db := openAudit(t)
	gw := gateway.New(inMemory{fakeupstream.NewServer(fakeupstream.NewStore())}, quiet)
	gw.EnableAudit(db)
	gw.SetLimits(gateway.Limits{CallsPerMinute: 2})
	t.Cleanup(func() { _ = gw.Close() })
	if err := gw.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(gw.HTTPHandler(nil))
	t.Cleanup(ts.Close)

	s := openRaw(t, ts.URL, "")
	s.call(t, strings.Repeat("n", 100_000), `{}`)
	s.call(t, "list_items", `{}`)
	for range 20 {
		if out := s.call(t, "list_items", `{}`); !strings.Contains(out, "too many calls") {
			t.Fatalf("over the limit: %s", out)
		}
	}
	evs, err := db.List(ctx, audit.Query{})
	if err != nil || len(evs) != 3 || evs[2].Outcome != audit.Denied {
		t.Fatalf("%d events, want the two calls and one refusal: %+v %v", len(evs), evs, err)
	}
	if n := len(evs[0].Tool); n > 210 {
		t.Errorf("the tool's name is %d bytes in the log", n)
	}

	// Sessions have a count of their own, and those refused aren't kept. Some
	// more are allowed by the time the limit is reached.
	opened, refused := 1, ""
	for refused == "" && opened < 2000 {
		h, out := (&rawSession{url: ts.URL}).post(t, initialize)
		if strings.Contains(out, `"error"`) {
			refused = out
		} else if h.Get("Mcp-Session-Id") != "" {
			opened++
		}
	}
	if opened < 300 || !strings.Contains(refused, "too many new sessions: the limit is 300 a minute for callers without a token") {
		t.Errorf("after %d sessions: %s", opened, refused)
	}
	n := 0
	for range gw.Server().Sessions() {
		n++
	}
	if n != opened {
		t.Errorf("%d sessions open, want %d", n, opened)
	}
}

// An agent can't bury approvers in requests, not even by hanging up on them.
func TestWaitingApprovalsAreLimited(t *testing.T) {
	store := approval.NewStore()
	gw := gateway.New(inMemory{fakeupstream.NewServer(fakeupstream.NewStore())}, quiet)
	gw.EnablePolicy(approvalEngine{timeout: time.Minute})
	gw.EnableApprovals(store, time.Minute, time.Hour)
	gw.SetLimits(gateway.Limits{WaitingApprovals: 2})
	cs := agentOf(t, gw)

	pending := func(n int) []approval.Request {
		t.Helper()
		for start := time.Now(); ; time.Sleep(5 * time.Millisecond) {
			if p := store.List(approval.Pending); len(p) == n {
				return p
			} else if time.Since(start) > 10*time.Second {
				t.Fatalf("%d requests waiting, want %d", len(p), n)
			}
		}
	}
	ask := func(ctx context.Context) <-chan struct{} {
		done := make(chan struct{})
		go func() {
			defer close(done)
			_, _ = cs.CallTool(ctx, &mcp.CallToolParams{Name: "delete_item", Arguments: map[string]any{"id": "item-1"}})
		}()
		return done
	}
	refused := func(when string) {
		t.Helper()
		if out := text(call(t, cs, "delete_item", map[string]any{"id": "item-1"})); !strings.Contains(out, "the limit is 2 waiting requests") {
			t.Fatalf("%s: %s", when, out)
		}
	}

	ctx, hangUp := context.WithCancel(context.Background())
	first := ask(ctx)
	pending(1)
	second := ask(context.Background())
	pending(2)
	refused("two waiting")
	if out := text(call(t, cs, "list_items", nil)); !strings.Contains(out, "item-1") {
		t.Errorf("a call that needs no approval: %s", out)
	}

	hangUp()
	<-first
	left := pending(1)
	refused("one waiting, one abandoned")

	if _, err := store.ResolveVia(left[0].ID, false, "alice", "", approval.ViaSSO); err != nil {
		t.Fatal(err)
	}
	<-second
	third := ask(context.Background())
	if _, err := store.ResolveVia(pending(1)[0].ID, true, "alice", "", approval.ViaSSO); err != nil {
		t.Fatal(err)
	}
	<-third
	if n := len(store.List("")); n != 3 {
		t.Errorf("approvers were asked %d times", n)
	}
}
