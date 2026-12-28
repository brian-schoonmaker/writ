package main

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/brian-schoonmaker/writ/internal/adminapi"
	"github.com/brian-schoonmaker/writ/internal/e2e"
	"github.com/brian-schoonmaker/writ/internal/fakeupstream"
	"github.com/brian-schoonmaker/writ/internal/policy"
	"github.com/brian-schoonmaker/writ/internal/rendersim"
)

// These tests run the real writ program, one process per command, against
// simulators in the test process. They check what only the assembled program
// can get wrong: flags, files, startup, and shutdown. What a policy decides,
// and every edge of each package, is tested in internal/ and scenarios/.

// The test binary doubles as writ, and as an upstream writ can start.
const (
	runAsWrit    = "WRIT_TEST_RUN_AS_WRIT"
	stdioFake    = "stdio-fake-upstream"
	dumpEnvTo    = "WRIT_TEST_DUMP_ENV_TO"
	simKey       = "rnd_sim_test_key"
	stsClient    = "writ-gateway"
	stsSecret    = "sts-test-secret"
	stagingAPI   = `{"serviceId":"srv-sim-staging-api"}`
	prodAPI      = `{"serviceId":"srv-sim-prod-api"}`
	startTimeout = 30 * time.Second
)

func TestMain(m *testing.M) {
	switch {
	case len(os.Args) > 1 && os.Args[1] == stdioFake:
		if path := os.Getenv(dumpEnvTo); path != "" {
			_ = os.WriteFile(path, []byte(strings.Join(os.Environ(), "\n")), 0o600)
		}
		_ = fakeupstream.NewServer(fakeupstream.NewStore()).Run(context.Background(), &mcp.StdioTransport{})
	case os.Getenv(runAsWrit) != "":
		main()
	default:
		os.Exit(m.Run())
	}
}

// writCmd is a writ command, run in dir with only env (and what a process
// needs) in its environment, so a developer's settings don't leak in.
func writCmd(dir string, env []string, args ...string) *exec.Cmd {
	c := exec.Command(os.Args[0], args...) //nolint:gosec // this test binary
	c.Dir = dir
	c.Env = append([]string{runAsWrit + "=1", "HOME=" + dir, "TMPDIR=" + os.TempDir(), "PATH=" + os.Getenv("PATH")}, env...)
	return c
}

type output struct {
	stdout, stderr string
	code           int
}

// writ runs a command to completion.
func writ(t *testing.T, dir string, env []string, args ...string) output {
	t.Helper()
	c := writCmd(dir, env, args...)
	var stdout, stderr bytes.Buffer
	c.Stdout, c.Stderr = &stdout, &stderr
	kill := time.AfterFunc(time.Minute, func() { _ = c.Process.Kill() })
	defer kill.Stop()
	err := c.Run()
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		t.Fatal(err)
	}
	return output{stdout.String(), stderr.String(), c.ProcessState.ExitCode()}
}

// syncBuffer collects a running process's output.
type syncBuffer struct {
	mu    sync.Mutex
	b     bytes.Buffer
	never map[string]string // text that must not be in it: what it is
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// startWrit runs a server until the test ends, and waits for ready to
// answer. Stopping it with SIGTERM must exit cleanly.
func startWrit(t *testing.T, dir string, env []string, ready string, args ...string) *syncBuffer {
	t.Helper()
	log := &syncBuffer{}
	c := writCmd(dir, env, args...)
	c.Stdout, c.Stderr = log, log
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan error, 1)
	go func() { exited <- c.Wait() }()
	t.Cleanup(func() {
		_ = c.Process.Signal(syscall.SIGTERM)
		select {
		case err := <-exited:
			if err != nil {
				t.Errorf("writ %s didn't stop cleanly: %v", args[0], err)
			}
		case <-time.After(20 * time.Second):
			_ = c.Process.Kill()
			t.Errorf("writ %s ignored SIGTERM", args[0])
		}
		for text, what := range log.never { // the log is complete now
			if strings.Contains(log.String(), text) {
				t.Errorf("the log has %s", what)
			}
		}
		if t.Failed() {
			t.Logf("writ %s log:\n%s", args[0], log)
		}
	})
	for deadline := time.Now().Add(startTimeout); !e2e.Up(ready); time.Sleep(20 * time.Millisecond) {
		select {
		case err := <-exited:
			exited <- nil
			t.Fatalf("writ %s exited at startup: %v\n%s", args[0], err, log)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatalf("writ %s isn't answering at %s:\n%s", args[0], ready, log)
		}
	}
	return log
}

