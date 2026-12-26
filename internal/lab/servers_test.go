package lab_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/brian-schoonmaker/writ/internal/fakeupstream"
	"github.com/brian-schoonmaker/writ/internal/lab"
	"github.com/brian-schoonmaker/writ/internal/policy"
)

// mcpServer serves the fake MCP server over HTTP, as a real one would be,
// and records the Authorization headers it's sent. token "" wants none.
func mcpServer(t *testing.T, token string) (url string, auths func() []string) {
	t.Helper()
	srv := fakeupstream.NewServer(fakeupstream.NewStore())
	h := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, nil)
	var mu sync.Mutex
	var seen []string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a := r.Header.Get("Authorization")
		mu.Lock()
		seen = append(seen, a)
		mu.Unlock()
		if token != "" && a != "Bearer "+token {
			http.Error(w, "no", http.StatusUnauthorized)
			return
		}
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(ts.Close)
	return ts.URL + "/mcp", func() []string { mu.Lock(); defer mu.Unlock(); return slices.Clone(seen) }
}

func urlSetup(t *testing.T, url, policy string) *lab.Setup {
	t.Helper()
	return mustSetup(t, `
apiVersion: writ.dev/v1alpha1
kind: Setup
name: real
upstream: {kind: url, name: notes, url: "`+url+`"}
agents:
  - {name: bot, onBehalfOf: alice, scopes: ["notes:destructive"]}
`+policy)
}

const notesSteps = `
  - {name: read, call: {agent: bot, tool: list_items}}
  - {name: write, call: {agent: bot, tool: create_item, args: {name: x}}}
`

func outcomes(r *lab.Result) string {
	out := []string{r.Error}
	for _, s := range r.Steps {
		if s.Call != nil {
			out = append(out, s.Name+"="+s.Call.Outcome)
		} else {
			out = append(out, s.Name+"!"+s.Error)
		}
	}
	return strings.TrimSpace(strings.Join(out, " "))
}

