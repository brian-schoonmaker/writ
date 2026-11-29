package rendersim_test

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/brian-schoonmaker/writ/internal/gateway"
	"github.com/brian-schoonmaker/writ/internal/render"
	"github.com/brian-schoonmaker/writ/internal/rendersim"
	"github.com/brian-schoonmaker/writ/internal/upstream"
)

const key = "rnd_test_key"

func startSim(t *testing.T) *httptest.Server {
	t.Helper()
	srv, err := rendersim.New().Server()
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(rendersim.Handler(srv, key))
	t.Cleanup(ts.Close)
	return ts
}

func connect(t *testing.T, up upstream.Upstream) *mcp.ClientSession {
	t.Helper()
	cs, err := up.Connect(context.Background())
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

func call(t *testing.T, cs *mcp.ClientSession, name string, args map[string]any) (string, bool) {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: protocol error: %v", name, err)
	}
	var b strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	return b.String(), res.IsError
}

func simUpstream(t *testing.T, url string) *render.Options {
	t.Helper()
	t.Setenv("RENDER_API_KEY", key)
	return &render.Options{Endpoint: url}
}

func TestRequiresAPIKey(t *testing.T) {
	ts := startSim(t)
	resp, err := http.Post(ts.URL, "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", resp.StatusCode)
	}
}

func TestServesRenderCatalog(t *testing.T) {
	ts := startSim(t)
	cs := connect(t, render.NewUpstream(*simUpstream(t, ts.URL)))
	cat, _ := render.LoadCatalog()

	n := 0
	for tool, err := range cs.Tools(context.Background(), nil) {
		if err != nil {
			t.Fatal(err)
		}
		n++
		_ = tool
	}
	if n != len(cat.Tools) {
		t.Fatalf("simulator lists %d tools, catalog has %d", n, len(cat.Tools))
	}
}

func TestTriggerDeployShowsUpInListDeploys(t *testing.T) {
	ts := startSim(t)
	cs := connect(t, render.NewUpstream(*simUpstream(t, ts.URL)))

	out, isErr := call(t, cs, "trigger_deploy", map[string]any{"serviceId": "srv-sim-staging-api"})
	if isErr {
		t.Fatalf("trigger_deploy: %s", out)
	}
	var dep rendersim.Deploy
	if err := json.Unmarshal([]byte(out), &dep); err != nil || dep.Status != "created" {
		t.Fatalf("unexpected deploy %q (%v)", out, err)
	}

	out, _ = call(t, cs, "list_deploys", map[string]any{"serviceId": "srv-sim-staging-api"})
	var deps []rendersim.Deploy
	_ = json.Unmarshal([]byte(out), &deps)
	if len(deps) != 2 || deps[0].ID != dep.ID {
		t.Fatalf("want the new deploy first of 2, got %s", out)
	}
}

func TestEnvVarValuesAreNotEchoed(t *testing.T) {
	ts := startSim(t)
	cs := connect(t, render.NewUpstream(*simUpstream(t, ts.URL)))
	out, isErr := call(t, cs, "update_environment_variables", map[string]any{
		"serviceId": "srv-sim-prod-api",
		"envVars":   []map[string]string{{"key": "DATABASE_PASSWORD", "value": "hunter2"}},
	})
	if isErr || strings.Contains(out, "hunter2") || !strings.Contains(out, "DATABASE_PASSWORD") {
		t.Fatalf("want keys but not values, got %q (isError=%v)", out, isErr)
	}
}

func TestErrors(t *testing.T) {
	ts := startSim(t)
	cs := connect(t, render.NewUpstream(*simUpstream(t, ts.URL)))
	tests := []struct {
		tool string
		args map[string]any
		want string
	}{
		{"trigger_deploy", map[string]any{}, `required parameter "serviceId" is missing`},
		{"get_service", map[string]any{"serviceId": "srv-nope"}, `service "srv-nope" not found`},
		{"get_metrics", map[string]any{"resourceId": "x", "metricTypes": []string{"cpu_usage"}}, "get_metrics is not simulated"},
	}
	for _, tc := range tests {
		out, isErr := call(t, cs, tc.tool, tc.args)
		if !isErr || !strings.Contains(out, tc.want) {
			t.Errorf("%s: want tool error containing %q, got %q (isError=%v)", tc.tool, tc.want, out, isErr)
		}
	}
}

// The end-to-end property of this slice: an agent with no Render key uses
// Render's tools through the gateway, which injects the key.
func TestGatewayInjectsRenderKey(t *testing.T) {
	ts := startSim(t)
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	gw := gateway.New(render.NewUpstream(*simUpstream(t, ts.URL)), quiet)
	t.Cleanup(func() { _ = gw.Close() })
	if err := gw.WaitReady(context.Background()); err != nil {
		t.Fatalf("WaitReady: %v", err)
	}

	st, ct := mcp.NewInMemoryTransports()
	if _, err := gw.Server().Connect(context.Background(), st, nil); err != nil {
		t.Fatal(err)
	}
	agent, err := mcp.NewClient(&mcp.Implementation{Name: "agent"}, nil).Connect(context.Background(), ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = agent.Close() })

	out, isErr := call(t, agent, "list_services", nil)
	if isErr || !strings.Contains(out, "srv-sim-prod-api") {
		t.Fatalf("list_services through gateway: %q (isError=%v)", out, isErr)
	}
}

func TestGatewayFailsFastOnWrongKey(t *testing.T) {
	ts := startSim(t)
	t.Setenv("RENDER_API_KEY", "wrong")
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	gw := gateway.New(render.NewUpstream(render.Options{Endpoint: ts.URL}), quiet)

	err := gw.WaitReady(context.Background()) // no deadline: must not retry forever
	if err == nil || !strings.Contains(err.Error(), "rejected the gateway's credentials") {
		t.Fatalf("want a credentials error, got %v", err)
	}
}
