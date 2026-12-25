package main

import (
	"os"
	"testing"

	"github.com/brian-schoonmaker/writ/internal/e2e"
	"github.com/brian-schoonmaker/writ/internal/render"
)

// Read-only checks against the real mcp.render.com, with a key of your own:
//
//	WRIT_LIVE_RENDER_API_KEY=rnd_... go test ./cmd/writ -run LiveRender -v
func TestLiveRender(t *testing.T) {
	key := os.Getenv("WRIT_LIVE_RENDER_API_KEY")
	if key == "" {
		t.Skip("set WRIT_LIVE_RENDER_API_KEY to run")
	}
	g := serveGateway(t, []string{"RENDER_API_KEY=" + key}, "-upstream-preset", "render", "-policy-config", servePolicy(t).config)
	agent := e2e.Connect(t, g.mcp, g.issue(t, "-agent", "live-test", "-scope", "render:read"))
	agent.MustCall(t, "list_workspaces", "")

	catalog, err := render.LoadCatalog()
	if err != nil {
		t.Fatal(err)
	}
	drift := map[string]string{}
	for _, tool := range catalog.Tools {
		drift[tool.Name] = "in the catalog only"
	}
	for tool, err := range agent.Tools(t.Context(), nil) {
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := drift[tool.Name]; ok {
			delete(drift, tool.Name)
		} else {
			drift[tool.Name] = "at Render only"
		}
	}
	if len(drift) > 0 {
		t.Errorf("the catalog has drifted (make render-catalog): %v", drift)
	}
}
