package main

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/brian-schoonmaker/writ/internal/e2e"
)

// Every scenario in scenarios/ runs in internal/lab's tests; this checks the
// command around them.
func TestScenarioRun(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.CopyFS(filepath.Join(dir, "scenarios"), os.DirFS("../../scenarios")); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) output { return writ(t, dir, nil, append([]string{"scenario", "run"}, args...)...) }

	out := run("scenarios/01-scoped-tokens.yaml", "scenarios/02-sso-approval.yaml")
	if out.code != 0 {
		t.Errorf("exit %d", out.code)
	}
	e2e.Contains(t, out.stdout, "2 of 2 scenarios passed.")
	e2e.Contains(t, run("-json", "scenarios/02-sso-approval.yaml").stdout, `"passed":`, `"approver":`)

	const wrong = `apiVersion: writ.dev/v1alpha1
kind: Scenario
name: wrong
setup: setups/render-dev.yaml
steps:
  - call: {agent: deploy-bot, tool: trigger_deploy, args: {serviceId: srv-sim-prod-api}}
    expect: {outcome: ok}
`
	for name, tc := range map[string]struct{ yaml, want string }{
		"wrong":    {wrong, `want "ok", got "denied"`},
		"typo":     {strings.Replace(wrong, "expect:", "expcet:", 1), `unknown field "expcet"`},
		"no-setup": {strings.Replace(wrong, "render-dev", "missing", 1), "setups/missing.yaml"},
	} {
		path := filepath.Join("scenarios", name+".yaml")
		writeFile(t, filepath.Join(dir, path), tc.yaml)
		if out := run(path); out.code != 1 {
			t.Errorf("%s: exit %d", name, out.code)
		} else {
			e2e.Contains(t, out.stdout+out.stderr, tc.want)
		}
	}
}

func TestLabServesAWorkspace(t *testing.T) {
	t.Parallel()
	dir, addr := t.TempDir(), freeAddr(t)
	if err := os.CopyFS(filepath.Join(dir, "ws"), os.DirFS("../../scenarios")); err != nil {
		t.Fatal(err)
	}
	base := "http://" + addr
	startWrit(t, dir, nil, base+"/api/v1/health", "lab", "-listen", addr, "-dir", "ws")
	code, body := e2e.Get(t, e2e.NewClient(), base+"/api/v1/scenarios")
	if code != http.StatusOK {
		t.Errorf("scenarios: %d", code)
	}
	e2e.Contains(t, body, "sso-approval")

	req, _ := http.NewRequest(http.MethodPut, base+"/api/v1/setups/mine", strings.NewReader(
		`{"apiVersion":"writ.dev/v1alpha1","kind":"Setup","name":"mine","upstream":{"kind":"render-sim"}}`))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Errorf("save a setup: %s", resp.Status)
	}
	e2e.Contains(t, readFile(t, filepath.Join(dir, "ws", "setups", "mine.yaml")), "kind: Setup")
}

// Real servers listed at startup run as commands, with only the variables
// they're given; setups name them. The command line can use the same file.
func TestListedServerRunsAsACommand(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	dump := filepath.Join(dir, "env")
	writeFile(t, filepath.Join(dir, "servers.yaml"), `servers:
  - name: notes
    command: ["`+os.Args[0]+`", `+stdioFake+`]
    env: [`+dumpEnvTo+`]
`)
	if err := os.MkdirAll(filepath.Join(dir, "ws", "setups"), 0o750); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "ws", "setups", "notes.yaml"), `apiVersion: writ.dev/v1alpha1
kind: Setup
name: notes
upstream: {kind: server, name: notes}
agents: [{name: bot, scopes: ["notes:destructive"]}]
`)
	writeFile(t, filepath.Join(dir, "ws", "notes.yaml"), `apiVersion: writ.dev/v1alpha1
kind: Scenario
name: notes
setup: setups/notes.yaml
steps:
  - {call: {agent: bot, tool: list_items}, expect: {outcome: ok}}
  - {call: {agent: bot, tool: create_item, args: {name: x}}, expect: {outcome: denied, textContains: read-only}}
`)
	env := []string{dumpEnvTo + "=" + dump, "WRIT_LAB_OIDC_CLIENT_SECRET=not-for-servers"}
	if out := writ(t, dir, env, "scenario", "run", "-servers", "servers.yaml", "ws"); out.code != 0 {
		t.Errorf("exit %d\n%s%s", out.code, out.stdout, out.stderr)
	}
	if got := readFile(t, dump); strings.Contains(got, "not-for-servers") {
		t.Error("the server got the lab's own secrets")
	}
	if out := writ(t, dir, env, "scenario", "run", "ws"); out.code != 1 || !strings.Contains(out.stdout, `no server named "notes"`) {
		t.Errorf("without -servers: exit %d\n%s", out.code, out.stdout)
	}
	if out := writ(t, dir, nil, "lab", "-servers", "servers.yaml", "-dir", "ws"); out.code != 1 || !strings.Contains(out.stderr, "$"+dumpEnvTo+" is not set") {
		t.Errorf("a missing variable should stop the lab at startup: exit %d\n%s", out.code, out.stderr)
	}

	addr := freeAddr(t)
	base := "http://" + addr
	startWrit(t, dir, env, base+"/api/v1/health", "lab", "-servers", "servers.yaml", "-listen", addr, "-dir", "ws")
	_, body := e2e.Get(t, e2e.NewClient(), base+"/api/v1/upstreams")
	e2e.Contains(t, body, `"name": "notes"`, `"type": "command"`, `"urls": true`)
	if strings.Contains(body, stdioFake) {
		t.Errorf("the command's arguments are shown: %s", body)
	}
}

// Ctrl-C stops a scenario that's waiting for an approval nobody will give,
// and doesn't start the ones after it.
func TestStoppingAScenarioRun(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.CopyFS(filepath.Join(dir, "scenarios"), os.DirFS("../../scenarios")); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "scenarios", "00-waits.yaml"), `apiVersion: writ.dev/v1alpha1
kind: Scenario
name: waits
setup: setups/render-prod-approval.yaml
steps:
  - call: {agent: deploy-bot, tool: list_services}
  - call: {agent: deploy-bot, tool: trigger_deploy, args: {serviceId: srv-sim-prod-api}}
    expect: {outcome: ok}
`)
	c := writCmd(dir, nil, "scenario", "run", "scenarios")
	out := &syncBuffer{}
	c.Stdout, c.Stderr = out, out
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	time.AfterFunc(3*time.Second, func() { _ = c.Process.Signal(os.Interrupt) })
	kill := time.AfterFunc(20*time.Second, func() { _ = c.Process.Kill() })
	defer kill.Stop()
	_ = c.Wait()
	if code := c.ProcessState.ExitCode(); code != 1 {
		t.Errorf("exit %d, want 1 (-1: it had to be killed)", code)
	}
	e2e.Contains(t, out.String(), "FAIL waits", "stopped before it finished", "stopped after 1 of ")
	if strings.Contains(out.String(), "scoped-tokens") {
		t.Errorf("it went on to the next scenario:\n%s", out)
	}
}
