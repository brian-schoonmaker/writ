package adminapi_test

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/brian-schoonmaker/writ/internal/adminapi"
	"github.com/brian-schoonmaker/writ/internal/approval"
	"github.com/brian-schoonmaker/writ/internal/audit"
	"github.com/brian-schoonmaker/writ/internal/gateway"
	"github.com/brian-schoonmaker/writ/internal/identity"
	"github.com/brian-schoonmaker/writ/internal/policy"
	"github.com/brian-schoonmaker/writ/internal/upstream"
	"github.com/brian-schoonmaker/writ/policies"
)

const adminToken = "test-admin-token-0123456789"

// newAPI is an admin API with every endpoint on.
func newAPI(t *testing.T) (*adminapi.API, *httptest.Server) {
	t.Helper()
	dir := t.TempDir()
	iss, err := identity.Open(filepath.Join(dir, "k"), filepath.Join(dir, "t.db"), "writ:render")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = iss.Close() })
	db, err := audit.Open(filepath.Join(dir, "audit.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	t.Setenv("ADMINAPI_TEST_KEY", "rnd_upstream_secret")
	api := &adminapi.API{
		Token: adminToken, Issuer: iss, Audit: db, Approvals: approval.NewStore(), Tools: &fakeTools{},
		Upstream: &upstream.HTTP{ID: "render", Credentials: upstream.EnvToken{Var: "ADMINAPI_TEST_KEY"}},
		Log:      slog.New(slog.DiscardHandler),
	}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { api.Handler().ServeHTTP(w, r) }))
	t.Cleanup(ts.Close)
	return api, ts
}

