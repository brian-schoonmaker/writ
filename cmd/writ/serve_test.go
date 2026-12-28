package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/brian-schoonmaker/writ/internal/e2e"
)

// A gateway that can't enforce, record, or authenticate must not serve.
func TestServeFailsClosedAtStartup(t *testing.T) {
	t.Parallel()
	sim, _ := simulateRender(t)
	p := servePolicy(t)
	dir := t.TempDir()
	unreachable := "http://" + freeAddr(t)
	noPolicy := filepath.Join(dir, "no-policy.yaml")
	writeFile(t, noPolicy, "services: {p: {url: "+unreachable+"}}\nbundles: {writ: {service: p, resource: b.tar.gz}}\n")
	// The documented production config, pointed at a server that is down.
	production := filepath.Join(dir, "production.yaml")
	writeFile(t, production, strings.NewReplacer("https://policy-bundles.example.com", unreachable, "https://decision-logs.example.com", unreachable).
		Replace(readFile(t, "../../deploy/opa/production.example.yaml")))

	key := "RENDER_API_KEY=" + simKey
	for name, tc := range map[string]struct {
		env  []string
		args []string
		want string
	}{
		"audit log can't be opened":     {[]string{key}, []string{"-policy-config", p.config, "-audit-db", "/nonexistent/audit.db"}, "open audit db: open /nonexistent/audit.db"},
		"policy can't be loaded":        {[]string{key}, []string{"-policy-config", noPolicy}, "waiting for policy bundle"},
		"production config, no secrets": {[]string{key}, []string{"-policy-config", production}, "environment variables not set: WRIT_BUNDLE_TOKEN, WRIT_DECISION_LOG_TOKEN"},
		"production config is valid":    {[]string{key, "WRIT_BUNDLE_TOKEN=x", "WRIT_DECISION_LOG_TOKEN=y"}, []string{"-policy-config", production}, "waiting for policy bundle"},
		"Render rejects the key":        {[]string{"RENDER_API_KEY=wrong"}, []string{"-policy-config", p.config}, "rejected the gateway's credentials (HTTP 401)"},
		"the token endpoint refuses": {[]string{"WRIT_UPSTREAM_CLIENT_SECRET=wrong"},
			[]string{"-policy-config", p.config, "-upstream-oauth-token-url", sim + "/oauth/token", "-upstream-oauth-client-id", stsClient}, "invalid_client"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			start := time.Now()
			out := writ(t, t.TempDir(), tc.env, append([]string{"serve", "-listen", "127.0.0.1:0", "-ready-timeout", "3s", "-upstream-preset", "render", "-upstream-url", sim + "/mcp"}, tc.args...)...)
			if out.code != 1 {
				t.Errorf("exit %d, want 1", out.code)
			}
			e2e.Contains(t, out.stderr, tc.want)
			if d := time.Since(start); d > 20*time.Second {
				t.Errorf("took %s to give up", d)
			}
		})
	}
}

// How a local MCP client runs Writ: it starts the gateway, which starts the
// upstream.
func TestServeOverStdio(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	childEnv := filepath.Join(dir, "child-env")
	const adminToken = "WRIT_ADMIN_TOKEN=an-admin-token-for-this-test"
	secrets := []string{"RENDER_API_KEY=rnd_x", "WRIT_OIDC_CLIENT_SECRET=x", "WRIT_UPSTREAM_CLIENT_SECRET=x", "SLACK_WEBHOOK=http://x", "UNRELATED=x"}
	cmd := writCmd(dir, append(secrets, adminToken, "LC_TIME=C", dumpEnvTo+"="+childEnv), "serve", "-upstream-env", dumpEnvTo,
		"-upstream-name", "fake", "-upstream-cmd", os.Args[0]+" "+stdioFake, "-audit-db", "audit.db", "-admin-listen", "127.0.0.1:0", "-no-policy")
	agent := e2e.ConnectStdio(t, cmd)
	if name := agent.InitializeResult().ServerInfo.Name; name != "writ" {
		t.Errorf("the gateway says it is %q", name)
	}
	agent.MustCall(t, "create_item", `{"name":"gamma"}`)
	e2e.Contains(t, agent.MustCall(t, "list_items", ""), "alpha", "gamma")

	e2e.Contains(t, writ(t, dir, nil, "audit", "tail", "-db", "audit.db").stdout, "create_item", "e2e/1")
	env := readFile(t, childEnv)
	e2e.Contains(t, env, dumpEnvTo, "PATH=", "LC_TIME=C")
	for _, kv := range append(secrets, adminToken) {
		if name, _, _ := strings.Cut(kv, "="); strings.Contains(env, name+"=") {
			t.Errorf("the upstream process was given the gateway's $%s", name)
		}
	}
}

