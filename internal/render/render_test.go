package render_test

import (
	"context"
	"slices"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/brian-schoonmaker/writ/internal/policy"
	"github.com/brian-schoonmaker/writ/internal/render"
	"github.com/brian-schoonmaker/writ/internal/upstream"
)

func TestCatalogLoads(t *testing.T) {
	cat, err := render.LoadCatalog()
	if err != nil {
		t.Fatal(err)
	}
	if cat.Commit == "" || cat.Source != "github.com/render-oss/render-mcp-server" {
		t.Errorf("missing provenance: source=%q commit=%q", cat.Source, cat.Commit)
	}
	if len(cat.Tools) < 40 {
		t.Fatalf("catalog has only %d tools", len(cat.Tools))
	}
}

func TestCatalogToolsRegisterOnAServer(t *testing.T) {
	cat, _ := render.LoadCatalog()
	srv := mcp.NewServer(&mcp.Implementation{Name: "t"}, nil)
	for _, e := range cat.Tools {
		func() {
			defer func() {
				if r := recover(); r != nil {
					t.Errorf("tool %s does not register: %v", e.Name, r)
				}
			}()
			srv.AddTool(e.Tool(), func(_ context.Context, _ *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
				return &mcp.CallToolResult{}, nil
			})
		}()
	}
}

// These are the tools later slices write policy for. If Render renames them or
// changes their hints, this test should fail loudly after `make render-catalog`.
func TestCatalogKeyTools(t *testing.T) {
	cat, _ := render.LoadCatalog()
	byName := map[string]render.CatalogEntry{}
	for _, e := range cat.Tools {
		byName[e.Name] = e
	}

	tests := []struct {
		name        string
		readOnly    bool
		destructive bool
		required    []string
	}{
		{name: "list_services", readOnly: true},
		{name: "get_service", readOnly: true, required: []string{"serviceId"}},
		{name: "list_deploys", readOnly: true, required: []string{"serviceId"}},
		{name: "trigger_deploy", destructive: true, required: []string{"serviceId"}},
		{name: "update_environment_variables", destructive: true, required: []string{"serviceId", "envVars"}},
		{name: "approve_blueprint", destructive: true, required: []string{"blueprintId"}},
		{name: "query_render_postgres", readOnly: true, required: []string{"postgresId", "sql"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			e, ok := byName[tc.name]
			if !ok {
				t.Fatalf("%s missing from catalog", tc.name)
			}
			a := e.Annotations
			if a == nil || a.ReadOnlyHint == nil || a.DestructiveHint == nil {
				t.Fatalf("%s lacks annotations: %+v", tc.name, a)
			}
			if *a.ReadOnlyHint != tc.readOnly || *a.DestructiveHint != tc.destructive {
				t.Errorf("readOnly=%v destructive=%v, want %v %v", *a.ReadOnlyHint, *a.DestructiveHint, tc.readOnly, tc.destructive)
			}
			if !e.ParamsResolved {
				t.Errorf("parameters unresolved")
			}
			if tc.required != nil && !slices.Equal(e.Required(), tc.required) {
				t.Errorf("required = %v, want %v", e.Required(), tc.required)
			}
		})
	}
}

func TestNewUpstreamDefaults(t *testing.T) {
	up := render.NewUpstream(render.Options{})
	if up.ID != "render" || up.Endpoint != "https://mcp.render.com/mcp" {
		t.Errorf("got ID=%q Endpoint=%q", up.ID, up.Endpoint)
	}
	if up.Credentials != (upstream.EnvToken{Var: "RENDER_API_KEY"}) {
		t.Errorf("credentials = %#v", up.Credentials)
	}
}

// Every Render tool must classify; an Unknown would be denied by policy.
func TestProfileClassifiesEveryTool(t *testing.T) {
	cat, _ := render.LoadCatalog()
	p := render.Profile()
	counts := map[policy.Class]int{}
	for _, e := range cat.Tools {
		c := p.Classify(e.Tool())
		if c == policy.Unknown {
			t.Errorf("%s classifies as unknown", e.Name)
		}
		counts[c]++
	}
	t.Logf("render tools by class: %v", counts)
}

func TestProfileCorrectionsAndKeyTools(t *testing.T) {
	cat, _ := render.LoadCatalog()
	byName := map[string]render.CatalogEntry{}
	for _, e := range cat.Tools {
		byName[e.Name] = e
	}
	p := render.Profile()
	want := map[string]policy.Class{
		"list_workspaces":              policy.Read, // corrected
		"select_workspace":             policy.Read, // corrected
		"list_services":                policy.Read,
		"start_task_run":               policy.Destructive, // corrected
		"start_flow_run":               policy.Destructive, // corrected
		"create_web_service":           policy.Write,
		"trigger_deploy":               policy.Destructive,
		"update_environment_variables": policy.Destructive,
		"approve_blueprint":            policy.Destructive,
	}
	for name, c := range want {
		if got := p.Classify(byName[name].Tool()); got != c {
			t.Errorf("%s: got %s, want %s", name, got, c)
		}
	}
}
