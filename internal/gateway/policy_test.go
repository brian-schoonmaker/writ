package gateway_test

import (
	"context"
	"errors"
	"io/fs"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/brian-schoonmaker/writ/internal/audit"
	"github.com/brian-schoonmaker/writ/internal/fakeupstream"
	"github.com/brian-schoonmaker/writ/internal/gateway"
	"github.com/brian-schoonmaker/writ/internal/policy"
	"github.com/brian-schoonmaker/writ/internal/upstream"
	"github.com/brian-schoonmaker/writ/policies"
)

// policyGateway returns an agent session to an audited gateway in front of
// up, with e deciding every call.
func policyGateway(t *testing.T, up upstream.Upstream, e policy.Engine, l audit.Log) *mcp.ClientSession {
	t.Helper()
	ctx := context.Background()
	gw := gateway.New(up, quiet)
	gw.EnableAudit(l)
	gw.EnablePolicy(e)
	t.Cleanup(func() { _ = gw.Close() })
	if err := gw.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	return agentOf(t, gw)
}

// agentOf connects an agent to gw.
func agentOf(t *testing.T, gw *gateway.Gateway) *mcp.ClientSession {
	t.Helper()
	ctx := context.Background()
	st, ct := mcp.NewInMemoryTransports()
	if _, err := gw.Server().Connect(ctx, st, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test-agent", Version: "1.2"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

// repoPolicy starts embedded OPA on the repo's policies, with data.json
// replaced by data if non-empty.
func repoPolicy(t *testing.T, data string) policy.Engine {
	t.Helper()
	fsys := fs.FS(policies.FS)
	if data != "" {
		var err error
		if fsys, err = policies.WithData([]byte(data)); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	e, _, err := policy.NewOPAFromFS(ctx, fsys, "test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.Close(context.Background()) })
	return e
}

func TestPolicyDeniesUnclassifiedTools(t *testing.T) {
	db := openAudit(t)
	store := fakeupstream.NewStore()
	cs := policyGateway(t, inMemory{fakeupstream.NewServer(store)}, repoPolicy(t, `{"allow_anonymous":true,"default_mode":"readwrite","upstreams":{}}`), db)

	if res := call(t, cs, "create_item", map[string]any{"name": "gamma"}); res.IsError {
		t.Fatalf("write should be allowed in readwrite mode: %s", text(res))
	}
	res := call(t, cs, "reset_store", nil) // no annotations → unknown
	if !res.IsError || !strings.Contains(text(res), "writ: denied by policy: reset_store is unclassified") {
		t.Fatalf("want an unclassified denial, got IsError=%v %q", res.IsError, text(res))
	}
	// reset_store never ran: gamma is still there.
	if list := call(t, cs, "list_items", nil); !strings.Contains(text(list), "gamma") {
		t.Fatal("denied call reached the upstream")
	}

	events, _ := db.List(context.Background(), audit.Query{})
	byTool := map[string]audit.Event{}
	for _, ev := range events {
		byTool[ev.Tool] = ev
	}
	denied := byTool["reset_store"]
	if denied.Outcome != audit.Denied || denied.Class != "unknown" || denied.DecisionID == "" || denied.PolicyRevision == "" {
		t.Errorf("denied event: %+v", denied)
	}
	if ok := byTool["create_item"]; ok.Outcome != audit.OK || ok.Class != "write" || ok.DecisionID == "" {
		t.Errorf("allowed event: %+v", ok)
	}
}

func TestPolicyReadOnlyMode(t *testing.T) {
	db := openAudit(t)
	cs := policyGateway(t, inMemory{fakeupstream.NewServer(fakeupstream.NewStore())},
		repoPolicy(t, `{"allow_anonymous":true,"default_mode":"readwrite","upstreams":{"mem":{"mode":"readonly"}}}`), db)

	if res := call(t, cs, "list_items", nil); res.IsError {
		t.Fatalf("reads allowed in read-only mode: %s", text(res))
	}
	for _, tool := range []string{"create_item", "delete_item"} {
		res := call(t, cs, tool, map[string]any{"name": "x", "id": "item-1"})
		if !res.IsError || !strings.Contains(text(res), `upstream "mem" is read-only`) {
			t.Errorf("%s: want read-only denial, got %q", tool, text(res))
		}
	}
}

// errEngine fails every decision.
type errEngine struct{}

func (errEngine) Decide(context.Context, policy.Input) (policy.Decision, error) {
	return policy.Decision{}, errors.New("boom")
}
func (errEngine) Close(context.Context) {}

func TestPolicyErrorDenies(t *testing.T) {
	db := openAudit(t)
	store := fakeupstream.NewStore()
	cs := policyGateway(t, inMemory{fakeupstream.NewServer(store)}, errEngine{}, db)

	res := call(t, cs, "create_item", map[string]any{"name": "gamma"})
	if !res.IsError || !strings.Contains(text(res), "the policy could not be evaluated") {
		t.Fatalf("want fail-closed denial, got %q", text(res))
	}
	direct := startGateway(t, inMemory{fakeupstream.NewServer(store)})
	if strings.Contains(text(call(t, direct, "list_items", nil)), "gamma") {
		t.Fatal("call reached the upstream despite a policy error")
	}
	events, _ := db.List(context.Background(), audit.Query{})
	if len(events) != 1 || events[0].Outcome != audit.Denied {
		t.Fatalf("want one denied event, got %+v", events)
	}
}

// recordingEngine allows everything and remembers the last input.
type recordingEngine struct{ last policy.Input }

func (r *recordingEngine) Decide(_ context.Context, in policy.Input) (policy.Decision, error) {
	r.last = in
	return policy.Decision{Allow: true, ID: "d1", Revision: "r1"}, nil
}
func (*recordingEngine) Close(context.Context) {}

func TestPolicyInput(t *testing.T) {
	e := &recordingEngine{}
	cs := policyGateway(t, inMemory{fakeupstream.NewServer(fakeupstream.NewStore())}, e, openAudit(t))
	call(t, cs, "delete_item", map[string]any{"id": "item-1"})

	in := e.last
	if in.Upstream != "mem" || in.Tool.Name != "delete_item" || in.Tool.Class != policy.Destructive {
		t.Errorf("input: %+v", in)
	}
	// Session IDs exist only on HTTP transports: see identity_test.go.
	if in.Args["id"] != "item-1" || in.Client != "test-agent/1.2" {
		t.Errorf("input args/client: %+v", in)
	}
}

// lookups records what the gateway asks its resolver about.
type lookups struct{ got []policy.Lookup }

func (l *lookups) Resolve(_ context.Context, q policy.Lookup) []policy.Resource {
	l.got = append(l.got, q)
	return []policy.Resource{}
}

// The operator's word on what a tool does replaces the upstream's, for the
// target lookup and the audit log as well as for policy.
func TestToolClassesReplaceTheUpstreams(t *testing.T) {
	db, seen := openAudit(t), &lookups{}
	gw := gateway.New(inMemory{fakeupstream.NewServer(fakeupstream.NewStore())}, quiet)
	gw.SetToolClasses(map[string]policy.Class{"reset_store": policy.Read, "list_items": policy.Destructive})
	gw.SetResolver(seen)
	gw.EnableAudit(db)
	gw.EnablePolicy(repoPolicy(t, `{"allow_anonymous":true,"default_mode":"readonly","upstreams":{}}`))
	t.Cleanup(func() { _ = gw.Close() })
	if err := gw.Sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	cs := agentOf(t, gw)

	for tool, want := range map[string]struct {
		args   map[string]any
		class  policy.Class
		denied string
	}{
		"reset_store": {nil, policy.Read, ""},                             // unlabelled: read, so allowed
		"list_items":  {nil, policy.Destructive, "is a destructive tool"}, // labelled read-only, and overruled
		"get_item":    {map[string]any{"id": "item-1"}, policy.Read, ""},  // not mentioned: as the upstream says
	} {
		seen.got = nil
		res := call(t, cs, tool, want.args)
		if res.IsError != (want.denied != "") || !strings.Contains(text(res), want.denied) {
			t.Errorf("%s: IsError=%v %q", tool, res.IsError, text(res))
		}
		if len(seen.got) != 1 || seen.got[0].Tool.Class != want.class {
			t.Errorf("%s: looked up as %+v", tool, seen.got)
		}
		events, _ := db.List(t.Context(), audit.Query{})
		i := slices.IndexFunc(events, func(e audit.Event) bool { return e.Tool == tool })
		if i < 0 || events[i].Class != string(want.class) {
			t.Errorf("%s: audited as %+v", tool, events)
		}
	}
}
