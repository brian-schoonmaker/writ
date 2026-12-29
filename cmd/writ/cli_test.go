package main

import (
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/brian-schoonmaker/writ/internal/e2e"
	"github.com/brian-schoonmaker/writ/internal/version"
)

func TestCommandLineMistakes(t *testing.T) {
	t.Parallel()
	secret := "WRIT_UPSTREAM_CLIENT_SECRET=x"
	for name, tc := range map[string]struct {
		env  []string
		args string
		code int
		want string
	}{
		"no command":                 {nil, "", 2, "usage: writ"},
		"unknown command":            {nil, "sevre", 2, `unknown command "sevre"`},
		"no upstream":                {nil, "serve", 1, "one of -upstream-url, -upstream-cmd, or -upstream-preset is required"},
		"two upstreams":              {nil, "serve -upstream-url http://x -upstream-cmd y", 1, "not both"},
		"environment, no command":    {[]string{secret}, "serve -upstream-url http://x -upstream-env HOME", 1, "-upstream-env needs -upstream-cmd"},
		"unset variable to pass on":  {nil, "serve -upstream-cmd x -upstream-env NOT_SET", 1, "NOT_SET, to pass to the upstream command, is not set"},
		"admin token to pass on":     {[]string{"WRIT_ADMIN_TOKEN=an-admin-token-for-this-test"}, "serve -upstream-cmd x -upstream-env WRIT_ADMIN_TOKEN -admin-listen 127.0.0.1:0", 1, "WRIT_ADMIN_TOKEN, to pass to the upstream command, is not set"},
		"no policy":                  {nil, "serve -upstream-url http://x", 1, "-policy-config is required (or -no-policy"},
		"policy and no policy":       {nil, "serve -upstream-url http://x -policy-config p -no-policy", 1, "not both"},
		"unknown preset":             {nil, "serve -upstream-preset heroku", 1, "unknown -upstream-preset"},
		"no Render key":              {nil, "serve -upstream-preset render", 1, "RENDER_API_KEY is not set"},
		"two credentials":            {[]string{secret}, "serve -upstream-preset render -upstream-token-file k -upstream-oauth-token-url http://x", 1, "use one of -upstream-token-env"},
		"OAuth without a secret":     {nil, "serve -upstream-preset render -upstream-oauth-token-url http://x -upstream-oauth-client-id x", 1, "needs -upstream-oauth-client-id and the secret"},
		"webhook, nowhere to decide": {nil, "serve -upstream-url http://x -approvals-webhook-env W", 1, "somewhere to approve"},
		"exchange without tokens":    {nil, "serve -upstream-url http://x -k8s-token-exchange g.json", 1, "needs -identity-dir"},
		"admin API without a token":  {nil, "serve -upstream-url http://x -admin-listen 127.0.0.1:0", 1, "the admin API needs a token"},
		"weak admin token":           {[]string{"WRIT_ADMIN_TOKEN=hunter2"}, "serve -upstream-url http://x -admin-listen 127.0.0.1:0", 1, "too short"},
		"audit tail, no source":      {nil, "audit tail", 1, "one of -url or -db is required"},
		"audit tail, two sources":    {nil, "audit tail -url http://x -db y", 1, "not both"},
		"audit tail, no such file":   {nil, "audit tail -db nope.db", 1, "nope.db"},
		"token without a scope":      {nil, "token issue -agent a", 1, "-agent and -scope are required"},
		"revoke nothing":             {nil, "token revoke", 1, "usage: writ token revoke"},
		"accept nothing":             {nil, "tools accept", 1, "usage: writ tools accept"},
		"accept some and all":        {nil, "tools accept x -all", 1, "usage: writ tools accept"},
		"unreadable tools file":      {nil, "serve -upstream-url http://x -no-policy -tools-file /dev/null", 1, "accepted tools: /dev/null"},
		"approve nothing":            {nil, "approve", 1, "missing approval ID"},
		"report on a bad window":     {nil, "report -since soon", 1, "want e.g. 14d or 36h"},
		"replay a bad window":        {nil, "policy replay -since soon", 1, "want e.g. 14d or 36h"},
		"replay no policy":           {nil, "policy replay -dir nope", 1, "policies in nope"},
		"lab beyond loopback":        {nil, "lab -listen 0.0.0.0:0", 1, "beyond loopback it needs sign-in"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			out := writ(t, t.TempDir(), tc.env, strings.Fields(tc.args)...)
			if out.code != tc.code {
				t.Errorf("exit %d, want %d", out.code, tc.code)
			}
			e2e.Contains(t, out.stderr, tc.want)
		})
	}
}

func TestVersion(t *testing.T) {
	t.Parallel()
	if out := writ(t, t.TempDir(), nil, "version"); out.code != 0 || out.stdout != "writ "+version.String()+"\n" {
		t.Fatalf("%+v", out)
	}
}

func TestPolicyCommands(t *testing.T) {
	t.Parallel()
	p := servePolicy(t)
	dir := filepath.Dir(p.dir) // has policies/, the default -dir
	run := func(args ...string) output { return writ(t, dir, nil, append([]string{"policy"}, args...)...) }

	out := run("test")
	if m := regexp.MustCompile(`(\d+)/(\d+) policy tests passed`).FindStringSubmatch(out.stdout); out.code != 0 || m == nil || m[1] != m[2] || m[1] == "0" {
		t.Errorf("policy test: exit %d\n%s", out.code, out.stdout)
	}

	eval := func(class, resources string) string {
		return run("eval", "-tool", "trigger_deploy", "-class", class, "-resources", resources).stdout
	}
	service := func(env string) string {
		return `[{"type":"service","id":"srv-1","name":"api","environmentId":"` + env + `","resolved":true}]`
	}
	e2e.Contains(t, eval("destructive", service("evm-sim-staging")), `"allow": true`)
	e2e.Contains(t, eval("destructive", service("evm-sim-production")), `"allow": false`, "protected environment")
	e2e.Contains(t, eval("unknown", "[]"), `"allow": false`, "unclassified")
	staging := []string{"eval", "-tool", "trigger_deploy", "-class", "destructive", "-resources", service("evm-sim-staging")}
	e2e.Contains(t, run(append(staging, "-anonymous")...).stdout, `"allow": false`, "anonymous calls are not allowed")
	e2e.Contains(t, run(append(staging, "-scope", "render:read")...).stdout, `"allow": false`, "it grants: render:read")
	p.edit(t, askForProduction)
	e2e.Contains(t, eval("destructive", service("evm-sim-production")), `"require_approval": true`, `"approval_timeout": "2m0s"`)
	e2e.Contains(t, run("eval", "-tool", "trigger_deploy", "-class", "destructive", "-resources", service("evm-sim-production"), "-for", "").stdout,
		`"require_approval": false`, "doesn't say whom the agent acts for")

	out = run("build", "-out", "out/b.tar.gz")
	e2e.Contains(t, out.stdout, "wrote out/b.tar.gz (revision ")
	writeFile(t, filepath.Join(p.dir, "writ", "broken.rego"), "package writ\nnonsense(")
	for _, args := range [][]string{{"build"}, {"test"}, {"serve", "-listen", "127.0.0.1:0"}} {
		if out := run(args...); out.code != 1 {
			t.Errorf("policy %v with a syntax error: exit %d", args, out.code)
		}
	}
}
