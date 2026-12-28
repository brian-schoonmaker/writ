//go:build compose

// Package compose tests what only the Docker setup can get wrong: the
// images, docker-compose.yml, volumes, sign-in and approvals across its
// servers, tracing to a real Jaeger, and a real third-party MCP server.
//
//	make test-compose
//
// It has a Compose project of its own, so it leaves the audit logs and
// tokens of `make start` alone, but it needs the same ports.
// KEEP_RUNNING=1 leaves the servers up.
package compose

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/brian-schoonmaker/writ/internal/e2e"
)

const (
	files       = "http://localhost:8793/mcp"
	filesAdmin  = "http://localhost:9793"
	render      = "http://localhost:8791/mcp"
	renderAdmin = "http://localhost:9791"
	site        = "http://localhost:8795"
	inbox       = "http://localhost:8797"
	jaeger      = "http://localhost:16686"
	lab         = "http://localhost:8804"
)

var project = []string{"COMPOSE_PROJECT_NAME=writ-test"}

func TestMain(m *testing.M) { os.Exit(run(m)) }

func run(m *testing.M) int {
	if e2e.Up("http://localhost:8791/healthz") {
		fmt.Fprintln(os.Stderr, "port 8791 is in use; stop your servers first: make stop")
		return 1
	}
	if os.Getenv("KEEP_RUNNING") == "" {
		defer func() { _, _ = e2e.Run(project, "docker", "compose", "down", "--volumes") }()
	}
	if out, err := e2e.Run(project, "make", "build", "start"); err != nil {
		fmt.Fprintln(os.Stderr, out, err)
		printLogs()
		return 1
	}
	code := m.Run()
	if code != 0 {
		printLogs()
	}
	return code
}

func printLogs() {
	logs, _ := e2e.Run(project, "docker", "compose", "logs", "--tail=50")
	fmt.Fprintln(os.Stderr, logs)
}

func compose(t *testing.T, args ...string) string {
	t.Helper()
	return e2e.MustRun(t, project, "docker", append([]string{"compose"}, args...)...)
}

// writ runs the CLI as a developer does: the admin token comes from
// .writ/admin-token, where make start put it.
func writ(t *testing.T, args ...string) string {
	t.Helper()
	return e2e.MustRun(t, nil, "./bin/writ", args...)
}

func issue(t *testing.T, admin string, args ...string) string {
	t.Helper()
	return strings.TrimSpace(writ(t, append([]string{"token", "issue", "-url", admin, "-q"}, args...)...))
}

// Nothing in the development setup is for other machines: the gateways take
// calls without a token, and the dev IdP signs anyone in.
func TestPortsAreLoopbackOnly(t *testing.T) {
	var config struct {
		Services map[string]struct {
			Ports []struct {
				HostIP    string `json:"host_ip"`
				Published string `json:"published"`
			} `json:"ports"`
		} `json:"services"`
	}
	if err := json.Unmarshal([]byte(compose(t, "config", "--format", "json")), &config); err != nil {
		t.Fatal(err)
	}
	n := 0
	for name, svc := range config.Services {
		for _, p := range svc.Ports {
			n++
			if got := strings.TrimSpace(compose(t, "port", name, p.Published)); p.HostIP != "127.0.0.1" || got != "127.0.0.1:"+p.Published {
				t.Errorf("%s %s is published on %s", name, p.Published, got)
			}
		}
	}
	if n < 11 {
		t.Errorf("only %d published ports found", n)
	}
	// The generated token is what guards them, not an empty default.
	resp, err := http.Get(renderAdmin + "/tokens")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("admin API without a token: %s", resp.Status)
	}
}

// The official filesystem server, with nothing in Writ written for it.
func TestThirdPartyServerOverStdio(t *testing.T) {
	anon := e2e.Connect(t, files, "")
	tools := map[string]*mcp.ToolAnnotations{}
	for tool, err := range anon.Tools(t.Context(), nil) {
		if err != nil {
			t.Fatal(err)
		}
		tools[tool.Name] = tool.Annotations
	}
	if len(tools) != 18 || !tools["read_text_file"].ReadOnlyHint || !*tools["write_file"].DestructiveHint || *tools["append_file"].DestructiveHint {
		t.Errorf("tools: %v", tools)
	}
	e2e.Contains(t, anon.MustCall(t, "read_text_file", `{"path":"/sandbox/README.md"}`), "filesystem MCP server")
	// The server's own sandbox still applies.
	anon.MustFail(t, "read_text_file", `{"path":"/etc/passwd"}`, "outside allowed directories")

	const note = `{"path":"/sandbox/e2e.txt","content":"kept across restarts\n"}`
	writer := e2e.Connect(t, files, issue(t, filesAdmin, "-agent", "notes-bot", "-scope", "files:write"))
	writer.MustFail(t, "write_file", note, "(it grants: files:write)")
	e2e.Connect(t, files, issue(t, filesAdmin, "-agent", "notes-bot", "-scope", "files:destructive")).MustCall(t, "write_file", note)
	writer.MustCall(t, "append_file", `{"path":"/sandbox/e2e.txt","content":"appended\n"}`)
	for tool, path := range map[string]string{"delete_file": "/sandbox/e2e.txt", "delete_directory": "/sandbox"} {
		writer.MustFail(t, tool, `{"path":"`+path+`"}`, "(it grants: files:write)")
	}

	// New containers, same volumes: files, the audit log, and token keys stay.
	token := issue(t, filesAdmin, "-agent", "later-bot", "-scope", "files:read")
	events := strings.Count(writ(t, "audit", "tail", "-url", filesAdmin, "-json", "-n", "1000"), "\n")
	e2e.MustRun(t, append(project, "WRIT_ADMIN_TOKEN="+adminToken(t)), "docker", "compose", "up", "-d", "--force-recreate", "--no-deps", "gateway-files")
	e2e.Eventually(t, time.Minute, "the files gateway to restart", func() bool { return e2e.Up("http://localhost:8793/healthz") })
	e2e.Contains(t, e2e.Connect(t, files, token).MustCall(t, "read_text_file", `{"path":"/sandbox/e2e.txt"}`), "kept across restarts", "appended")
	if after := strings.Count(writ(t, "audit", "tail", "-url", filesAdmin, "-json", "-n", "1000"), "\n"); events == 0 || after != events+1 {
		t.Errorf("audit events: %d before the restart, %d after it and one call", events, after)
	}
}

