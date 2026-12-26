package main

import (
	"database/sql"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/brian-schoonmaker/writ/internal/adminapi"
	"github.com/brian-schoonmaker/writ/internal/e2e"
)

// The gateway makes its admin token on first start, and only holders of the
// file can use the admin API.
func TestAdminTokenFile(t *testing.T) {
	t.Parallel()
	g := serveRender(t, servePolicy(t))
	path := filepath.Join(g.dir, adminapi.TokenFile)
	for _, f := range []string{path, filepath.Join(g.dir, "audit-signing.key"), filepath.Join(g.dir, "signing.key")} {
		fi, err := os.Stat(f)
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode().Perm() != 0o600 {
			t.Errorf("%s: mode %v, want 0600", filepath.Base(f), fi.Mode().Perm())
		}
	}
	token := strings.TrimSpace(readFile(t, path))
	if strings.Contains(g.log.String(), token) {
		t.Error("the log has the admin token")
	}

	args := []string{"token", "issue", "-url", g.admin, "-agent", "a", "-scope", "render:read", "-q"}
	elsewhere := t.TempDir() // no .writ/admin-token here
	if out := writ(t, elsewhere, nil, args...); out.code != 1 || out.stdout != "" {
		t.Errorf("without the token: %+v", out)
	} else {
		e2e.Contains(t, out.stderr, "401")
	}
	if out := writ(t, elsewhere, []string{"WRIT_ADMIN_TOKEN=" + token}, args...); out.code != 0 {
		t.Errorf("token from the environment: %+v", out)
	}
	if out := writ(t, elsewhere, nil, append(args, "-admin-token-file", path)...); out.code != 0 {
		t.Errorf("token from the file: %+v", out)
	}
	// For images without a shell: kubectl exec ... -- writ admin-token.
	if out := writ(t, elsewhere, nil, "admin-token", "-file", path); strings.TrimSpace(out.stdout) != token {
		t.Errorf("writ admin-token: %+v", out)
	}
}

func TestTokensAndLeastPrivilegeReport(t *testing.T) {
	t.Parallel()
	g := serveRender(t, servePolicy(t))
	e2e.Contains(t, g.ok(t, "report"), "No agents with tokens or calls")

	broad := g.issue(t, "-agent", "over-bot", "-for", "alice", "-scope", "render:destructive")
	e2e.Connect(t, g.mcp, broad).MustCall(t, "list_services", "")
	g.issue(t, "-agent", "idle-bot", "-scope", "render:write")
	reader := g.issue(t, "-agent", "ro-bot", "-scope", "render:read")
	e2e.Connect(t, g.mcp, reader).MustFail(t, "trigger_deploy", stagingAPI, "(it grants: render:read)")
	e2e.Contains(t, g.ok(t, "token", "list"), "over-bot", "alice", "render:destructive")

	report := g.ok(t, "report")
	e2e.Contains(t, report, "over-privileged", "unused", "needs-review", `"mode": "readonly"`,
		"writ token issue -agent over-bot -for alice -scope render:read")
	e2e.Contains(t, g.ok(t, "report", "-json"), `"verdict":"over-privileged"`)
	if out := g.cli(t, "report", "-since", "400d"); out.code != 1 || !strings.Contains(out.stderr, "400") {
		t.Errorf("a report over more than a year: %+v", out)
	}

	// The suggested command to revoke works as printed.
	m := regexp.MustCompile(`writ (token revoke tok_\S+)`).FindStringSubmatch(report)
	if m == nil {
		t.Fatalf("no revoke suggestion:\n%s", report)
	}
	e2e.Contains(t, g.ok(t, strings.Fields(m[1])...), "revoked tok_")
	id := strings.Fields(regexp.MustCompile(`(?m)^tok_.*over-bot.*$`).FindString(g.ok(t, "token", "list")))[0]
	g.ok(t, "token", "revoke", id)
	if _, err := e2e.Dial(g.mcp, broad); err == nil {
		t.Error("a revoked token opened a session")
	}
	e2e.Contains(t, g.ok(t, "token", "list", "-all"), "revoked")

	// Another gateway's token is no good here, whatever it grants.
	other := serveGateway(t, nil, "-upstream-name", "fake", "-upstream-url", fakeUpstream(t), "-no-policy")
	if _, err := e2e.Dial(g.mcp, other.issue(t, "-agent", "a", "-scope", "*")); err == nil {
		t.Error("a writ:fake token opened a session on writ:render")
	}
}

