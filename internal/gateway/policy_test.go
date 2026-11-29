package gateway_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/brian-schoonmaker/writ/internal/audit"
	"github.com/brian-schoonmaker/writ/internal/fakeupstream"
	"github.com/brian-schoonmaker/writ/internal/gateway"
	"github.com/brian-schoonmaker/writ/internal/policy"
	"github.com/brian-schoonmaker/writ/internal/upstream"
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
	dir := t.TempDir()
	for _, f := range []string{"writ/authz.rego", "writ/data.json", "system/log/mask.rego"} {
		b, err := os.ReadFile(filepath.Join("../../policies", f))
		if err != nil {
			t.Fatal(err)
		}
		if f == "writ/data.json" && data != "" {
			b = []byte(data)
		}
		_ = os.MkdirAll(filepath.Join(dir, filepath.Dir(f)), 0o755)
		if err := os.WriteFile(filepath.Join(dir, f), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	tarball, _, err := policy.BuildBundle(dir)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "bundle.tar.gz")
	_ = os.WriteFile(path, tarball, 0o600)

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	e, err := policy.NewOPA(ctx, []byte("bundles:\n  writ:\n    resource: file://"+path+"\n"), "test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.Close(context.Background()) })
	return e
}

func TestPolicyDeniesUnclassifiedTools(t *testing.T) {
	db := openAudit(t)
	store := fakeupstream.NewStore()
	cs := policyGateway(t, inMemory{fakeupstream.NewServer(store)}, repoPolicy(t, ""), db)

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
	// Session IDs exist only on HTTP transports; slice-04.sh checks them.
	if in.Args["id"] != "item-1" || in.Client != "test-agent/1.2" {
		t.Errorf("input args/client: %+v", in)
	}
}
