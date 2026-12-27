package main

import (
	"slices"
	"testing"
	"time"

	"github.com/brian-schoonmaker/writ/internal/e2e"
)

// What an agent is shown follows its token and the policy, and leaves out only
// what every call would be refused for.
func TestAgentsAreShownTheirTools(t *testing.T) {
	t.Parallel()
	p := servePolicy(t)
	g := serveRender(t, p)
	shown := func(token string) []string {
		t.Helper()
		var names []string
		for tool, err := range e2e.Connect(t, g.mcp, token).Tools(t.Context(), nil) {
			if err != nil {
				t.Fatal(err)
			}
			names = append(names, tool.Name)
		}
		return names
	}
	reader, deployer := g.issue(t, "-agent", "reader", "-scope", "render:read"), g.issue(t, "-agent", "deployer", "-scope", "render:destructive")

	if l := shown(reader); !slices.Contains(l, "list_services") || slices.Contains(l, "trigger_deploy") {
		t.Errorf("a reader sees %v", l)
	}
	// Refused in production, but not everywhere.
	if l := shown(deployer); !slices.Contains(l, "list_services") || !slices.Contains(l, "trigger_deploy") {
		t.Errorf("a deployer sees %v", l)
	}
	if l := shown(""); len(l) != 0 {
		t.Errorf("without a token: %v", l)
	}
	g.logged(t, `shown none.*callers without a token.*requires a Writ agent token`)
	// Not being shown a tool isn't what stops the agent.
	e2e.Connect(t, g.mcp, reader).MustFail(t, "trigger_deploy", `{"serviceId":"srv-sim-staging-api"}`, "(it grants: render:read)")

	p.edit(t, func(_, render map[string]any) { render["mode"] = "readonly" })
	e2e.Eventually(t, 20*time.Second, "the new policy", func() bool { return !slices.Contains(shown(deployer), "trigger_deploy") })
}
