package main

import (
	"encoding/json"
	"path/filepath"
	"regexp"
	"testing"

	"github.com/brian-schoonmaker/writ/internal/e2e"
	"github.com/brian-schoonmaker/writ/internal/replay"
)

func TestPolicyReplay(t *testing.T) {
	t.Parallel()
	g := serveRender(t, servePolicy(t), "-agent-calls-per-minute", "4")
	const production = `{"serviceId":"srv-sim-prod-api"}`
	bot := e2e.Connect(t, g.mcp, g.issue(t, "-agent", "deploy-bot", "-for", "alice", "-scope", "render:destructive"))
	bot.MustCall(t, "list_services", "")
	bot.MustCall(t, "trigger_deploy", stagingAPI)
	bot.MustCall(t, "trigger_deploy", stagingAPI)
	bot.MustFail(t, "trigger_deploy", production, "protected environment")
	bot.MustFail(t, "list_services", "", "too many calls")
	e2e.Connect(t, g.mcp, "").MustFail(t, "list_services", "", "anonymous calls are not allowed")

	// The policy they were decided by, then two others.
	edited := servePolicy(t)
	run := func(args ...string) string {
		return g.ok(t, append([]string{"policy", "replay", "-dir", edited.dir}, args...)...)
	}
	e2e.Contains(t, run(), "5 calls from", "Every one comes out the same", "Left out: 1 call that no policy decided")

	edited.edit(t, func(_, render map[string]any) { render["mode"] = "readonly" })
	out := run()
	e2e.Contains(t, out, "3 the same, 2 different")
	if !regexp.MustCompile(`(?m)^allowed +denied +2 +deploy-bot for alice +trigger_deploy .*read-only`).MatchString(out) {
		t.Errorf("no row for the deploys:\n%s", out)
	}

	edited.edit(t, func(_, render map[string]any) { delete(render, "mode"); askForProduction(nil, render) })
	settings := filepath.Join(t.TempDir(), "s.json")
	writeFile(t, settings, `{"allow_anonymous": true}`)
	var rep replay.Report
	if err := json.Unmarshal([]byte(run("-json", "-settings", settings)), &rep); err != nil {
		t.Fatal(err)
	}
	if len(rep.Changes) != 2 || rep.Same != 3 || rep.Revision == "" ||
		rep.Changes[0].Now != replay.Approval || rep.Changes[0].Then != replay.Denied || rep.Changes[0].Tool != "trigger_deploy" ||
		rep.Changes[1].Now != replay.Allowed || rep.Changes[1].Agent != "" {
		t.Errorf("%+v", rep)
	}
}