// nextPort is where freeAddr looks next. Each run of the tests starts somewhere
// else, in case two are running.
var nextPort atomic.Int32

func init() { nextPort.Store(20_000 + int32(os.Getpid()%100)*100) } //nolint:gosec // it fits

// freeAddr is a loopback address nothing listens on. It's below the ports the
// system hands out, and never the same twice: otherwise the server of a test
// running at the same time could take it before writ does, and answer for it.
func freeAddr(t *testing.T) string {
	t.Helper()
	for range 100 {
		addr := fmt.Sprintf("127.0.0.1:%d", nextPort.Add(1))
		if ln, err := net.Listen("tcp", addr); err == nil {
			_ = ln.Close()
			return addr
		}
	}
	t.Fatal("no free port")
	return ""
}

// testServer is an HTTP server in this process, closed with its connections.
func testServer(t *testing.T, h http.Handler) string {
	t.Helper()
	ts := httptest.NewServer(h)
	t.Cleanup(func() { ts.CloseClientConnections(); ts.Close() })
	return ts.URL
}

// fakeUpstream serves the generic upstream.
func fakeUpstream(t *testing.T) string {
	t.Helper()
	srv := fakeupstream.NewServer(fakeupstream.NewStore())
	return testServer(t, mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, nil))
}

// simulateRender serves the Render simulator at /mcp, taking simKey or a key from
// its token endpoint at /oauth/token.
func simulateRender(t *testing.T) (base string, sts *rendersim.STS) {
	t.Helper()
	srv, err := rendersim.New().Server()
	if err != nil {
		t.Fatal(err)
	}
	sts = &rendersim.STS{ClientID: stsClient, ClientSecret: stsSecret, TTL: 2 * time.Second}
	mux := http.NewServeMux()
	mux.Handle("/oauth/", sts)
	mux.Handle("/mcp", rendersim.HandlerWith(srv, func(h string) bool {
		key, ok := strings.CutPrefix(h, "Bearer ")
		return ok && (subtle.ConstantTimeCompare([]byte(key), []byte(simKey)) == 1 || sts.Valid(key))
	}))
	return testServer(t, mux), sts
}

// livePolicy is a copy of the repository's policy, served as a bundle.
type livePolicy struct {
	dir    string // the policy directory
	config string // OPA configuration that polls it every second
	server string
}

func servePolicy(t *testing.T) *livePolicy {
	t.Helper()
	dir := t.TempDir()
	p := &livePolicy{dir: filepath.Join(dir, "policies"), config: filepath.Join(dir, "opa.yaml")}
	if err := os.CopyFS(p.dir, os.DirFS("../../policies")); err != nil {
		t.Fatal(err)
	}
	p.server = testServer(t, &policy.BundleServer{Dir: p.dir})
	writeFile(t, p.config, "services: {policy: {url: "+p.server+"}}\n"+
		"bundles: {writ: {service: policy, resource: bundle.tar.gz, polling: {min_delay_seconds: 1, max_delay_seconds: 1}}}\n")
	return p
}

