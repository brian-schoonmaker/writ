package main

import (
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/brian-schoonmaker/writ/internal/devidp"
	"github.com/brian-schoonmaker/writ/internal/e2e"
)

// An agent's call waits, a chat message links to it, and people signed in
// with SSO decide.
func TestApprovalsSite(t *testing.T) {
	t.Parallel()
	siteAddr := freeAddr(t)
	site := "http://" + siteAddr
	idp := &devidp.Provider{ClientID: "writ", ClientSecret: "s3cret", RedirectURIs: []string{site + "/callback"},
		Users: []string{"alice@example.com", "bob@example.com", "mallory@example.net"}}
	idp.Issuer = testServer(t, idp)
	inbox := testServer(t, &devidp.Inbox{})
	sim, _ := simulateRender(t)
	p := servePolicy(t)
	p.edit(t, askForProduction)
	g := serveGateway(t, []string{"RENDER_API_KEY=" + simKey, "WRIT_OIDC_CLIENT_SECRET=s3cret", "HOOK=" + inbox + "/hook"},
		"-upstream-preset", "render", "-upstream-url", sim+"/mcp", "-policy-config", p.config,
		"-approvals-listen", siteAddr, "-approvals-url", site, "-oidc-issuer", idp.Issuer, "-approvals-webhook-env", "HOOK")
	agent := e2e.Connect(t, g.mcp, g.issue(t, "-agent", "deploy-bot", "-for", "alice", "-scope", "render:destructive"))
	messages := func() string { _, body := e2e.Get(t, e2e.NewClient(), inbox+"/messages"); return body }

	seen := map[string]bool{}
	deploy := func() (link string, result chan e2e.Result) {
		result = make(chan e2e.Result, 1)
		go func() { result <- agent.Call("trigger_deploy", prodAPI) }()
		e2e.Eventually(t, 10*time.Second, "a message with a new link", func() bool {
			for _, l := range regexp.MustCompile(regexp.QuoteMeta(site)+`/r/apr-[A-Za-z0-9_-]+`).FindAllString(messages(), -1) {
				if !seen[l] {
					seen[l], link = true, l
					return true
				}
			}
			return false
		})
		return link, result
	}

	link, result := deploy()
	mallory, alice, bob := e2e.NewClient(), e2e.NewClient(), e2e.NewClient()
	_, page, _ := e2e.SignIn(t, mallory, link, "mallory@example.net")
	e2e.Contains(t, page, "mallory@example.net is not an approver")
	_, page, _ = e2e.SignIn(t, alice, link, "alice@example.com")
	e2e.Contains(t, page, "two-person rule")
	if code, _ := e2e.Decide(t, mallory, link, "approve", ""); code != 403 {
		t.Errorf("mallory's forged approval: %d", code)
	}
	if code, _ := e2e.Decide(t, alice, link, "approve", ""); code != 403 {
		t.Errorf("alice's forged approval: %d", code)
	}
	// Beside a site where people sign in, the admin API can't decide for them.
	id := link[strings.LastIndex(link, "/")+1:]
	if out := g.cli(t, "approve", id, "-as", "bob@example.com"); out.code != 1 {
		t.Errorf("the CLI approved as bob without signing in: %+v", out)
	}

	code, page, landed := e2e.SignIn(t, bob, link, "bob@example.com")
	if code != 200 || landed != link {
		t.Errorf("bob landed on %s (%d), want %s", landed, code, link)
	}
	e2e.Contains(t, page, "srv-sim-prod-api", `value="approve"`)
	if code, _ := e2e.Decide(t, bob, link, "approve", "checked"); code != 200 {
		t.Fatalf("bob approves: %d", code)
	}
	if res := <-result; res.IsError {
		t.Fatalf("approved deploy: %s", res.Text)
	}
	e2e.Eventually(t, 5*time.Second, "the decision's message", func() bool {
		return strings.Contains(messages(), "*Approved* by bob@example.com")
	})

	link, result = deploy()
	e2e.Decide(t, bob, link, "deny", "change freeze")
	if res := <-result; !strings.Contains(res.Text, "denied by bob@example.com: change freeze") {
		t.Errorf("denied deploy: %+v", res)
	}

	// The dashboard shows this gateway's own data, to approvers.
	code, page = e2e.Get(t, bob, site+"/dashboard")
	if code != 200 {
		t.Errorf("bob's dashboard: %d", code)
	}
	e2e.Contains(t, page, "deploy-bot", "bob@example.com", "env RENDER_API_KEY")
	if strings.Contains(page, simKey) {
		t.Error("the dashboard shows the upstream credential")
	}
	if code, _ := e2e.Get(t, mallory, site+"/dashboard"); code != 403 {
		t.Errorf("mallory's dashboard: %d", code)
	}
	u, _ := url.Parse(link)
	e2e.Contains(t, g.ok(t, "approvals", "-status", "all", "-json"), strings.TrimPrefix(u.Path, "/r/"), `"via": "sso"`)
}

func TestApprovalsSiteNeedsSignIn(t *testing.T) {
	t.Parallel()
	p := servePolicy(t)
	base := []string{"serve", "-listen", "127.0.0.1:0", "-upstream-url", fakeUpstream(t), "-approvals-listen", "127.0.0.1:0"}
	for want, args := range map[string][]string{
		"needs -policy-config":                    {"-no-policy", "-oidc-issuer", "http://x"},
		"needs -oidc-issuer":                      {"-policy-config", p.config},
		"WRIT_OIDC_CLIENT_SECRET is not set":      {"-policy-config", p.config, "-oidc-issuer", "http://x"},
		`approvals URL "ftp://x" must be an http`: {"-policy-config", p.config, "-oidc-issuer", "http://x", "-approvals-url", "ftp://x", "-oidc-client-secret-env", "HOME"},
	} {
		if out := writ(t, t.TempDir(), nil, append(base, args...)...); out.code != 1 || !strings.Contains(out.stderr, want) {
			t.Errorf("%v: %+v, want %q", args, out, want)
		}
	}
}