func TestDecideFromTheCommandLine(t *testing.T) {
	t.Parallel()
	p := servePolicy(t)
	p.edit(t, askForProduction)
	g := serveRender(t, p)
	agent := e2e.Connect(t, g.mcp, g.issue(t, "-agent", "deploy-bot", "-for", "alice", "-scope", "render:destructive"))
	e2e.Contains(t, g.ok(t, "approvals"), "no pending approvals")

	deploy := func() (id string, result chan e2e.Result) {
		result = make(chan e2e.Result, 1)
		go func() { result <- agent.Call("trigger_deploy", prodAPI) }()
		e2e.Eventually(t, 10*time.Second, "the deploy to ask for approval", func() bool {
			id = regexp.MustCompile(`apr-\S+`).FindString(g.ok(t, "approvals"))
			return id != ""
		})
		return id, result
	}

	id, result := deploy()
	e2e.Contains(t, g.ok(t, "approvals"), "trigger_deploy", "deploy-bot for alice")
	// The CLI holds no more power than the approver policy gives.
	for as, why := range map[string]string{"mallory@example.net": "is not an approver", "alice@example.com": "two-person rule", "": "an approver name is required"} {
		if out := g.cli(t, "approve", id, "-as", as); out.code != 1 || !strings.Contains(out.stderr, why) {
			t.Errorf("approve as %q: %+v, want %q", as, out, why)
		}
	}
	e2e.Contains(t, g.ok(t, "approve", id, "-as", "bob@example.com"), "approved by bob@example.com")
	if res := <-result; res.IsError {
		t.Fatalf("approved deploy: %s", res.Text)
	}
	if out := g.cli(t, "deny", id, "-as", "bob@example.com"); out.code != 1 || !strings.Contains(out.stderr, "already resolved") {
		t.Errorf("deciding twice: %+v", out)
	}

	id, result = deploy()
	g.ok(t, "deny", id, "-as", "bob@example.com", "-comment", "change freeze")
	if res := <-result; !res.IsError || !strings.Contains(res.Text, "denied by bob@example.com: change freeze") {
		t.Fatalf("denied deploy: %+v", res)
	}
	e2e.Contains(t, g.ok(t, "audit", "tail", "-url", g.admin), "approved by bob@example.com", "change freeze")
}

