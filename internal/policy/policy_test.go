package policy_test

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/open-policy-agent/opa/v1/format"
	"github.com/open-policy-agent/opa/v1/tester"

	"github.com/brian-schoonmaker/writ/internal/policy"
)

const policiesDir = "../../policies"

// The repo's Rego unit tests run as part of `go test`, so CI covers them.
func TestRegoPolicies(t *testing.T) {
	results, err := tester.Run(context.Background(), policiesDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(results) == 0 {
		t.Fatal("no Rego tests found")
	}
	for _, r := range results {
		if !r.Pass() {
			t.Errorf("%s.%s: %v", r.Package, r.Name, r.Error)
		}
	}
}

// Like gofmt, for the policies.
func TestRegoIsFormatted(t *testing.T) {
	files, err := filepath.Glob(filepath.Join(policiesDir, "*", "*.rego"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no policies found: %v", err)
	}
	for _, path := range files {
		src, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		want, err := format.Source(path, src)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(src, want) {
			t.Errorf("%s isn't formatted; run: opa fmt -w policies", path)
		}
	}
}

func ptr[T any](v T) *T { return &v }

func TestAnnotationProfile(t *testing.T) {
	tests := []struct {
		name string
		ann  *mcp.ToolAnnotations
		want policy.Class
	}{
		{"no annotations", nil, policy.Unknown},
		{"read-only", &mcp.ToolAnnotations{ReadOnlyHint: true}, policy.Read},
		{"explicitly non-destructive", &mcp.ToolAnnotations{DestructiveHint: ptr(false)}, policy.Write},
		{"explicitly destructive", &mcp.ToolAnnotations{DestructiveHint: ptr(true)}, policy.Destructive},
		{"destructive by MCP default", &mcp.ToolAnnotations{}, policy.Destructive},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := policy.AnnotationProfile{}.Classify(&mcp.Tool{Name: "x", Annotations: tc.ann})
			if got != tc.want {
				t.Errorf("got %s, want %s", got, tc.want)
			}
		})
	}
}

func TestOverrides(t *testing.T) {
	p := policy.Overrides{Base: policy.AnnotationProfile{}, Tools: map[string]policy.Class{"list_workspaces": policy.Read}}
	if got := p.Classify(&mcp.Tool{Name: "list_workspaces", Annotations: &mcp.ToolAnnotations{}}); got != policy.Read {
		t.Errorf("override ignored: %s", got)
	}
	if got := p.Classify(&mcp.Tool{Name: "other"}); got != policy.Unknown {
		t.Errorf("base not used: %s", got)
	}
}

func TestCheckToolClasses(t *testing.T) {
	if err := policy.CheckToolClasses(map[string]policy.Class{"a": policy.Read, "b": policy.Write, "c": policy.Destructive}); err != nil {
		t.Error(err)
	}
	for _, bad := range []map[string]policy.Class{{"a": "raed"}, {"a": policy.Unknown}, {"a": ""}, {"": policy.Read}} {
		if policy.CheckToolClasses(bad) == nil {
			t.Errorf("accepted %v", bad)
		}
	}
}

// copyPolicies copies the repo's policies into a temp dir tests can edit.
func copyPolicies(t *testing.T) string {
	t.Helper()
	dst := t.TempDir()
	err := filepath.WalkDir(policiesDir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(policiesDir, path)
		if d.IsDir() {
			return os.MkdirAll(filepath.Join(dst, rel), 0o755)
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(dst, rel), b, 0o600)
	})
	if err != nil {
		t.Fatal(err)
	}
	return dst
}

