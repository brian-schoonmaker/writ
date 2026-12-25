// Package e2e has what Writ's end-to-end tests share: an MCP client, a
// browser that signs in through the dev IdP, and waiting for things to
// happen. cmd/writ, test/compose, and test/kind use it.
package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Eventually fails the test unless ok returns true within timeout.
func Eventually(t testing.TB, timeout time.Duration, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(timeout); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("after %s, still waiting for: %s", timeout, what)
}

// Contains fails the test for each want missing from got.
func Contains(t testing.TB, got string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(got, w) {
			t.Errorf("missing %q in:\n%s", w, got)
		}
	}
}

// Get fetches url and returns the status and body.
func Get(t testing.TB, c *http.Client, url string) (int, string) {
	t.Helper()
	resp, err := c.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	return resp.StatusCode, read(t, resp)
}

func read(t testing.TB, resp *http.Response) string {
	t.Helper()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// Up reports whether url answers at all.
func Up(url string) bool {
	c := &http.Client{Timeout: 2 * time.Second}
	resp, err := c.Get(url)
	if err != nil {
		return false
	}
	_ = resp.Body.Close()
	return true
}

// Agent is an MCP client session.
type Agent struct{ *mcp.ClientSession }

// Result is what a tool call gave the agent.
type Result struct {
	Text    string // the text content, or the protocol error
	IsError bool
}

type bearer string

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	if b != "" {
		r = r.Clone(r.Context())
		r.Header.Set("Authorization", "Bearer "+string(b))
	}
	return http.DefaultTransport.RoundTrip(r)
}

// Dial opens an MCP session at url with an agent token ("" for none).
func Dial(url, token string) (*Agent, error) {
	return dial(&mcp.StreamableClientTransport{Endpoint: url, HTTPClient: &http.Client{Transport: bearer(token)}})
}

func dial(tr mcp.Transport) (*Agent, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "e2e", Version: "1"}, nil).Connect(ctx, tr, nil)
	if err != nil {
		return nil, err
	}
	return &Agent{cs}, nil
}

// Connect is Dial for the length of a test.
func Connect(t testing.TB, url, token string) *Agent {
	t.Helper()
	a, err := Dial(url, token)
	if err != nil {
		t.Fatalf("connect to %s: %v", url, err)
	}
	t.Cleanup(func() { _ = a.Close() })
	return a
}

// ConnectStdio opens an MCP session over a command's stdin and stdout.
func ConnectStdio(t testing.TB, cmd *exec.Cmd) *Agent {
	t.Helper()
	a, err := dial(&mcp.CommandTransport{Command: cmd})
	if err != nil {
		t.Fatalf("connect to %v: %v", cmd.Args, err)
	}
	t.Cleanup(func() { _ = a.Close() })
	return a
}

// Call calls a tool; args is a JSON object ("" for none).
func (a *Agent) Call(tool, args string) Result {
	if args == "" {
		args = "{}"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	res, err := a.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: json.RawMessage(args)})
	if err != nil {
		return Result{Text: err.Error(), IsError: true}
	}
	var text []string
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			text = append(text, tc.Text)
		}
	}
	return Result{Text: strings.Join(text, "\n"), IsError: res.IsError}
}

// MustCall is Call for a call that has to succeed.
func (a *Agent) MustCall(t testing.TB, tool, args string) string {
	t.Helper()
	res := a.Call(tool, args)
	if res.IsError {
		t.Fatalf("%s %s: %s", tool, args, res.Text)
	}
	return res.Text
}

// MustFail is Call for a call that has to fail, saying want.
func (a *Agent) MustFail(t testing.TB, tool, args, want string) {
	t.Helper()
	if res := a.Call(tool, args); !res.IsError || !strings.Contains(res.Text, want) {
		t.Fatalf("%s %s: got %+v, want an error with %q", tool, args, res, want)
	}
}

// NewClient is an HTTP client that keeps cookies.
func NewClient() *http.Client {
	jar, _ := cookiejar.New(nil)
	return &http.Client{Jar: jar, Timeout: 30 * time.Second}
}

var userLink = regexp.MustCompile(`href="(/authorize/as\?[^"]+)"`)

// SignIn opens a page that needs sign-in, picks user on the dev IdP's page,
// and returns the page the browser lands on.
func SignIn(t testing.TB, c *http.Client, page, user string) (status int, body, landed string) {
	t.Helper()
	resp, err := c.Get(page)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	idpPage := read(t, resp)
	for _, m := range userLink.FindAllStringSubmatch(idpPage, -1) {
		link := html.UnescapeString(m[1])
		if !strings.HasSuffix(link, "user="+url.QueryEscape(user)) {
			continue
		}
		u, err := resp.Request.URL.Parse(link)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := c.Get(u.String())
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		return resp.StatusCode, read(t, resp), resp.Request.URL.String()
	}
	t.Fatalf("no sign-in link for %s at %s:\n%s", user, resp.Request.URL, idpPage)
	return 0, "", ""
}

var csrfField = regexp.MustCompile(`name="csrf" value="([^"]+)"`)

// CSRF finds the CSRF token of the form on a page.
func CSRF(t testing.TB, page string) string {
	t.Helper()
	m := csrfField.FindStringSubmatch(page)
	if m == nil {
		t.Fatalf("no CSRF token in page:\n%s", page)
	}
	return m[1]
}

// Decide submits the form on an approvals site request page. It works
// without buttons too, as a forged form would.
func Decide(t testing.TB, c *http.Client, requestURL, action, comment string) (int, string) {
	t.Helper()
	_, page := Get(t, c, requestURL)
	resp, err := c.PostForm(requestURL, url.Values{"csrf": {CSRF(t, page)}, "action": {action}, "comment": {comment}})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	return resp.StatusCode, read(t, resp)
}

// Root is the repository's root directory. Tests in test/ run commands
// there, as a person following the README would.
const Root = "../.."

// Run runs a command from the repository's root with extra environment
// variables and returns its combined output.
func Run(env []string, name string, args ...string) (string, error) {
	c := exec.Command(name, args...) //nolint:gosec // commands the tests spell out
	c.Dir = Root
	c.Env = append(os.Environ(), env...)
	out, err := c.CombinedOutput()
	if err != nil {
		return string(out), fmt.Errorf("%s: %w\n%s", strings.Join(c.Args, " "), err, out)
	}
	return string(out), nil
}

// MustRun is Run for a command that has to succeed.
func MustRun(t testing.TB, env []string, name string, args ...string) string {
	t.Helper()
	out, err := Run(env, name, args...)
	if err != nil {
		t.Fatal(err)
	}
	return out
}
