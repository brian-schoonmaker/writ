package labapi

import (
	"context"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/brian-schoonmaker/writ/internal/lab"
	"github.com/brian-schoonmaker/writ/internal/oidc"
	"github.com/brian-schoonmaker/writ/internal/policy"
	"github.com/brian-schoonmaker/writ/policies"
)

// fakeLogin signs in whoever the test says, without an identity provider.
type fakeLogin struct{ email string }

func (f *fakeLogin) AuthCodeURL(_ context.Context, state, _, _ string) (string, error) {
	return "/auth/callback?code=c&state=" + url.QueryEscape(state), nil
}

func (f *fakeLogin) Exchange(context.Context, string, string, string) (oidc.Claims, error) {
	return oidc.Claims{Email: f.email, Name: "Test"}, nil
}

// repoOPA is embedded OPA on the repository's Rego and settings.
func repoOPA(t *testing.T) *policy.OPA {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	o, _, err := policy.NewOPAFromFS(ctx, policies.FS, "lab-test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { o.Close(context.Background()) })
	return o
}

func authServer(t *testing.T) (*httptest.Server, *fakeLogin) {
	t.Helper()
	dir := t.TempDir()
	if err := os.CopyFS(dir, os.DirFS("../../scenarios")); err != nil {
		t.Fatal(err)
	}
	login := &fakeLogin{}
	s := &Server{WS: &lab.Workspace{Dir: dir}, Spans: spans}
	ts := httptest.NewUnstartedServer(nil)
	base, _ := url.Parse("http://" + ts.Listener.Addr().String())
	s.Auth = &Auth{BaseURL: base, Login: login, Policy: repoOPA(t), Key: []byte("0123456789abcdef0123456789abcdef")}
	ts.Config.Handler = s.Handler()
	ts.Start()
	t.Cleanup(ts.Close)
	return ts, login
}

// signIn returns a client with a session for email.
func signIn(t *testing.T, ts *httptest.Server, login *fakeLogin, email string) *http.Client {
	t.Helper()
	jar, _ := cookiejar.New(nil)
	c := &http.Client{Jar: jar}
	login.email = email
	resp, err := c.Get(ts.URL + "/auth/login?next=/scenarios")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.Request.URL.Path != "/scenarios" { // followed the callback back to next
		t.Fatalf("sign-in ended at %s", resp.Request.URL)
	}
	return c
}

func call(t *testing.T, c *http.Client, method, url, body string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest(method, url, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func TestSignInRequired(t *testing.T) {
	ts, _ := authServer(t)
	anon := http.DefaultClient
	if code, body := call(t, anon, "GET", ts.URL+"/api/v1/scenarios", ""); code != http.StatusUnauthorized || !strings.Contains(body, "/auth/login") {
		t.Errorf("signed out: %d %s", code, body)
	}
	if code, _ := call(t, anon, "GET", ts.URL+"/api/v1/health", ""); code != http.StatusOK {
		t.Errorf("health is public: %d", code)
	}
	if _, body := call(t, anon, "GET", ts.URL+"/api/v1/me", ""); !strings.Contains(body, `"mode": "oidc"`) || strings.Contains(body, `"user"`) {
		t.Errorf("me, signed out: %s", body)
	}
}

func TestPolicyDecidesWhatEachPersonMayDo(t *testing.T) {
	ts, login := authServer(t)
	// data.json: viewers @example.com; operators alice and bob.
	carol := signIn(t, ts, login, "carol@example.com")
	if _, body := call(t, carol, "GET", ts.URL+"/api/v1/me", ""); !strings.Contains(body, `"view": true`) || !strings.Contains(body, `"run": false`) {
		t.Errorf("carol's permissions: %s", body)
	}
	if code, _ := call(t, carol, "GET", ts.URL+"/api/v1/scenarios", ""); code != http.StatusOK {
		t.Errorf("a viewer may view: %d", code)
	}
	if code, body := call(t, carol, "POST", ts.URL+"/api/v1/runs", `{"scenario":"scoped-tokens"}`); code != http.StatusForbidden || !strings.Contains(body, "operators only") {
		t.Errorf("a viewer may not run: %d %s", code, body)
	}

	// Connecting starts a real server, and a token is a credential.
	for _, tc := range []struct{ method, path, body string }{
		{"POST", "/upstreams/connect", `{"kind":"fake"}`},
		{"PUT", "/upstreams/token", `{"url":"http://localhost/mcp","token":"x"}`},
	} {
		if code, body := call(t, carol, tc.method, ts.URL+"/api/v1"+tc.path, tc.body); code != http.StatusForbidden || !strings.Contains(body, "operators only") {
			t.Errorf("a viewer may not %s %s: %d %s", tc.method, tc.path, code, body)
		}
	}

	mallory := signIn(t, ts, login, "mallory@example.net")
	if code, body := call(t, mallory, "GET", ts.URL+"/api/v1/scenarios", ""); code != http.StatusForbidden || !strings.Contains(body, "isn't a lab viewer or operator") {
		t.Errorf("an outsider: %d %s", code, body)
	}

	bob := signIn(t, ts, login, "bob@example.com")
	for path, method := range map[string]string{"/api/v1/file?path=x": "PUT", "/api/v1/setups/x/rename": "POST", "/api/v1/scenarios/x/rename": "POST"} {
		if code, _ := call(t, carol, method, ts.URL+path, "{}"); code != http.StatusForbidden {
			t.Errorf("a viewer may %s %s: %d", method, path, code)
		}
	}
	if code, _ := call(t, carol, "POST", ts.URL+"/api/v1/runs/run_x/cancel", "{}"); code != http.StatusForbidden {
		t.Errorf("a viewer cancels a run: %d", code)
	}
	if code, body := call(t, bob, "POST", ts.URL+"/api/v1/runs", `{"scenario":"scoped-tokens"}`); code != http.StatusAccepted {
		t.Errorf("an operator may run: %d %s", code, body)
	}
}

// Signed in, you decide as yourself.
func TestDecideAsYourself(t *testing.T) {
	ts, login := authServer(t)
	bob := signIn(t, ts, login, "bob@example.com")
	sc := `{"scenarioSpec":{"apiVersion":"writ.dev/v1alpha1","kind":"Scenario","name":"x","setup":"render-prod-approval",
	 "steps":[{"call":{"agent":"deploy-bot","tool":"trigger_deploy","args":{"serviceId":"srv-sim-prod-api"}},"expect":{"waits":true}},{"human":{}}]}}`
	_, body := call(t, bob, "POST", ts.URL+"/api/v1/runs", sc)
	id := decode[summary](t, body).ID
	for range 100 {
		if _, b := call(t, bob, "GET", ts.URL+"/api/v1/runs/"+id, ""); strings.Contains(b, `"prompt"`) || strings.Contains(b, `"call": "#0"`) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if code, body := call(t, bob, "POST", ts.URL+"/api/v1/runs/"+id+"/decisions", `{"approve":true,"by":"alice@example.com"}`); code != http.StatusForbidden || !strings.Contains(body, "only decide as yourself") {
		t.Errorf("deciding as someone else: %d %s", code, body)
	}
	code, body := call(t, bob, "POST", ts.URL+"/api/v1/runs/"+id+"/decisions", `{"approve":true}`)
	if code != http.StatusOK || !strings.Contains(body, `"accepted": true`) {
		t.Errorf("deciding as yourself: %d %s", code, body)
	}
}

func TestPublicHostAndSignInFlow(t *testing.T) {
	ts, login := authServer(t)
	// Another Host is refused even with sign-in on.
	req, _ := http.NewRequest("GET", ts.URL+"/api/v1/health", nil)
	req.Host = "evil.example"
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("foreign host: %d", resp.StatusCode)
	}
	// next can't send people elsewhere.
	c := signIn(t, ts, login, "bob@example.com")
	resp, err = c.Get(ts.URL + "/auth/login?next=//evil.example/x")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.Request.URL.Host != strings.TrimPrefix(ts.URL, "http://") || resp.Request.URL.Path != "/" {
		t.Errorf("open redirect: ended at %s", resp.Request.URL)
	}
	// Signing out ends the session.
	if code, _ := call(t, c, "POST", ts.URL+"/auth/logout", "{}"); code != http.StatusNoContent {
		t.Errorf("logout: %d", code)
	}
	if code, _ := call(t, c, "GET", ts.URL+"/api/v1/scenarios", ""); code != http.StatusUnauthorized {
		t.Errorf("after logout: %d", code)
	}
}
