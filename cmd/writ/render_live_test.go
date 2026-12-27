package main

import (
	"encoding/json"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/brian-schoonmaker/writ/internal/audit"
	"github.com/brian-schoonmaker/writ/internal/e2e"
	"github.com/brian-schoonmaker/writ/internal/gateway"
	"github.com/brian-schoonmaker/writ/internal/policy"
	"github.com/brian-schoonmaker/writ/internal/render"
)

// Checks against the real mcp.render.com, with a key of your own:
//
//	WRIT_LIVE_RENDER_API_KEY=rnd_... go test ./cmd/writ -run LiveRender -v
//
// They change nothing at Render: the only write is refused by Writ, and names
// a service that doesn't exist. They don't print what's in the account.
func TestLiveRender(t *testing.T) {
	key := os.Getenv("WRIT_LIVE_RENDER_API_KEY")
	if key == "" {
		t.Skip("set WRIT_LIVE_RENDER_API_KEY to run")
	}
	p := servePolicy(t)
	p.edit(t, func(_, render map[string]any) { render["mode"] = "readonly" })
	g := serveGateway(t, []string{"RENDER_API_KEY=" + key}, "-upstream-preset", "render", "-policy-config", p.config)
	agent := e2e.Connect(t, g.mcp, g.issue(t, "-agent", "live-test", "-scope", "render:read"))

	t.Run("the catalog matches", func(t *testing.T) { checkCatalog(t, g) })

	t.Run("reads reach Render", func(t *testing.T) {
		res := agent.Call("list_workspaces", "")
		workspaces := ids(res.Text, `(?:tea|usr|own)-[a-z0-9-]+`)
		if res.IsError || len(workspaces) == 0 {
			t.Fatalf("list_workspaces: error %v, %d workspaces found", res.IsError, len(workspaces))
		}
		t.Logf("%d workspaces", len(workspaces))
		// The choice has to last for the session's later calls.
		if res := agent.Call("select_workspace", `{"ownerID": "`+workspaces[0]+`"}`); res.IsError {
			t.Fatal("select_workspace failed")
		}
		if res := agent.Call("get_selected_workspace", ""); res.IsError || !strings.Contains(res.Text, workspaces[0]) {
			t.Errorf("the selected workspace was forgotten (error %v)", res.IsError)
		}
		res = agent.Call("list_services", `{"includePreviews": false}`)
		if res.IsError {
			t.Fatal("list_services failed")
		}
		services := ids(res.Text, `srv-[a-z0-9-]+`)
		t.Logf("%d services", len(services))
		if len(services) == 0 {
			t.Skip("no services, so looking up a service's environment wasn't checked")
		}
		if res := agent.Call("get_service", `{"serviceId": "`+services[0]+`"}`); res.IsError {
			t.Fatal("get_service failed")
		}
		target := lastTarget(t, g, "get_service")
		if !target.Resolved || target.Name == "" {
			t.Errorf("Writ couldn't look up the service: %q (name found: %v)", target.Error, target.Name != "")
		}
		t.Logf("the service is in an environment: %v", target.EnvironmentID != "")
	})

	t.Run("writes stop at Writ", func(t *testing.T) {
		agent.MustFail(t, "trigger_deploy", `{"serviceId": "srv-writdoesnotexist0"}`, "denied by policy")
		if target := lastTarget(t, g, "trigger_deploy"); target.Resolved || target.Error == "" {
			t.Errorf("a service that doesn't exist was looked up: %+v", target)
		}
	})

	t.Run("the key stays in the gateway", func(t *testing.T) {
		for where, text := range map[string]string{"log": g.log.String(), "audit log": g.adminGet(t, "/audit/events?limit=100")} {
			if strings.Contains(text, key) {
				t.Errorf("the key is in the %s", where)
			}
		}
	})
}

// checkCatalog compares Render's tools with internal/render/catalog.json: the
// names, and the class that policy gives each. It asks the gateway's admin API,
// since an agent is only shown what it may use.
func checkCatalog(t *testing.T, g *testGateway) {
	catalog, err := render.LoadCatalog()
	if err != nil {
		t.Fatal(err)
	}
	known := map[string]policy.Class{}
	for _, tool := range catalog.Tools {
		known[tool.Name] = render.Profile().Classify(tool.Tool())
	}
	var drift []string
	n := 0
	var offered struct{ Tools []gateway.ToolInfo }
	if err := json.Unmarshal([]byte(g.adminGet(t, "/tools")), &offered); err != nil {
		t.Fatal(err)
	}
	for _, tool := range offered.Tools {
		n++
		class := tool.Class
		if want, ok := known[tool.Name]; !ok {
			drift = append(drift, tool.Name+": only at Render, "+string(class))
		} else if class != want {
			drift = append(drift, tool.Name+": "+string(class)+" at Render, "+string(want)+" in the catalog")
		}
		delete(known, tool.Name)
	}
	for name := range known {
		drift = append(drift, name+": only in the catalog")
	}
	t.Logf("%d tools at Render, %d in the catalog", n, len(catalog.Tools))
	if slices.Sort(drift); len(drift) > 0 {
		t.Errorf("the catalog has drifted (make render-catalog RENDER_MCP_COMMIT=main):\n%s", strings.Join(drift, "\n"))
	}
}

// ids finds each ID once; Render repeats them in links.
func ids(text, pattern string) []string {
	found := regexp.MustCompile(pattern).FindAllString(text, -1)
	slices.Sort(found)
	return slices.Compact(found)
}

// lastTarget is what Writ found out about the target of the latest call.
func lastTarget(t *testing.T, g *testGateway, tool string) policy.Resource {
	t.Helper()
	var log struct{ Events []audit.Event }
	if err := json.Unmarshal([]byte(g.adminGet(t, "/audit/events?tool="+tool)), &log); err != nil {
		t.Fatal(err)
	}
	for _, e := range log.Events {
		var targets []policy.Resource
		if json.Unmarshal(e.Resources, &targets) == nil && len(targets) == 1 {
			return targets[0]
		}
	}
	t.Fatalf("no audited %s with a target", tool)
	return policy.Resource{}
}