// edit changes the policy's settings (data.json).
func (p *livePolicy) edit(t *testing.T, change func(data, render map[string]any)) {
	t.Helper()
	path := filepath.Join(p.dir, "writ", "data.json")
	var data map[string]any
	if err := json.Unmarshal([]byte(readFile(t, path)), &data); err != nil {
		t.Fatal(err)
	}
	change(data, data["upstreams"].(map[string]any)["render"].(map[string]any))
	b, err := json.Marshal(data)
	if err != nil {
		t.Fatal(err)
	}
	// Renamed into place: the server may be reading it.
	writeFile(t, path+".new", string(b))
	if err := os.Rename(path+".new", path); err != nil {
		t.Fatal(err)
	}
}

func askForProduction(_, render map[string]any) { render["protected_action"] = "approve" }

// testGateway is a running `writ serve`.
type testGateway struct {
	dir, base, mcp, admin string
	log                   *syncBuffer
}

// serveGateway starts a gateway over HTTP, with an admin API, an audit log,
// and tokens.
func serveGateway(t *testing.T, env []string, args ...string) *testGateway {
	t.Helper()
	dir, addr, admin := t.TempDir(), freeAddr(t), freeAddr(t)
	g := &testGateway{dir: dir, base: "http://" + addr, mcp: "http://" + addr + "/mcp", admin: "http://" + admin}
	g.log = startWrit(t, dir, env, g.base+"/healthz", append([]string{
		"serve", "-listen", addr, "-admin-listen", admin, "-audit-db", filepath.Join(dir, "audit.db"), "-identity-dir", dir,
	}, args...)...)
	return g
}

// serveRender is serveGateway in front of the Render simulator.
func serveRender(t *testing.T, p *livePolicy, args ...string) *testGateway {
	t.Helper()
	sim, _ := simulateRender(t)
	return serveGateway(t, []string{"RENDER_API_KEY=" + simKey},
		append([]string{"-upstream-preset", "render", "-upstream-url", sim + "/mcp", "-policy-config", p.config}, args...)...)
}

// logged waits for a line in the gateway's log, which reaches the test a moment
// after the reply does. It returns the log up to then.
func (g *testGateway) logged(t *testing.T, pattern string) string {
	t.Helper()
	re := regexp.MustCompile(pattern)
	var text string
	e2e.Eventually(t, 5*time.Second, "log line "+pattern, func() bool {
		text = g.log.String() //nolint:forbidigo // this is the waiting
		return re.MatchString(text)
	})
	return text
}

// neverLogged fails the test if text is in the gateway's log by the time it
// stops. what names it in the failure, so a secret isn't repeated there.
func (g *testGateway) neverLogged(text, what string) {
	if g.log.never == nil {
		g.log.never = map[string]string{}
	}
	g.log.never[text] = what
}

// cli runs a command against the gateway's admin API.
func (g *testGateway) cli(t *testing.T, args ...string) output {
	t.Helper()
	return writ(t, g.dir, []string{"WRIT_ADMIN_URL=" + g.admin, "WRIT_ADMIN_TOKEN_FILE=" + filepath.Join(g.dir, adminapi.TokenFile)}, args...)
}

// ok is cli for a command that has to succeed; it returns stdout.
func (g *testGateway) ok(t *testing.T, args ...string) string {
	t.Helper()
	out := g.cli(t, args...)
	if out.code != 0 {
		t.Fatalf("writ %v: exit %d: %s%s", args, out.code, out.stdout, out.stderr)
	}
	return out.stdout
}

func (g *testGateway) issue(t *testing.T, args ...string) string {
	t.Helper()
	return strings.TrimSpace(g.ok(t, append([]string{"token", "issue", "-q"}, args...)...))
}

// adminGet reads the admin API with the admin token.
func (g *testGateway) adminGet(t *testing.T, path string) string {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, g.admin+path, nil)
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(readFile(t, filepath.Join(g.dir, adminapi.TokenFile))))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var b bytes.Buffer
	_, _ = b.ReadFrom(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s: %s %s", path, resp.Status, b.String())
	}
	return b.String()
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path) //nolint:gosec // test files
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}