func TestAuditTailAndVerify(t *testing.T) {
	t.Parallel()
	g := serveRender(t, servePolicy(t), "-audit-head-interval", "100ms")
	agent := e2e.Connect(t, g.mcp, g.issue(t, "-agent", "deploy-bot", "-for", "alice", "-scope", "render:destructive"))

	follow := &syncBuffer{}
	tail := writCmd(g.dir, []string{"WRIT_ADMIN_TOKEN_FILE=" + filepath.Join(g.dir, adminapi.TokenFile)}, "audit", "tail", "-url", g.admin, "-f", "-interval", "50ms")
	tail.Stdout, tail.Stderr = follow, follow
	if err := tail.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tail.Process.Kill(); _ = tail.Wait() })

	agent.MustCall(t, "list_services", "")
	agent.MustFail(t, "trigger_deploy", prodAPI, "protected environment")
	agent.MustCall(t, "update_environment_variables", `{"serviceId":"srv-sim-staging-api","envVars":[{"key":"DB_PASSWORD","value":"hunter2"}]}`)
	e2e.Eventually(t, 10*time.Second, "audit tail -f to print the calls", func() bool {
		return strings.Contains(follow.String(), "update_environment_variables")
	})
	events := g.ok(t, "audit", "tail", "-url", g.admin, "-json")
	e2e.Contains(t, events, "DB_PASSWORD", "[REDACTED]", `"agent":"deploy-bot"`, `"onBehalfOf":"alice"`)
	if strings.Contains(events, "hunter2") {
		t.Error("the audit log has the secret")
	}
	if n := strings.Count(g.ok(t, "audit", "tail", "-url", g.admin, "-json", "-outcome", "denied"), "\n"); n != 1 {
		t.Errorf("%d denied events, want 1", n)
	}

	verify := func(args ...string) output {
		return writ(t, g.dir, nil, append([]string{"audit", "verify"}, args...)...)
	}
	const intact = "OK: 3 events sealed, chain intact, signatures valid."
	e2e.Contains(t, g.ok(t, "audit", "verify", "-url", g.admin), intact)
	m := regexp.MustCompile(`Head: (\S+)`).FindStringSubmatch(g.ok(t, "audit", "verify", "-url", g.admin))
	e2e.Eventually(t, 5*time.Second, "the head in the log", func() bool { return strings.Contains(g.log.String(), "head="+m[1]) })

	pub := filepath.Join(g.dir, "audit.pub")
	writeFile(t, pub, g.adminGet(t, "/audit/public-key"))
	db := filepath.Join(g.dir, "audit.db")
	offline := []string{"-db", db, "-public-key", pub, "-head", m[1]}
	e2e.Contains(t, verify(offline...).stdout, intact)
	e2e.Contains(t, verify("-db", db).stdout, "signatures NOT checked")

	// Someone with the file disguises the denied deploy.
	tamper(t, db, `UPDATE events SET outcome = 'ok' WHERE seq = 2`)
	for name, out := range map[string]output{"offline": verify(offline...), "gateway": g.cli(t, "audit", "verify", "-url", g.admin)} {
		if out.code != 1 || !strings.Contains(out.stdout, "seq 2 (event 2): changed") {
			t.Errorf("%s verify after tampering: %+v", name, out)
		}
	}
	tamper(t, db, `DELETE FROM events WHERE seq >= 2`)
	if out := verify("-db", db, "-public-key", pub); out.code != 0 {
		t.Errorf("a shorter chain is intact by itself: %+v", out)
	}
	e2e.Contains(t, verify(offline...).stdout, "truncated: the chain ends at seq 1 but reached seq 3 earlier")
}

func tamper(t *testing.T, path, stmt string) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.Exec(stmt); err != nil {
		t.Fatal(err)
	}
}

// A page the operator has open must not reach the admin API, even with DNS
// rebinding making it same-origin.
func TestAdminAPIRefusesBrowsers(t *testing.T) {
	t.Parallel()
	g := serveRender(t, servePolicy(t))
	req, _ := http.NewRequest(http.MethodPost, g.admin+"/tokens", strings.NewReader(`{"agent":"a","scopes":["*"]}`))
	req.Header.Set("Origin", g.admin)
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(readFile(t, filepath.Join(g.dir, adminapi.TokenFile))))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("status %d, want 403", resp.StatusCode)
	}
}

// A session ID is no credential: only the identity that opened a session can
// use it.
func TestSessionsAreBoundToTheirIdentity(t *testing.T) {
	t.Parallel()
	g := serveRender(t, servePolicy(t))
	post := func(token, session, body string) (status int, newSession string) {
		t.Helper()
		req, _ := http.NewRequest(http.MethodPost, g.mcp, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		if session != "" {
			req.Header.Set("Mcp-Session-Id", session)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		return resp.StatusCode, resp.Header.Get("Mcp-Session-Id")
	}
	owner := g.issue(t, "-agent", "deploy-bot", "-for", "alice", "-scope", "render:destructive")
	other := g.issue(t, "-agent", "other-bot", "-scope", "render:read")
	_, session := post(owner, "", `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`)
	if session == "" {
		t.Fatal("no session")
	}
	const list = `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`
	for name, tc := range map[string]struct {
		token string
		want  int
	}{"its owner": {owner, 200}, "another agent": {other, 403}, "nobody": {"", 403}, "a made-up token": {"not-a-jwt", 401}} {
		if status, _ := post(tc.token, session, list); status != tc.want {
			t.Errorf("session used by %s: %d, want %d", name, status, tc.want)
		}
	}
}