func TestBuildBundle(t *testing.T) {
	tarball, rev, err := policy.BuildBundle(policiesDir, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(tarball) == 0 || len(rev) != 12 {
		t.Fatalf("tarball %d bytes, revision %q", len(tarball), rev)
	}
	_, rev2, _ := policy.BuildBundle(policiesDir, "")
	if rev != rev2 {
		t.Errorf("revision not stable: %s vs %s", rev, rev2)
	}
}

func TestBuildBundleRejectsBrokenPolicy(t *testing.T) {
	dir := copyPolicies(t)
	bad := filepath.Join(dir, "writ", "broken.rego")
	if err := os.WriteFile(bad, []byte("package writ.authz\n\nnope := undefined_function(1)\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := policy.BuildBundle(dir, ""); err == nil || !strings.Contains(err.Error(), "compile policies") {
		t.Fatalf("want a compile error, got %v", err)
	}
}

func TestBundleServerETagAndLastGood(t *testing.T) {
	dir := copyPolicies(t)
	ts := httptest.NewServer(&policy.BundleServer{Dir: dir})
	defer ts.Close()

	resp, err := http.Get(ts.URL + "/bundle.tar.gz")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	etag := resp.Header.Get("ETag")
	if resp.StatusCode != 200 || etag == "" {
		t.Fatalf("status %d etag %q", resp.StatusCode, etag)
	}

	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/bundle.tar.gz", nil)
	req.Header.Set("If-None-Match", etag)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNotModified {
		t.Errorf("unchanged bundle: status %d, want 304", resp.StatusCode)
	}

	// Break the policy: the server keeps serving the last good bundle.
	_ = os.WriteFile(filepath.Join(dir, "writ", "broken.rego"), []byte("package writ.authz\nx := \n"), 0o600)
	resp, _ = http.DefaultClient.Do(req)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNotModified {
		t.Errorf("broken policy should keep the last good bundle (304), got %d", resp.StatusCode)
	}
	resp, _ = http.Get(ts.URL + "/status")
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("/status should report the error, got %d", resp.StatusCode)
	}
}

func opaConfigHTTP(url string) []byte {
	return []byte(`
services:
  bundles:
    url: ` + url + `
bundles:
  writ:
    service: bundles
    resource: bundle.tar.gz
    polling: {min_delay_seconds: 1, max_delay_seconds: 1}
`)
}

func newEngine(t *testing.T, config []byte) *policy.OPA {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	e, err := policy.NewOPA(ctx, config, "test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.Close(context.Background()) })
	return e
}

func in(upstream, tool string, class policy.Class) policy.Input {
	return policy.Input{Upstream: upstream, Tool: policy.ToolInput{Name: tool, Class: class}, Args: map[string]any{},
		Agent: &policy.Agent{ID: "test-bot", Scopes: []string{"*"}}}
}

func TestOPAFromBundleService(t *testing.T) {
	dir := copyPolicies(t)
	ts := httptest.NewServer(&policy.BundleServer{Dir: dir})
	defer ts.Close()
	e := newEngine(t, opaConfigHTTP(ts.URL))
	ctx := context.Background()

	d, err := e.Decide(ctx, in("render", "trigger_deploy", policy.Destructive))
	if err != nil || !d.Allow {
		t.Fatalf("readwrite deploy: %+v %v", d, err)
	}
	if d.ID == "" || len(d.Revision) != 12 {
		t.Errorf("decision id %q revision %q", d.ID, d.Revision)
	}
	firstRev := d.Revision

	d, _ = e.Decide(ctx, in("fake", "reset_store", policy.Unknown))
	if d.Allow || len(d.Reasons) != 1 {
		t.Errorf("unknown class should be denied with a reason: %+v", d)
	}

	// Hot reload: switch render to read-only and wait for the next poll.
	data := `{"allow_anonymous":true,"default_mode":"readwrite","upstreams":{"render":{"mode":"readonly"}}}`
	if err := os.WriteFile(filepath.Join(dir, "writ", "data.json"), []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		d, _ = e.Decide(ctx, in("render", "trigger_deploy", policy.Destructive))
		if !d.Allow {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("policy change not picked up within 10s")
		}
		time.Sleep(200 * time.Millisecond)
	}
	if d.Revision == firstRev || !strings.Contains(strings.Join(d.Reasons, " "), "read-only") {
		t.Errorf("after reload: %+v (first revision %s)", d, firstRev)
	}
}

func TestOPAFromFileBundle(t *testing.T) {
	tarball, rev, err := policy.BuildBundle(policiesDir, "")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "bundle.tar.gz")
	if err := os.WriteFile(path, tarball, 0o600); err != nil {
		t.Fatal(err)
	}
	e := newEngine(t, []byte("bundles:\n  writ:\n    resource: file://"+path+"\n"))
	d, err := e.Decide(context.Background(), in("render", "list_services", policy.Read))
	if err != nil || !d.Allow || d.Revision != rev {
		t.Fatalf("file bundle: %+v %v (want revision %s)", d, err, rev)
	}
}

func TestOPAWaitsForBundle(t *testing.T) {
	ts := httptest.NewServer(http.NotFoundHandler()) // never serves a bundle
	defer ts.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if _, err := policy.NewOPA(ctx, opaConfigHTTP(ts.URL), "test"); err == nil {
		t.Fatal("want an error when no bundle ever loads")
	}
}

func TestLoadOPAConfigExpandsEnv(t *testing.T) {
	path := filepath.Join(t.TempDir(), "opa.yaml")
	_ = os.WriteFile(path, []byte("# credentials come from ${VAR}\ntoken: ${WRIT_TEST_OPA_TOKEN}\nregex: a$b\n"), 0o600)

	t.Setenv("WRIT_TEST_OPA_TOKEN", "s3cret")
	b, err := policy.LoadOPAConfig(path)
	if err != nil || string(b) != "# credentials come from ${VAR}\ntoken: s3cret\nregex: a$b\n" {
		t.Fatalf("got %q, %v", b, err)
	}

	os.Unsetenv("WRIT_TEST_OPA_TOKEN")
	if _, err := policy.LoadOPAConfig(path); err == nil || !strings.Contains(err.Error(), "WRIT_TEST_OPA_TOKEN") {
		t.Fatalf("want an error naming the unset variable, got %v", err)
	}
}

// engineFor runs the policy in a directory.
func engineFor(t *testing.T, dir string) *policy.OPA {
	t.Helper()
	e, _, err := policy.NewOPAFromFS(t.Context(), os.DirFS(dir), "test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.Close(context.Background()) })
	return e
}

func TestOPAApprovalDecision(t *testing.T) {
	dir := copyPolicies(t)
	data := `{"allow_anonymous":true,"default_mode":"readwrite","upstreams":{"render":{"mode":"readwrite",
		"environments":{"evm-p":"production"},"protected_environments":["production"],
		"protected_action":"approve","approval_timeout_seconds":45}}}`
	if err := os.WriteFile(filepath.Join(dir, "writ", "data.json"), []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	e := engineFor(t, dir)

	in := in("render", "trigger_deploy", policy.Destructive)
	in.Resources = []policy.Resource{{Type: "service", ID: "srv-1", Name: "api", EnvironmentID: "evm-p", Resolved: true}}
	in.Agent = &policy.Agent{ID: "deploy-bot", OnBehalfOf: "alice", Scopes: []string{"render:destructive"}}
	d, err := e.Decide(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	if d.Allow || !d.RequireApproval || d.ApprovalTimeout != 45*time.Second || len(d.Reasons) != 1 {
		t.Fatalf("decision: %+v", d)
	}
}

func TestOPAApproverDecision(t *testing.T) {
	e := engineFor(t, policiesDir) // the repo's data.json: alice and bob approve render

	req := policy.ApprovalRequest{ID: "a1", Upstream: "render", Tool: "trigger_deploy", Class: "destructive", Agent: "deploy-bot", OnBehalfOf: "alice"}
	for _, tc := range []struct {
		email string
		allow bool
	}{
		{"bob@example.com", true},
		{"alice@example.com", false},   // two-person rule
		{"mallory@example.net", false}, // not an approver
	} {
		d, err := e.DecideApprover(context.Background(), policy.ApproverInput{Approver: policy.Approver{Email: tc.email}, Request: req})
		if err != nil {
			t.Fatal(err)
		}
		if d.Allow != tc.allow || (!d.Allow && len(d.Reasons) == 0) {
			t.Errorf("%s: %+v", tc.email, d)
		}
	}
}

func TestOPAViewerDecision(t *testing.T) {
	e := engineFor(t, policiesDir) // repo data: alice and bob approve render
	for email, want := range map[string]bool{"bob@example.com": true, "alice@example.com": true, "mallory@example.net": false} {
		d, err := e.DecideViewer(context.Background(), policy.ApproverInput{Approver: policy.Approver{Email: email}, Request: policy.ApprovalRequest{Upstream: "render"}})
		if err != nil || d.Allow != want {
			t.Errorf("%s: %+v %v", email, d, err)
		}
	}
}

// The repository's own settings require a token and refuse production
// deploys. simulators.json, which the Docker setup adds, lets anyone read and
// asks a person about those deploys.
func TestSimulatorSettings(t *testing.T) {
	const simulators = "../../deploy/opa/simulators.json"
	read := policy.Input{Upstream: "render", Tool: policy.ToolInput{Name: "list_services", Class: policy.Read}}
	deploy := policy.Input{Upstream: "render", Tool: policy.ToolInput{Name: "trigger_deploy", Class: policy.Destructive},
		Agent:     &policy.Agent{ID: "deploy-bot", OnBehalfOf: "alice", Scopes: []string{"render:destructive"}},
		Resources: []policy.Resource{{Type: "service", ID: "srv-1", EnvironmentID: "evm-sim-production", Resolved: true}}}
	for settings, simulated := range map[string]bool{"": false, simulators: true} {
		tarball, _, err := policy.BuildBundle(policiesDir, settings)
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(t.TempDir(), "b.tar.gz")
		if err := os.WriteFile(path, tarball, 0o600); err != nil {
			t.Fatal(err)
		}
		e, err := policy.NewOPA(t.Context(), []byte("bundles: {writ: {resource: 'file://"+path+"'}}"), "test")
		if err != nil {
			t.Fatal(err)
		}
		defer e.Close(context.Background())
		if d, err := e.Decide(t.Context(), read); err != nil || d.Allow != simulated {
			t.Errorf("settings %q: anonymous read: allow %v (%v), want %v", settings, d.Allow, err, simulated)
		}
		if d, err := e.Decide(t.Context(), deploy); err != nil || d.Allow || d.RequireApproval != simulated || !strings.Contains(strings.Join(d.Reasons, " "), "protected environment") {
			t.Errorf("settings %q: production deploy: %+v (%v)", settings, d, err)
		}
	}
}

func TestBrokenSettingsAreRejected(t *testing.T) {
	bad := filepath.Join(t.TempDir(), "s.json")
	if err := os.WriteFile(bad, []byte(`{"allow_anonymous": tru`), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{bad, bad + ".missing"} {
		if _, _, err := policy.BuildBundle(policiesDir, path); err == nil || !strings.Contains(err.Error(), "policy settings") {
			t.Errorf("%s: %v", path, err)
		}
	}
}

func TestHiddenTools(t *testing.T) {
	list := policy.ListInput{Upstream: "fake", Agent: &policy.Agent{ID: "bot", Scopes: []string{"fake:read"}},
		Tools: []policy.ToolInput{{Name: "look", Class: policy.Read}, {Name: "wipe", Class: policy.Destructive}}}
	engine := func(dir string) *policy.OPA {
		e, _, err := policy.NewOPAFromFS(t.Context(), os.DirFS(dir), "test")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { e.Close(context.Background()) })
		return e
	}
	hidden, err := engine(policiesDir).HiddenTools(t.Context(), list)
	if err != nil || len(hidden) != 1 || len(hidden["wipe"]) != 1 || !strings.Contains(hidden["wipe"][0], "it grants: fake:read") {
		t.Errorf("hidden: %v %v", hidden, err)
	}

	// A bundle from before the rule existed.
	old := copyPolicies(t)
	if err := os.Remove(filepath.Join(old, "writ", "tools.rego")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(old, "writ", "tools_test.rego")); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if hidden, err := engine(old).HiddenTools(t.Context(), list); err == nil {
		t.Errorf("without the rule: %v", hidden)
	}
}