func TestPolicyEditsReachARunningGateway(t *testing.T) {
	t.Parallel()
	p := servePolicy(t)
	g := serveRender(t, p)
	agent := e2e.Connect(t, g.mcp, g.issue(t, "-agent", "deploy-bot", "-scope", "render:destructive"))
	revision := func() string {
		tail := g.ok(t, "audit", "tail", "-url", g.admin, "-json", "-n", "1")
		_, rest, _ := strings.Cut(tail, `"policyRevision":"`)
		rev, _, _ := strings.Cut(rest, `"`)
		return rev
	}
	agent.MustCall(t, "trigger_deploy", stagingAPI)
	before := revision()

	p.edit(t, func(_, render map[string]any) { render["mode"] = "readonly" })
	e2e.Eventually(t, 10*time.Second, "read-only mode", func() bool {
		return strings.Contains(agent.Call("trigger_deploy", stagingAPI).Text, `upstream "render" is read-only`)
	})
	if after := revision(); before == "" || after == before {
		t.Errorf("policy revision in the audit log: %q, then %q", before, after)
	}
	agent.MustCall(t, "list_services", "")

	// A broken edit is reported, and the last good policy stays in force.
	broken := filepath.Join(p.dir, "writ", "broken.rego")
	writeFile(t, broken, "package writ\nnonsense(")
	time.Sleep(2500 * time.Millisecond) // two polls
	if code, _ := e2e.Get(t, e2e.NewClient(), p.server+"/status"); code != 422 {
		t.Errorf("bundle server status: %d, want 422", code)
	}
	agent.MustFail(t, "trigger_deploy", stagingAPI, "read-only")

	if err := os.Remove(broken); err != nil {
		t.Fatal(err)
	}
	p.edit(t, func(_, render map[string]any) { render["mode"] = "readwrite" })
	e2e.Eventually(t, 10*time.Second, "deploys to work again", func() bool { return !agent.Call("trigger_deploy", stagingAPI).IsError })
}

// Any MCP server works, without an adapter: its state is shared by every
// session, and tools it does not annotate are denied.
func TestServeGenericUpstream(t *testing.T) {
	t.Parallel()
	upstream := fakeUpstream(t)
	g := serveGateway(t, nil, "-upstream-name", "fake", "-upstream-url", upstream, "-policy-config", servePolicy(t).config)
	token := g.issue(t, "-agent", "writer-bot", "-scope", "fake:*")
	e2e.Connect(t, g.mcp, token).MustCall(t, "create_item", `{"name":"gamma"}`)
	e2e.Contains(t, e2e.Connect(t, upstream, "").MustCall(t, "list_items", ""), "gamma")
	e2e.Connect(t, g.mcp, token).MustFail(t, "reset_store", "", "unclassified")
	// The repository's policy, as it is, wants a token for every call.
	e2e.Connect(t, g.mcp, "").MustFail(t, "list_items", "", "anonymous calls are not allowed")
	e2e.Contains(t, e2e.Connect(t, upstream, "").MustCall(t, "list_items", ""), "gamma")
	if code, _ := e2e.Get(t, e2e.NewClient(), g.base+"/audit/events"); code != 404 {
		t.Errorf("the MCP port serves the admin API: %d", code)
	}
}

// Tools the upstream doesn't label work once the operator says what they do.
func TestServeToolClasses(t *testing.T) {
	t.Parallel()
	upstream := fakeUpstream(t)
	p := servePolicy(t).config
	g := serveGateway(t, nil, "-upstream-name", "fake", "-upstream-url", upstream, "-policy-config", p,
		"-upstream-tool-class", "reset_store=destructive", "-upstream-tool-class=list_items=write")
	e2e.Connect(t, g.mcp, g.issue(t, "-agent", "admin-bot", "-scope", "fake:destructive")).MustCall(t, "reset_store", "")
	reader := e2e.Connect(t, g.mcp, g.issue(t, "-agent", "reader-bot", "-scope", "fake:read"))
	reader.MustFail(t, "reset_store", "", "doesn't allow destructive tools")
	reader.MustFail(t, "list_items", "", "doesn't allow write tools")

	for flag, want := range map[string]string{
		"reset_store":      "want NAME=CLASS",
		"reset_store=raed": `class "raed": want read, write, or destructive`,
		"=read":            "needs a tool name",
	} {
		out := writ(t, t.TempDir(), nil, "serve", "-upstream-url", upstream, "-policy-config", p, "-upstream-tool-class", flag)
		if out.code == 0 {
			t.Errorf("%s: started", flag)
		}
		e2e.Contains(t, out.stderr, want)
	}
}
