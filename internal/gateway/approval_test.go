package gateway_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/brian-schoonmaker/writ/internal/approval"
	"github.com/brian-schoonmaker/writ/internal/audit"
	"github.com/brian-schoonmaker/writ/internal/fakeupstream"
	"github.com/brian-schoonmaker/writ/internal/gateway"
	"github.com/brian-schoonmaker/writ/internal/policy"
)

// approvalEngine requires approval for delete_item and allows the rest.
type approvalEngine struct{ timeout time.Duration }

func (e approvalEngine) Decide(_ context.Context, in policy.Input) (policy.Decision, error) {
	if in.Tool.Name == "delete_item" {
		return policy.Decision{RequireApproval: true, ApprovalTimeout: e.timeout, Reasons: []string{"deletes need a human"}, ID: "d1"}, nil
	}
	return policy.Decision{Allow: true, ID: "d0"}, nil
}
func (approvalEngine) Close(context.Context) {}

func approvalGateway(t *testing.T, store *approval.Store, timeout time.Duration) (*mcp.ClientSession, *audit.SQLite, *fakeupstream.Store) {
	t.Helper()
	ctx := context.Background()
	db := openAudit(t)
	items := fakeupstream.NewStore()
	gw := gateway.New(inMemory{fakeupstream.NewServer(items)}, quiet)
	gw.EnableAudit(db)
	gw.EnablePolicy(approvalEngine{timeout: timeout})
	if store != nil {
		gw.EnableApprovals(store, time.Minute, time.Hour)
	}
	t.Cleanup(func() { _ = gw.Close() })
	if err := gw.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	st, ct := mcp.NewInMemoryTransports()
	if _, err := gw.Server().Connect(ctx, st, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "agent"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs, db, items
}

// resolveWhenPending approves or denies the first request that appears.
func resolveWhenPending(t *testing.T, s *approval.Store, approve bool, comment string) {
	t.Helper()
	go func() {
		for range 200 {
			if p := s.List(approval.Pending); len(p) > 0 {
				_, _ = s.ResolveVia(p[0].ID, approve, "alice", comment, approval.ViaSSO)
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()
}

func TestApprovedCallIsForwarded(t *testing.T) {
	store := approval.NewStore()
	cs, db, _ := approvalGateway(t, store, time.Minute)
	resolveWhenPending(t, store, true, "")

	res := call(t, cs, "delete_item", map[string]any{"id": "item-1"})
	if res.IsError {
		t.Fatalf("approved call failed: %s", text(res))
	}
	if strings.Contains(text(call(t, cs, "list_items", nil)), "item-1") {
		t.Error("item-1 should have been deleted after approval")
	}
	events, _ := db.List(context.Background(), audit.Query{Tool: "delete_item"})
	if len(events) != 1 || events[0].Outcome != audit.OK || events[0].Approver != "alice" || !strings.HasPrefix(events[0].ApprovalID, "apr-") {
		t.Fatalf("audit: %+v", events)
	}
}

func TestDeniedCallIsNotForwarded(t *testing.T) {
	store := approval.NewStore()
	cs, db, _ := approvalGateway(t, store, time.Minute)
	resolveWhenPending(t, store, false, "not during the freeze")

	res := call(t, cs, "delete_item", map[string]any{"id": "item-1"})
	if !res.IsError || !strings.Contains(text(res), "denied by alice: not during the freeze") {
		t.Fatalf("want a human denial, got %q", text(res))
	}
	if !strings.Contains(text(call(t, cs, "list_items", nil)), "item-1") {
		t.Error("denied delete reached the upstream")
	}
	events, _ := db.List(context.Background(), audit.Query{Tool: "delete_item"})
	if len(events) != 1 || events[0].Outcome != audit.Denied || events[0].Approver != "alice" {
		t.Fatalf("audit: %+v", events)
	}
}

func TestUnansweredApprovalTimesOut(t *testing.T) {
	store := approval.NewStore()
	cs, _, _ := approvalGateway(t, store, 100*time.Millisecond)
	res := call(t, cs, "delete_item", map[string]any{"id": "item-1"})
	if !res.IsError || !strings.Contains(text(res), "timed out after 100ms") {
		t.Fatalf("want a timeout denial, got %q", text(res))
	}
	if !strings.Contains(text(call(t, cs, "list_items", nil)), "item-1") {
		t.Error("timed-out delete reached the upstream")
	}
}

func TestNoApprovalChannelDenies(t *testing.T) {
	cs, _, _ := approvalGateway(t, nil, time.Minute)
	res := call(t, cs, "delete_item", map[string]any{"id": "item-1"})
	if !res.IsError || !strings.Contains(text(res), "no approval channel") {
		t.Fatalf("want a denial, got %q", text(res))
	}
}

func TestApprovalRequestCarriesContext(t *testing.T) {
	store := approval.NewStore()
	cs, _, _ := approvalGateway(t, store, time.Minute)
	got := make(chan approval.Request, 1)
	go func() {
		for range 200 {
			if p := store.List(approval.Pending); len(p) > 0 {
				got <- p[0]
				_, _ = store.ResolveVia(p[0].ID, false, "alice", "", approval.ViaSSO)
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()
	call(t, cs, "delete_item", map[string]any{"id": "item-1", "password": "pw"})
	r := <-got
	if r.Tool != "delete_item" || r.Upstream != "mem" || r.Client != "agent" || r.Reasons[0] != "deletes need a human" {
		t.Errorf("request: %+v", r)
	}
	if strings.Contains(string(r.Args), "pw") || len(r.Hidden) != 1 || r.Hidden[0] != "password" {
		t.Errorf("secrets must be left out, and the approver told: args %s, hidden %v", r.Args, r.Hidden)
	}
}

// Nobody is asked to approve arguments that can't be shown to them.
func TestUnreadableArgumentsAreNotPutUpForApproval(t *testing.T) {
	store := approval.NewStore()
	cs, _, _ := approvalGateway(t, store, time.Minute)
	res := call(t, cs, "delete_item", map[string]any{"id": "item-1", "note": strings.Repeat("x", audit.MaxReviewBytes)})
	if !res.IsError || !strings.Contains(text(res), "too long to show an approver in full") {
		t.Fatalf("want a denial, got %.200q", text(res))
	}
	if n := len(store.List("")); n != 0 {
		t.Errorf("%d approval requests created", n)
	}
}