// A real server is read-only until its setup sets the mode.
func TestRealServersAreReadOnlyByDefault(t *testing.T) {
	url, _ := mcpServer(t, "")
	urls := &lab.Servers{AllowURLs: true}
	for name, tc := range map[string]struct{ policy, want string }{
		"by default":       {"", "read=ok write=denied"},
		"mode removed":     {"policy: {data: {upstreams: {notes: {mode: null}}}}", "read=ok write=denied"},
		"settings removed": {"policy: {data: {upstreams: null}}", "read=ok write=denied"},
		"another's mode":   {"policy: {data: {default_mode: readwrite, upstreams: {upstream: {mode: readwrite}}}}", "read=ok write=denied"},
		"allowed":          {"policy: {data: {upstreams: {notes: {mode: readwrite}}}}", "read=ok write=ok"},
	} {
		t.Run(name, func(t *testing.T) {
			res := lab.RunWith(t.Context(), urlSetup(t, url, tc.policy), mustScenario(t, scenario(notesSteps)), lab.Options{Servers: urls})
			if got := outcomes(res); got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

// Approval by tool class works for a server Writ knows nothing about.
func TestApprovalOnARealServer(t *testing.T) {
	url, _ := mcpServer(t, "")
	setup := urlSetup(t, url, `policy: {data: {upstreams: {notes: {mode: readwrite, approval_classes: [write, destructive]}}, approvers: {notes: [bob@example.com]}}}`)
	res := lab.RunWith(t.Context(), setup, mustScenario(t, scenario(`
  - {name: write, call: {agent: bot, tool: create_item, args: {name: x}}, expect: {waits: true, decision: approve}}
  - {approve: {by: alice@example.com}, expect: {refused: true}}
  - {approve: {by: bob@example.com}, expect: {outcome: ok, approver: bob@example.com}}
`)), lab.Options{Servers: &lab.Servers{AllowURLs: true}})
	if !res.Passed {
		t.Fatalf("%s", res.MarshalIndent())
	}
}

func TestURLsNeedAllowing(t *testing.T) {
	url, seen := mcpServer(t, "")
	for _, s := range []*lab.Servers{nil, {}} {
		res := lab.RunWith(t.Context(), urlSetup(t, url, ""), mustScenario(t, scenario(notesSteps)), lab.Options{Servers: s})
		if !strings.Contains(res.Error, "doesn't connect to servers by URL") {
			t.Errorf("%+v", res)
		}
		if err := s.SetToken(url, "x"); err == nil {
			t.Error("kept a token for a URL it can't use")
		}
	}
	if len(seen()) != 0 {
		t.Error("it connected anyway")
	}
}

func catalog(ctx context.Context, s *lab.Servers, spec lab.UpstreamSpec) (map[string]string, error) {
	tools, err := lab.Catalog(ctx, spec, s, nil)
	got := map[string]string{}
	for _, tl := range tools {
		got[tl.Name] = tl.Class
	}
	return got, err
}

func TestTokensGoOnlyToTheirURL(t *testing.T) {
	url, seen := mcpServer(t, "s3cret")
	other, otherSeen := mcpServer(t, "")
	s := &lab.Servers{AllowURLs: true}
	spec := lab.UpstreamSpec{Kind: lab.UpstreamURL, URL: url}

	if _, err := catalog(t.Context(), s, spec); err == nil || !strings.Contains(err.Error(), "wants a token") {
		t.Errorf("without a token: %v", err)
	}
	if err := s.SetToken(url, "wrong"); err != nil {
		t.Fatal(err)
	}
	if _, err := catalog(t.Context(), s, spec); err == nil || !strings.Contains(err.Error(), "refused the token") || strings.Contains(err.Error(), "wrong") {
		t.Errorf("a wrong token: %v", err)
	}
	if err := s.SetToken(url, "s3cret"); err != nil {
		t.Fatal(err)
	}
	got, err := catalog(t.Context(), s, spec)
	if err != nil || got["list_items"] != "read" || got["delete_item"] != "destructive" || got["reset_store"] != "unknown" {
		t.Errorf("%v %v", got, err)
	}
	if !slices.Contains(seen(), "Bearer s3cret") {
		t.Error("the token wasn't sent")
	}

	// Another server doesn't get it, by its own URL or by redirect.
	if _, err := catalog(t.Context(), s, lab.UpstreamSpec{Kind: lab.UpstreamURL, URL: other}); err != nil {
		t.Error(err)
	}
	redirect := httptest.NewServer(http.RedirectHandler(other, http.StatusTemporaryRedirect))
	defer redirect.Close()
	if err := s.SetToken(redirect.URL, "s3cret"); err != nil {
		t.Fatal(err)
	}
	if _, err := catalog(t.Context(), s, lab.UpstreamSpec{Kind: lab.UpstreamURL, URL: redirect.URL}); err == nil || !strings.Contains(err.Error(), "redirects elsewhere") {
		t.Errorf("redirect: %v", err)
	}
	for _, a := range otherSeen() {
		if a != "" {
			t.Errorf("another server was sent %q", a)
		}
	}

	if err := s.SetToken("http://example.com/mcp", "x"); err == nil || !strings.Contains(err.Error(), "https") {
		t.Errorf("a token over plain http: %v", err)
	}
	if err := s.SetToken(url, ""); err != nil || slices.Contains(s.TokenURLs(), url) {
		t.Errorf("forget: %v %v", err, s.TokenURLs())
	}
}

func TestConnectErrorsExplainWithoutQuoting(t *testing.T) {
	page := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("<html>hello")) }))
	defer page.Close()
	gone := httptest.NewServer(nil)
	gone.Close()
	for url, want := range map[string]string{
		page.URL + "/?key=k3y": "didn't answer as an MCP server",
		gone.URL + "/?key=k3y": "connection refused",
	} {
		_, err := catalog(t.Context(), &lab.Servers{AllowURLs: true}, lab.UpstreamSpec{Kind: lab.UpstreamURL, URL: url})
		if err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "k3y") {
			t.Errorf("%s: %v", url, err)
		}
	}
}