func do(t *testing.T, method, url, body string, headers map[string]string) (int, string) {
	t.Helper()
	req, err := http.NewRequest(method, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range headers {
		if k == "Host" {
			req.Host = v
			continue
		}
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func bearer(tok string) map[string]string { return map[string]string{"Authorization": "Bearer " + tok} }

var endpoints = []struct{ method, path string }{
	{"POST", "/tokens"}, {"GET", "/tokens"}, {"POST", "/tokens/tok_x/revoke"},
	{"GET", "/approvals"}, {"GET", "/approvals/apr-x"}, {"POST", "/approvals/apr-x/approve"}, {"POST", "/approvals/apr-x/deny"},
	{"GET", "/audit/events"}, {"GET", "/audit/head"}, {"GET", "/audit/verify"}, {"GET", "/audit/public-key"},
	{"GET", "/tools"}, {"POST", "/tools/x/accept"},
	{"GET", "/report/privileges"}, {"GET", "/credentials"}, {"GET", "/no-such-page"}, {"GET", "/"},
}

func TestEveryEndpointNeedsTheAdminToken(t *testing.T) {
	api, ts := newAPI(t)
	for _, e := range endpoints {
		for name, h := range map[string]map[string]string{
			"no token": nil, "wrong token": bearer("test-admin-token-9876543210"), "empty token": bearer(""),
			"basic auth": {"Authorization": "Basic " + adminToken},
			// What used to be enough: a header any local process can send.
			"old CSRF headers": {"X-Writ-Admin": "1", "X-Writ-Approval": "1", "Content-Type": "application/json"},
		} {
			if code, _ := do(t, e.method, ts.URL+e.path, `{"agent":"evil","scopes":["*"]}`, h); code != http.StatusUnauthorized {
				t.Errorf("%s %s with %s: %d, want 401", e.method, e.path, name, code)
			}
		}
		if code, _ := do(t, e.method, ts.URL+e.path, "{}", bearer(adminToken)); code == http.StatusUnauthorized {
			t.Errorf("%s %s with the token: 401", e.method, e.path)
		}
	}
	if recs, _ := api.Issuer.List(context.Background(), true); len(recs) != 0 {
		t.Errorf("tokens were minted without the admin token: %+v", recs)
	}
	for _, path := range []string{"/healthz", "/.well-known/jwks.json"} {
		if code, _ := do(t, "GET", ts.URL+path, "", nil); code != http.StatusOK {
			t.Errorf("%s should stay open: %d", path, code)
		}
	}
	// An API that lost its token serves nobody.
	api.Token = ""
	if code, _ := do(t, "GET", ts.URL+"/tokens", "", bearer("")); code != http.StatusUnauthorized {
		t.Errorf("no token configured: %d, want 401", code)
	}
}

// A web page can reach loopback, by DNS rebinding for one. It can't hide
// that it runs in a browser.
func TestBrowsersAreRefused(t *testing.T) {
	_, ts := newAPI(t)
	for name, h := range map[string]map[string]string{
		"rebound page posting": {"Origin": "http://rebind.example:9791", "Host": "rebind.example:9791"},
		"rebound page reading": {"Sec-Fetch-Site": "same-origin", "Host": "rebind.example:9791"},
	} {
		h["Authorization"] = "Bearer " + adminToken
		if code, _ := do(t, "GET", ts.URL+"/tokens", "", h); code != http.StatusForbidden {
			t.Errorf("%s: %d, want 403", name, code)
		}
	}
}

// fakeTools has one held tool, "look", with digest "d1".
type fakeTools struct{ by string }

func (*fakeTools) Tools() []gateway.ToolInfo {
	return []gateway.ToolInfo{{Name: "look", Status: gateway.ToolChanged, Digest: "d1"}}
}

func (f *fakeTools) AcceptTool(name, digest, by string) (gateway.ToolInfo, error) {
	switch {
	case name == "a/b":
		return gateway.ToolInfo{}, gateway.ErrNotHeld
	case name != "look":
		return gateway.ToolInfo{}, gateway.ErrNoSuchTool
	case digest != "d1":
		return gateway.ToolInfo{}, gateway.ErrToolChanged
	}
	f.by = by
	return gateway.ToolInfo{Name: name, Status: gateway.ToolAccepted}, nil
}

func TestTools(t *testing.T) {
	api, ts := newAPI(t)
	if code, out := do(t, "GET", ts.URL+"/tools", "", bearer(adminToken)); code != http.StatusOK || !strings.Contains(out, `"changed"`) {
		t.Errorf("list: %d %s", code, out)
	}
	for _, tc := range []struct {
		name, body string
		code       int
	}{
		{"look", `{"digest":"d0","by":"bob"}`, http.StatusConflict},
		{"look", `{}`, http.StatusConflict}, // saying what you looked at isn't optional
		{"nope", `{"digest":"d1"}`, http.StatusNotFound},
		{"a%2Fb", `{"digest":"d1"}`, http.StatusConflict}, // servers choose the names
		{"look", `{"digest":"d1","by":"bob"}`, http.StatusOK},
	} {
		if code, out := do(t, "POST", ts.URL+"/tools/"+tc.name+"/accept", tc.body, bearer(adminToken)); code != tc.code {
			t.Errorf("accept %s %s: %d %s, want %d", tc.name, tc.body, code, out, tc.code)
		}
	}
	if by := api.Tools.(*fakeTools).by; by != "bob" {
		t.Errorf("accepted by %q", by)
	}
}

func TestTokenLifecycle(t *testing.T) {
	api, ts := newAPI(t)
	for name, body := range map[string]string{
		"not JSON":      `agent=evil`,
		"unknown scope": `{"agent":"a","scopes":["render:admin"]}`,
		"no scope":      `{"agent":"a"}`,
		"over 24h":      `{"agent":"a","scopes":["*"],"ttl":"25h"}`,
		"bad ttl":       `{"agent":"a","scopes":["*"],"ttl":"soon"}`,
	} {
		if code, _ := do(t, "POST", ts.URL+"/tokens", body, bearer(adminToken)); code != http.StatusBadRequest {
			t.Errorf("%s: %d, want 400", name, code)
		}
	}
	code, out := do(t, "POST", ts.URL+"/tokens", `{"agent":"bot","onBehalfOf":"alice","scopes":["render:read"],"ttl":"5m"}`, bearer(adminToken))
	var issued struct {
		Token  string
		Record identity.Record
	}
	if err := json.Unmarshal([]byte(out), &issued); code != http.StatusOK || err != nil || issued.Token == "" {
		t.Fatalf("issue: %d %s", code, out)
	}
	if life := issued.Record.Expires.Sub(issued.Record.Issued); life != 5*time.Minute {
		t.Errorf("lifetime %s", life)
	}
	if _, list := do(t, "GET", ts.URL+"/tokens", "", bearer(adminToken)); !strings.Contains(list, issued.Record.ID) || strings.Contains(list, issued.Token) {
		t.Errorf("the list names tokens but never shows them: %s", list)
	}
	if code, _ := do(t, "POST", ts.URL+"/tokens/"+issued.Record.ID+"/revoke", "", bearer(adminToken)); code != http.StatusOK {
		t.Errorf("revoke: %d", code)
	}
	if _, _, err := api.Issuer.Verify(issued.Token); err == nil {
		t.Error("revoked token still verifies")
	}
	if code, _ := do(t, "POST", ts.URL+"/tokens/tok_nope/revoke", "", bearer(adminToken)); code != http.StatusNotFound {
		t.Errorf("revoke unknown: %d", code)
	}
}

func submit(t *testing.T, s *approval.Store) approval.Request {
	t.Helper()
	r, err := s.Submit(context.Background(), approval.Request{Upstream: "render", Tool: "trigger_deploy", Agent: "deploy-bot", OnBehalfOf: "alice"}, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestApproverPolicyAppliesHere(t *testing.T) {
	api, ts := newAPI(t)
	opa, _, err := policy.NewOPAFromFS(context.Background(), policies.FS, "test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { opa.Close(context.Background()) })
	api.Approvers = opa
	r := submit(t, api.Approvals)
	decide := func(action, who string) (int, string) {
		return do(t, "POST", ts.URL+"/approvals/"+r.ID+"/"+action, `{"approver":"`+who+`"}`, bearer(adminToken))
	}
	for who, want := range map[string]string{
		"alice@example.com":   "two-person rule",
		"ALICE@example.com":   "two-person rule",
		"mallory@example.net": "is not an approver",
	} {
		for _, action := range []string{"approve", "deny"} {
			if code, out := decide(action, who); code != http.StatusForbidden || !strings.Contains(out, want) {
				t.Errorf("%s as %s: %d %s", action, who, code, out)
			}
		}
	}
	if code, _ := decide("approve", " "); code != http.StatusBadRequest {
		t.Errorf("no name: %d", code)
	}
	if got, _ := api.Approvals.Get(r.ID); got.Status != approval.Pending {
		t.Fatalf("a refused decision changed the request: %+v", got)
	}
	if code, out := decide("approve", "bob@example.com"); code != http.StatusOK || !strings.Contains(out, `"via":"admin"`) {
		t.Fatalf("bob: %d %s", code, out)
	}
	if code, _ := decide("deny", "bob@example.com"); code != http.StatusConflict {
		t.Errorf("deciding twice: %d, want 409", code)
	}
}

// Where approvers can sign in, a name typed into a command isn't enough.
func TestApprovalsAreReadOnlyBesideAnApprovalsSite(t *testing.T) {
	api, ts := newAPI(t)
	r := submit(t, api.Approvals)
	code, out := do(t, "POST", ts.URL+"/approvals/"+r.ID+"/approve", `{"approver":"bob@example.com"}`, bearer(adminToken))
	if code != http.StatusForbidden || !strings.Contains(out, "approvals site") {
		t.Errorf("approve: %d %s", code, out)
	}
	if _, out := do(t, "GET", ts.URL+"/approvals?status=pending", "", bearer(adminToken)); !strings.Contains(out, r.ID) {
		t.Errorf("listing still works: %s", out)
	}
}

func TestCredentialsNeverShowTheSecret(t *testing.T) {
	_, ts := newAPI(t)
	code, out := do(t, "GET", ts.URL+"/credentials", "", bearer(adminToken))
	if code != http.StatusOK || !strings.Contains(out, "env ADMINAPI_TEST_KEY") || strings.Contains(out, "rnd_") {
		t.Errorf("credentials: %d %s", code, out)
	}
}

// An API built without a token is closed, not open to an empty one.
func TestNoTokenConfiguredRefusesEverything(t *testing.T) {
	api, _ := newAPI(t)
	api.Token = ""
	req := httptest.NewRequest(http.MethodGet, "/tokens", nil)
	req.Header.Set("Authorization", "Bearer ")
	rec := httptest.NewRecorder()
	api.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("status %d, want 401", rec.Code)
	}
}

func TestServerToken(t *testing.T) {
	t.Setenv(adminapi.TokenEnv, "")
	path := filepath.Join(t.TempDir(), adminapi.TokenFile)
	tok, err := adminapi.ServerToken(path)
	if err != nil || len(tok) < 40 {
		t.Fatalf("created token %q: %v", tok, err)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("token file: %v %v, want 0600", info.Mode(), err)
	}
	if again, err := adminapi.ServerToken(path); err != nil || again != tok {
		t.Errorf("the token must survive a restart: %q %v", again, err)
	}

	t.Setenv(adminapi.TokenEnv, adminToken)
	if got, err := adminapi.ServerToken(path); err != nil || got != adminToken {
		t.Errorf("the variable takes precedence: %q %v", got, err)
	}
	if _, inherited := os.LookupEnv(adminapi.TokenEnv); inherited {
		t.Error("a child process would inherit the admin token")
	}

	t.Setenv(adminapi.TokenEnv, "short")
	if _, err := adminapi.ServerToken(path); err == nil {
		t.Error("a guessable token was accepted")
	}
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := adminapi.ServerToken(path); err == nil {
		t.Error("an empty token file was accepted")
	}
	if _, err := adminapi.ServerToken(""); err == nil {
		t.Error("no token and nowhere to keep one must be an error")
	}
}
