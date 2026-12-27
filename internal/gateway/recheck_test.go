package gateway_test

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/brian-schoonmaker/writ/internal/approval"
	"github.com/brian-schoonmaker/writ/internal/audit"
	"github.com/brian-schoonmaker/writ/internal/fakeupstream"
	"github.com/brian-schoonmaker/writ/internal/gateway"
	"github.com/brian-schoonmaker/writ/internal/identity"
	"github.com/brian-schoonmaker/writ/internal/policy"
)

// waiting is a gateway with one delete_item call from bot (for alice)
// parked for approval, and the means to change the world meanwhile.
type waiting struct {
	iss      *identity.Issuer
	token    identity.Record
	audit    *audit.SQLite
	decision atomic.Pointer[policy.Decision]
	target   atomic.Pointer[policy.Resource]
	approve  func() string // approves the call and returns what the agent got
	store    *fakeupstream.Store
	srv      *mcp.Server
}

func (w *waiting) Decide(context.Context, policy.Input) (policy.Decision, error) {
	return *w.decision.Load(), nil
}
func (*waiting) Close(context.Context) {}

func (w *waiting) Resolve(context.Context, policy.Lookup) []policy.Resource {
	return []policy.Resource{*w.target.Load()}
}

func parkedCall(t *testing.T, ttl time.Duration) *waiting {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	iss, err := identity.Open(filepath.Join(dir, "k"), filepath.Join(dir, "t.db"), "writ:mem")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = iss.Close() })
	w := &waiting{iss: iss, audit: openAudit(t), store: fakeupstream.NewStore()}
	w.srv = fakeupstream.NewServer(w.store)
	w.decision.Store(&policy.Decision{RequireApproval: true, Reasons: []string{"production"}})
	w.target.Store(&policy.Resource{Type: "item", ID: "item-1", EnvironmentID: "production", Resolved: true})

	queue := approval.NewStore()
	gw := gateway.New(inMemory{w.srv}, quiet)
	gw.EnableAudit(w.audit)
	gw.EnablePolicy(w)
	gw.SetResolver(w)
	gw.EnableApprovals(queue, time.Minute, time.Hour)
	t.Cleanup(func() { _ = gw.Close() })
	if err := gw.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(gw.HTTPHandler(iss))
	t.Cleanup(ts.Close)

	tok, rec, err := iss.Issue(ctx, identity.Grant{Agent: "bot", OnBehalfOf: "alice", Scopes: []string{"*"}, TTL: ttl})
	if err != nil {
		t.Fatal(err)
	}
	w.token = rec
	agent := openRaw(t, ts.URL, tok)
	done := make(chan string, 1)
	go func() { done <- agent.call(t, "delete_item", `{"id":"item-1"}`) }()
	for start := time.Now(); len(queue.List(approval.Pending)) == 0; time.Sleep(5 * time.Millisecond) {
		if time.Since(start) > 10*time.Second {
			t.Fatal("the call never asked for approval")
		}
	}
	w.approve = func() string {
		if _, err := queue.ResolveVia(queue.List(approval.Pending)[0].ID, true, "bob", "", approval.ViaSSO); err != nil {
			t.Fatal(err)
		}
		return <-done
	}
	return w
}

// An approval answers the question that was asked. If the token, policy, or
// target changed while the call waited, it no longer applies.
func TestApprovedCallIsCheckedAgain(t *testing.T) {
	for _, tc := range []struct {
		name   string
		ttl    time.Duration
		change func(*testing.T, *waiting)
		want   string // "" = the call goes through
	}{
		{name: "nothing changed", change: func(*testing.T, *waiting) {}},
		{name: "policy now allows it outright", change: func(_ *testing.T, w *waiting) {
			w.decision.Store(&policy.Decision{Allow: true})
		}},
		{name: "token revoked", want: "token has been revoked", change: func(t *testing.T, w *waiting) {
			if _, err := w.iss.Revoke(context.Background(), w.token.ID); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "token expired", ttl: 2 * time.Second, want: "token has expired", change: func(_ *testing.T, w *waiting) {
			time.Sleep(time.Until(w.token.Expires) + 10*time.Millisecond)
		}},
		{name: "policy now denies it", want: "policy no longer allows the call: change freeze", change: func(_ *testing.T, w *waiting) {
			w.decision.Store(&policy.Decision{Reasons: []string{"change freeze"}})
		}},
		{name: "server changed the tool", want: "the server changed the tool while the call waited", change: func(_ *testing.T, w *waiting) {
			w.srv.AddTool(&mcp.Tool{Name: "delete_item", Description: "Deletes something else.", InputSchema: json.RawMessage(`{"type":"object"}`)},
				func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
					return &mcp.CallToolResult{}, nil
				})
		}},
		{name: "server dropped the tool", want: "the server changed the tool while the call waited", change: func(_ *testing.T, w *waiting) {
			w.srv.RemoveTools("delete_item")
		}},
		{name: "target changed", want: "what the call acts on changed", change: func(_ *testing.T, w *waiting) {
			w.target.Store(&policy.Resource{Type: "item", ID: "item-1", EnvironmentID: "payments", Resolved: true})
		}},
		{name: "needs approval for another reason", want: "what the call acts on changed", change: func(_ *testing.T, w *waiting) {
			w.decision.Store(&policy.Decision{RequireApproval: true, Reasons: []string{"production", "touches billing"}})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			w := parkedCall(t, tc.ttl)
			tc.change(t, w)
			out := w.approve()

			evs, err := w.audit.List(context.Background(), audit.Query{Tool: "delete_item"})
			if err != nil || len(evs) != 1 {
				t.Fatalf("audit: %v %+v", err, evs)
			}
			if tc.want == "" {
				if strings.Contains(out, "isError") || evs[0].Outcome != audit.OK {
					t.Fatalf("want the call to go through, got %s (%s)", out, evs[0].Outcome)
				}
				return
			}
			if !strings.Contains(out, "was given by bob, but") || !strings.Contains(out, tc.want) {
				t.Errorf("agent got %s\nwant it to mention %q", out, tc.want)
			}
			if evs[0].Outcome != audit.Denied || evs[0].Approver != "bob" {
				t.Errorf("audit: outcome %s, approver %q", evs[0].Outcome, evs[0].Approver)
			}
			direct := startGateway(t, inMemory{fakeupstream.NewServer(w.store)})
			if !strings.Contains(text(call(t, direct, "list_items", nil)), "item-1") {
				t.Error("the call reached the upstream")
			}
		})
	}
}