func writeServers(t *testing.T, y string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "servers.yaml")
	if err := os.WriteFile(p, []byte(y), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestListedServers(t *testing.T) {
	url, _ := mcpServer(t, "from-env")
	t.Setenv("NOTES_TOKEN", "from-env")
	s, err := lab.LoadServers(writeServers(t, `
servers:
  - {name: notes, description: Team notes, url: "`+url+`", tokenEnv: NOTES_TOKEN}
  - {name: local, command: [`+os.Args[0]+`, --secret-arg], env: [NOTES_TOKEN]}
`))
	if err != nil {
		t.Fatal(err)
	}
	got, err := catalog(t.Context(), s, lab.UpstreamSpec{Kind: lab.UpstreamServer, Name: "notes"})
	if err != nil || got["list_items"] != "read" {
		t.Errorf("%v %v", got, err)
	}
	if _, err := catalog(t.Context(), s, lab.UpstreamSpec{Kind: lab.UpstreamServer, Name: "other"}); err == nil || !strings.Contains(err.Error(), `no server named "other"`) {
		t.Errorf("unlisted: %v", err)
	}
	// What people see names no address, argument, or variable.
	b, _ := json.Marshal(s.List())
	if string(b) != `[{"name":"notes","description":"Team notes","type":"url"},{"name":"local","type":"command"}]` {
		t.Errorf("%s", b)
	}
}

func TestServersFileMistakes(t *testing.T) {
	t.Setenv("EMPTY_TOKEN", "")
	t.Setenv("SET_TOKEN", "x")
	for entry, want := range map[string]string{
		`{name: Bad Name, url: "http://localhost/mcp"}`: "name: want lowercase",
		`{name: a}`:                                                     "needs a url or a command",
		`{name: a, url: "ftp://x"}`:                                     "want http(s)",
		`{name: a, url: "http://u:p@localhost/"}`:                       "leave the user name and password out",
		`{name: a, url: "https://x/mcp", tokenEnv: EMPTY_TOKEN}`:        "$EMPTY_TOKEN is not set",
		`{name: a, url: "http://example.com/mcp", tokenEnv: SET_TOKEN}`: "a token needs https",
		`{name: a, command: [no-such-program-here]}`:                    "no-such-program-here",
		`{name: a, command: [sh], env: [NOT_SET_ANYWHERE]}`:             "$NOT_SET_ANYWHERE is not set",
		`{name: a, command: [sh], url: "http://localhost/mcp"}`:         "command doesn't go with url",
		`{name: a, url: "http://localhost/mcp", tokn: x}`:               `unknown field`,
		`{name: other, preset: render}`:                                 "the name must be render",
		"{name: a, command: [sh]}\n  - {name: a, command: [sh]}":        `duplicate name "a"`,
	} {
		if _, err := lab.LoadServers(writeServers(t, "servers:\n  - "+entry+"\n")); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", entry, err, want)
		}
	}
}

func TestRealUpstreamSpecs(t *testing.T) {
	const head = "apiVersion: writ.dev/v1alpha1\nkind: Setup\nname: x\nupstream: "
	for spec, want := range map[string]string{
		"{kind: url}":                                      "upstream.url: required",
		"{kind: url, url: 'file:///etc/passwd'}":           "want http(s)",
		"{kind: url, url: 'http://u:p@h/'}":                "leave the user name and password out",
		"{kind: url, url: 'http://h/', name: 'A b'}":       "upstream.name",
		"{kind: server}":                                   "upstream.name is required",
		"{kind: server, name: a, url: 'http://h/'}":        "goes with kind url",
		"{kind: fake, url: 'http://h/'}":                   "don't go with kind fake",
		"{kind: server, name: a, command: [sh, -c, 'id']}": "unknown field", // never from a setup
	} {
		if _, err := lab.ParseSetup([]byte(head + spec)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", spec, err, want)
		}
	}
	w := urlSetup(t, "http://h/mcp?key=1", "policy: {data: {upstreams: {notes: {approval_classes: [write]}}}}").Warnings()
	if len(w) != 2 || !strings.Contains(w[0], "has a query") || !strings.Contains(w[1], "no approvers") {
		t.Errorf("%q", w)
	}
}

// Tools a server doesn't label can't be used until the setup says what they
// do; then read-only and scopes apply to them like any others.
func TestToolClasses(t *testing.T) {
	url, _ := mcpServer(t, "")
	for name, tc := range map[string]struct{ classes, policy, want string }{
		"unlabelled":             {"", "", "reset=denied read=ok"},
		"read":                   {"reset_store: read", "", "reset=ok read=ok"},
		"destructive, read-only": {"reset_store: destructive", "", "reset=denied read=ok"},
		"destructive, allowed":   {"reset_store: destructive", "policy: {data: {upstreams: {notes: {mode: readwrite}}}}", "reset=ok read=ok"},
		"a wrong label":          {"list_items: write", "", "reset=denied read=denied"},
	} {
		t.Run(name, func(t *testing.T) {
			s := mustSetup(t, `
apiVersion: writ.dev/v1alpha1
kind: Setup
name: real
upstream: {kind: url, name: notes, url: "`+url+`", toolClasses: {`+tc.classes+`}}
agents: [{name: bot, scopes: ["notes:destructive"]}]
`+tc.policy)
			res := lab.RunWith(t.Context(), s, mustScenario(t, scenario(`
  - {name: reset, call: {agent: bot, tool: reset_store}}
  - {name: read, call: {agent: bot, tool: list_items}}
`)), lab.Options{Servers: &lab.Servers{AllowURLs: true}})
			if got := outcomes(res); got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
	got, err := catalog(t.Context(), &lab.Servers{AllowURLs: true}, lab.UpstreamSpec{Kind: lab.UpstreamURL, URL: url, ToolClasses: map[string]policy.Class{"reset_store": policy.Write}})
	if err != nil || got["reset_store"] != "write" || got["list_items"] != "read" {
		t.Errorf("catalog: %v %v", got, err)
	}
}