func adminToken(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(e2e.Root + "/.writ/admin-token")
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(b))
}

// One trace per call reaches Jaeger, named in the audit event.
func TestTracesReachJaeger(t *testing.T) {
	e2e.Connect(t, render, "").MustCall(t, "trigger_deploy", `{"serviceId":"srv-sim-staging-api"}`)
	var ev struct {
		TraceID string `json:"traceId"`
	}
	if err := json.Unmarshal([]byte(writ(t, "audit", "tail", "-url", renderAdmin, "-tool", "trigger_deploy", "-n", "1", "-json")), &ev); err != nil || ev.TraceID == "" {
		t.Fatalf("no trace ID in the audit event: %v", err)
	}
	var trace string
	e2e.Eventually(t, 30*time.Second, "the trace in Jaeger", func() bool {
		_, trace = e2e.Get(t, http.DefaultClient, jaeger+"/api/traces/"+ev.TraceID)
		return strings.Contains(trace, `"tools/call trigger_deploy"`)
	})
	e2e.Contains(t, trace, "writ.resolve", "writ.policy", "upstream tools/call trigger_deploy")
	if strings.Contains(trace, "srv-sim-staging-api") {
		t.Error("the trace has the call's arguments; they belong in the redacted audit log only")
	}
}

// A production deploy waits for a person, who comes from the inbox's link,
// signs in, and approves: the gateway, inbox, dev IdP, and policy together,
// as docker-compose.yml wires them.
func TestApprovalFromTheInbox(t *testing.T) {
	agent := e2e.Connect(t, render, issue(t, renderAdmin, "-agent", "deploy-bot", "-for", "alice", "-scope", "render:destructive"))
	deploy := make(chan e2e.Result, 1)
	go func() { deploy <- agent.Call("trigger_deploy", `{"serviceId":"srv-sim-prod-api"}`) }()

	var link string
	request := regexp.MustCompile(regexp.QuoteMeta(site) + `/r/apr-[a-z0-9]+`)
	e2e.Eventually(t, 15*time.Second, "a message with the link", func() bool {
		_, body := e2e.Get(t, http.DefaultClient, inbox+"/messages")
		link = request.FindString(body)
		return link != ""
	})
	bob := e2e.NewClient()
	if code, _, landed := e2e.SignIn(t, bob, link, "bob@example.com"); code != 200 || landed != link {
		t.Fatalf("sign-in landed on %s (%d)", landed, code)
	}
	if code, body := e2e.Decide(t, bob, link, "approve", "release v2"); code != 200 {
		t.Fatalf("bob approves: %d %s", code, body)
	}
	if res := <-deploy; res.IsError || !strings.Contains(res.Text, "dep-sim-prod-api-") {
		t.Errorf("the approved deploy: %+v", res)
	}
	e2e.Contains(t, writ(t, "audit", "tail", "-url", renderAdmin, "-tool", "trigger_deploy", "-n", "1", "-json"), `"approver":"bob@example.com"`, `"onBehalfOf":"alice"`)
	code, page := e2e.Get(t, bob, site+"/dashboard")
	if code != 200 {
		t.Errorf("dashboard: %d", code)
	}
	e2e.Contains(t, page, `Approved by a human, 24h</div><div class="figure">1`, "deploy-bot")
}

func TestLabSignIn(t *testing.T) {
	c := e2e.NewClient()
	if code, _ := e2e.Get(t, c, lab+"/api/v1/scenarios"); code != http.StatusUnauthorized {
		t.Errorf("signed out: %d", code)
	}
	if code, _, landed := e2e.SignIn(t, c, lab+"/auth/login?next=/scenarios", "bob@example.com"); code != 200 || landed != lab+"/scenarios" {
		t.Errorf("sign-in landed on %s (%d)", landed, code)
	}
	_, body := e2e.Get(t, c, lab+"/api/v1/scenarios")
	e2e.Contains(t, body, "sso-approval")
}

// The image people deploy: its own policy wants a token (only simulators.json
// opens it), and the development tools aren't in it.
func TestProductionImage(t *testing.T) {
	agent := e2e.ConnectStdio(t, exec.Command("docker", "run", "--rm", "-i", "--network", "writ-test_default", "-e", "RENDER_API_KEY=rnd_sim_demo_key_not_a_secret", "writ:dev",
		"writ", "serve", "-upstream-preset=render", "-upstream-url=http://rendersim:8091/mcp", "-policy-config=/opt/writ/policy/opa.yaml"))
	agent.MustFail(t, "list_services", "", "anonymous calls are not allowed")

	if out, err := e2e.Run(nil, "docker", "run", "--rm", "writ:dev", "writ-dev"); err == nil || !strings.Contains(out, "executable file not found") {
		t.Errorf("writ-dev is in the production image: %v\n%s", err, out)
	}
}
