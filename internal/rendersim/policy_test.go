package rendersim_test

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/brian-schoonmaker/writ/internal/audit"
	"github.com/brian-schoonmaker/writ/internal/gateway"
	"github.com/brian-schoonmaker/writ/internal/lab"
	"github.com/brian-schoonmaker/writ/internal/policy"
	"github.com/brian-schoonmaker/writ/internal/render"
	"github.com/brian-schoonmaker/writ/policies"
)

// renderGateway wires the full Render path: simulator, Render adapter,
// profile, resolver, the repo's policies on embedded OPA, and an audit log.
func renderGateway(t *testing.T) (*mcp.ClientSession, *audit.SQLite) {
	t.Helper()
	ctx := context.Background()
	ts := startSim(t)

	octx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	// The agent below has no token; who may call is tested elsewhere.
	settings, err := lab.PolicyData(lab.PolicySpec{Data: map[string]any{"allow_anonymous": true}})
	if err != nil {
		t.Fatal(err)
	}
	fsys, err := policies.WithData(settings)
	if err != nil {
		t.Fatal(err)
	}
	engine, _, err := policy.NewOPAFromFS(octx, fsys, "test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { engine.Close(context.Background()) })

	db, err := audit.Open(filepath.Join(t.TempDir(), "audit.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	gw := gateway.New(render.NewUpstream(*simUpstream(t, ts.URL)), slog.New(slog.NewTextHandler(io.Discard, nil)))
	gw.SetProfile(render.Profile())
	gw.SetResolver(render.NewResolver(30 * time.Second))
	gw.EnableAudit(db)
	gw.EnablePolicy(engine)
	t.Cleanup(func() { _ = gw.Close() })
	if err := gw.WaitReady(ctx); err != nil {
		t.Fatal(err)
	}
	st, ct := mcp.NewInMemoryTransports()
	if _, err := gw.Server().Connect(ctx, st, nil); err != nil {
		t.Fatal(err)
	}
	agent, err := mcp.NewClient(&mcp.Implementation{Name: "agent"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = agent.Close() })
	return agent, db
}

func TestProtectedEnvironments(t *testing.T) {
	agent, db := renderGateway(t)

	tests := []struct {
		tool, service string
		args          map[string]any
		wantDenied    string // substring of the denial, "" if allowed
	}{
		{"trigger_deploy", "srv-sim-staging-api", nil, ""},
		{"trigger_deploy", "srv-sim-prod-api", nil, `service srv-sim-prod-api (api-production) is in protected environment "production"; trigger_deploy is destructive`},
		{"update_environment_variables", "srv-sim-prod-worker", map[string]any{"envVars": []map[string]string{{"key": "A", "value": "b"}}}, `protected environment "production"`},
		{"update_environment_variables", "srv-sim-staging-api", map[string]any{"envVars": []map[string]string{{"key": "A", "value": "b"}}}, ""},
		{"list_deploys", "srv-sim-prod-api", nil, ""},
		{"get_service", "srv-sim-prod-api", nil, ""},
		{"trigger_deploy", "srv-does-not-exist", nil, "could not determine the environment of service srv-does-not-exist"},
		// Destructive tools that don't name a service could change production.
		{"approve_blueprint", "", map[string]any{"blueprintId": "exs-1"}, "could not determine the environment of blueprint exs-1"},
		{"update_blueprint", "", map[string]any{"blueprintId": "exs-1", "name": "x"}, "could not determine the environment of blueprint exs-1"},
		// Naming a harmless service as well doesn't change that.
		{"approve_blueprint", "srv-sim-staging-api", map[string]any{"blueprintId": "exs-1"}, "could not determine the environment of blueprint exs-1"},
		{"cancel_flow_run", "srv-sim-staging-api", nil, "Writ doesn't know this tool to act on the service"},
		{"cancel_flow_run", "", nil, "the call names no serviceId"},
		{"start_task_run", "", nil, "the call names no serviceId"}, // runs code, though Render doesn't call it destructive
		{"trigger_deploy", "", nil, "the call names no serviceId"},
	}
	for _, tc := range tests {
		args := map[string]any{}
		if tc.service != "" {
			args["serviceId"] = tc.service
		}
		for k, v := range tc.args {
			args[k] = v
		}
		out, isErr := call(t, agent, tc.tool, args)
		switch {
		case tc.wantDenied == "" && isErr:
			t.Errorf("%s %s: want allowed, got %q", tc.tool, tc.service, out)
		case tc.wantDenied != "" && (!isErr || !strings.Contains(out, "writ: denied by policy: ") || !strings.Contains(out, tc.wantDenied)):
			t.Errorf("%s %s: want denial containing %q, got %q", tc.tool, tc.service, tc.wantDenied, out)
		}
	}

	// The production deploy never reached the simulator.
	out, _ := call(t, agent, "list_deploys", map[string]any{"serviceId": "srv-sim-prod-api"})
	var deps []map[string]any
	_ = json.Unmarshal([]byte(out), &deps)
	if len(deps) != 1 {
		t.Errorf("production has %d deploys, want only the seeded one", len(deps))
	}

	// The audit log records the resources each decision considered.
	denied, _ := db.List(context.Background(), audit.Query{Outcome: audit.Denied})
	if len(denied) != 10 {
		t.Fatalf("want 10 denied events, got %d", len(denied))
	}
	var res []policy.Resource
	if err := json.Unmarshal(denied[0].Resources, &res); err != nil || len(res) != 1 ||
		res[0].ID != "srv-sim-prod-api" || res[0].EnvironmentID != "evm-sim-production" {
		t.Errorf("resources in audit: %s (%v)", denied[0].Resources, err)
	}
}
