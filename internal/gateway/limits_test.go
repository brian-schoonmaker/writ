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
