package approvalweb_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/brian-schoonmaker/writ/internal/approval"
	"github.com/brian-schoonmaker/writ/internal/approvalweb"
	"github.com/brian-schoonmaker/writ/internal/audit"
	"github.com/brian-schoonmaker/writ/internal/devidp"
	"github.com/brian-schoonmaker/writ/internal/e2e"
	"github.com/brian-schoonmaker/writ/internal/gateway"
	"github.com/brian-schoonmaker/writ/internal/oidc"
	"github.com/brian-schoonmaker/writ/internal/policy"
	"github.com/brian-schoonmaker/writ/internal/privilege"
	"github.com/brian-schoonmaker/writ/internal/upstream"
)

// policyFunc stands in for OPA: bob approves; alice is the requester.
type policyFunc func(policy.ApproverInput) policy.Decision

func (f policyFunc) DecideApprover(_ context.Context, in policy.ApproverInput) (policy.Decision, error) {
	return f(in), nil
}

var onlyBob = policyFunc(func(in policy.ApproverInput) policy.Decision {
	if in.Approver.Email == "bob@example.com" && in.Request.OnBehalfOf != "bob" {
		return policy.Decision{Allow: true}
	}
	return policy.Decision{Reasons: []string{in.Approver.Email + " is not an approver"}}
})

type env struct {
	site  *httptest.Server
	idp   *httptest.Server
	store *approval.Store
	srv   *approvalweb.Server
}

// rebuild swaps the site's policy and dashboard.
func (e *env) rebuild(t *testing.T, pol approval.ApproverPolicy, d *approvalweb.Dashboard) {
	t.Helper()
	e.srv.Policy, e.srv.Dashboard = pol, d
	e.site.Config.Handler = e.srv.Handler()
}

func setup(t *testing.T) *env {
	t.Helper()
	e := &env{store: approval.NewStore()}
	idp := &devidp.Provider{ClientID: "writ", ClientSecret: "s3cret", Users: []string{"alice@example.com", "bob@example.com", "mallory@example.net"}}
	e.idp = httptest.NewServer(idp)
	t.Cleanup(e.idp.Close)
	idp.Issuer = e.idp.URL

	srv := &approvalweb.Server{Store: approvalweb.Memory{S: e.store}, Policy: viewerPolicy{onlyBob}, Key: []byte("0123456789abcdef0123456789abcdef"), Log: slog.New(slog.DiscardHandler)}
	e.site = httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(e.site.Close)
	base, _ := url.Parse(e.site.URL)
	srv.BaseURL = base
	idp.RedirectURIs = []string{e.site.URL + "/callback"}
	srv.Login = &oidc.Provider{Issuer: e.idp.URL, ClientID: "writ", ClientSecret: "s3cret", RedirectURL: e.site.URL + "/callback"}
	srv.Issuer = e.idp.URL
	e.site.Config.Handler = srv.Handler()
	e.srv = srv
	return e
}

func (e *env) pending(t *testing.T) approval.Request {
	t.Helper()
	r, err := e.store.Submit(context.Background(), approval.Request{
		Upstream: "render", Tool: "trigger_deploy", Class: "destructive", Agent: "deploy-bot", OnBehalfOf: "alice",
		Reasons: []string{`service srv-1 (api) is in protected environment "production"`},
	}, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// signIn opens path, gets bounced to the IdP, and picks user.
func (e *env) signIn(t *testing.T, c *http.Client, path, user string) (int, string) {
	t.Helper()
	code, html, _ := e2e.SignIn(t, c, e.site.URL+path, user)
	return code, html
}

func post(t *testing.T, c *http.Client, u string, form url.Values, origin string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, u, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func TestSharedLinkSignInAndApprove(t *testing.T) {
	e := setup(t)
	r := e.pending(t)
	c := e2e.NewClient()

	// The shared link sends a signed-out approver through SSO and back.
	code, html := e.signIn(t, c, "/r/"+r.ID, "bob@example.com")
	if code != 200 || !strings.Contains(html, "trigger_deploy on render") || !strings.Contains(html, `value="approve"`) {
		t.Fatalf("after sign-in: %d\n%s", code, html)
	}
	// The cluster's site has no dashboard, so it doesn't link to one.
	if strings.Contains(html, "/dashboard") {
		t.Error("a link to a dashboard that isn't there")
	}
	code, html = post(t, c, e.site.URL+"/r/"+r.ID, url.Values{"csrf": {e2e.CSRF(t, html)}, "action": {"approve"}, "comment": {"looks good"}}, e.site.URL)
	if code != 200 || !strings.Contains(html, "approved") {
		t.Fatalf("approve: %d\n%s", code, html)
	}
	got, _ := e.store.Get(r.ID)
	if got.Status != approval.Approved || got.Approver != "bob@example.com" || got.Via != approval.ViaSSO || got.Comment != "looks good" {
		t.Fatalf("stored: %+v", got)
	}
}

func TestPolicyRefusesNonApprover(t *testing.T) {
	e := setup(t)
	r := e.pending(t)
	c := e2e.NewClient()
	_, html := e.signIn(t, c, "/", "mallory@example.net")
	// Forging the form anyway (with mallory's own valid CSRF token).
	for _, action := range []string{"approve", "deny"} {
		code, _ := post(t, c, e.site.URL+"/r/"+r.ID, url.Values{"csrf": {e2e.CSRF(t, html)}, "action": {action}}, "")
		if code != http.StatusForbidden {
			t.Errorf("%s by non-approver: %d", action, code)
		}
	}
	if got, _ := e.store.Get(r.ID); got.Status != approval.Pending {
		t.Fatalf("request changed: %+v", got)
	}
}

// Being able to sign in isn't enough to read what agents are doing.
func TestOnlyApproversSeeRequests(t *testing.T) {
	e := setup(t)
	waiting, done := e.pending(t), e.pending(t)
	if _, err := e.store.ResolveVia(done.ID, true, "bob@example.com", "", approval.ViaSSO); err != nil {
		t.Fatal(err)
	}
	other, err := e.store.Submit(context.Background(), approval.Request{Upstream: "billing", Tool: "refund"}, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	for user, sees := range map[string]bool{
		"bob@example.com":     true,
		"alice@example.com":   true, // an approver, though not of her own requests
		"mallory@example.net": false,
	} {
		c := e2e.NewClient()
		_, list := e.signIn(t, c, "/", user)
		for _, r := range []approval.Request{waiting, done} {
			if strings.Contains(list, r.ID) != sees {
				t.Errorf("%s: %s listed = %v, want %v", user, r.ID, !sees, sees)
			}
			code, page := e2e.Get(t, c, e.site.URL+"/r/"+r.ID)
			if (code == http.StatusOK) != sees || strings.Contains(page, "trigger_deploy") != sees {
				t.Errorf("%s opens %s: %d\n%s", user, r.ID, code, page)
			}
		}
		// Nobody here approves for the other upstream.
		if code, page := e2e.Get(t, c, e.site.URL+"/r/"+other.ID); code != http.StatusForbidden || strings.Contains(page, "refund") || strings.Contains(list, other.ID) {
			t.Errorf("%s sees another upstream's request: %d", user, code)
		}
	}

	// A policy that doesn't say who may view, or can't be evaluated.
	for name, pol := range map[string]approval.ApproverPolicy{"no rule": onlyBob, "broken": brokenViewer{onlyBob}} {
		e.rebuild(t, pol, nil)
		c := e2e.NewClient()
		_, list := e.signIn(t, c, "/", "bob@example.com")
		if code, _ := e2e.Get(t, c, e.site.URL+"/r/"+waiting.ID); code != http.StatusForbidden || strings.Contains(list, waiting.ID) {
			t.Errorf("%s: bob sees the request: %d", name, code)
		}
	}
}

// brokenViewer fails, and says yes while at it.
type brokenViewer struct{ policyFunc }

func (brokenViewer) DecideViewer(context.Context, policy.ApproverInput) (policy.Decision, error) {
	return policy.Decision{Allow: true}, errors.New("boom")
}

func TestCSRFAndOrigin(t *testing.T) {
	e := setup(t)
	r := e.pending(t)
	c := e2e.NewClient()
	_, html := e.signIn(t, c, "/r/"+r.ID, "bob@example.com")
	token := e2e.CSRF(t, html)
	for name, tc := range map[string]struct {
		form   url.Values
		origin string
	}{
		"no token":      {url.Values{"action": {"approve"}}, ""},
		"wrong token":   {url.Values{"action": {"approve"}, "csrf": {"x" + token}}, ""},
		"other origin":  {url.Values{"action": {"approve"}, "csrf": {token}}, "https://evil.example"},
		"opaque origin": {url.Values{"action": {"approve"}, "csrf": {token}}, "null"},
	} {
		if code, _ := post(t, c, e.site.URL+"/r/"+r.ID, tc.form, tc.origin); code != http.StatusForbidden {
			t.Errorf("%s: %d, want 403", name, code)
		}
	}
	if got, _ := e.store.Get(r.ID); got.Status != approval.Pending {
		t.Fatalf("request changed: %+v", got)
	}
}

func TestSignedOutCantSeeOrResolve(t *testing.T) {
	e := setup(t)
	r := e.pending(t)
	noRedirect := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	for _, path := range []string{"/", "/r/" + r.ID} {
		resp, err := noRedirect.Get(e.site.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusFound || !strings.HasPrefix(resp.Header.Get("Location"), "/login?next=") {
			t.Errorf("%s: %d %s", path, resp.StatusCode, resp.Header.Get("Location"))
		}
	}
	resp, err := noRedirect.PostForm(e.site.URL+"/r/"+r.ID, url.Values{"action": {"approve"}})
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if got, _ := e.store.Get(r.ID); got.Status != approval.Pending {
		t.Fatalf("signed-out POST changed the request: %+v", got)
	}
}

func TestForgedSessionCookieRejected(t *testing.T) {
	e := setup(t)
	c := e2e.NewClient()
	u, _ := url.Parse(e.site.URL)
	// A well-formed cookie claiming to be bob, with a made-up signature.
	payload := base64.RawURLEncoding.EncodeToString([]byte(`{"email":"bob@example.com","csrf":"x","exp":9999999999}`))
	c.Jar.SetCookies(u, []*http.Cookie{{Name: "writ_session", Value: payload + "." + base64.RawURLEncoding.EncodeToString(make([]byte, 32))}})
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := c.Get(e.site.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("forged cookie accepted: %d", resp.StatusCode)
	}
}

func TestOpenRedirectBlocked(t *testing.T) {
	e := setup(t)
	_, _, landed := e2e.SignIn(t, e2e.NewClient(), e.site.URL+"/login?next="+url.QueryEscape("//evil.example/phish"), "bob@example.com")
	if !strings.HasPrefix(landed, e.site.URL+"/") || strings.Contains(landed, "evil") {
		t.Fatalf("landed on %s", landed)
	}
}

func TestReplayedCallbackRejected(t *testing.T) {
	e := setup(t)
	c := e2e.NewClient()
	var callback string
	c.CheckRedirect = func(req *http.Request, _ []*http.Request) error {
		if req.URL.Path == "/callback" {
			callback = req.URL.String()
		}
		return nil
	}
	e.signIn(t, c, "/", "bob@example.com")
	// Another browser (no login cookie) tries the same callback URL.
	code, _ := e2e.Get(t, e2e.NewClient(), callback)
	if code != http.StatusUnauthorized {
		t.Fatalf("replayed callback: %d", code)
	}
}

func TestSecurityHeaders(t *testing.T) {
	e := setup(t)
	resp, err := http.Get(e.site.URL + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	for h, want := range map[string]string{"X-Frame-Options": "DENY", "Referrer-Policy": "same-origin", "Cache-Control": "no-store"} {
		if got := resp.Header.Get(h); got != want {
			t.Errorf("%s = %q", h, got)
		}
	}
	if csp := resp.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "frame-ancestors 'none'") || !strings.Contains(csp, "form-action 'self'") {
		t.Errorf("CSP %q", csp)
	}
}

// viewerPolicy adds the viewer rule to onlyBob: render's approvers may view.
type viewerPolicy struct{ policyFunc }

func (viewerPolicy) DecideViewer(_ context.Context, in policy.ApproverInput) (policy.Decision, error) {
	if strings.HasSuffix(in.Approver.Email, "@example.com") && in.Request.Upstream == "render" {
		return policy.Decision{Allow: true}, nil
	}
	return policy.Decision{Reasons: []string{in.Approver.Email + " can't view its dashboard"}}, nil
}

func withDashboard(t *testing.T, e *env, pol approval.ApproverPolicy) {
	t.Helper()
	now := time.Now()
	events := []audit.Event{
		{Time: now.Add(-48 * time.Hour), Agent: "old-bot", Tool: "list_services", Outcome: audit.OK},
		{Time: now.Add(-time.Hour), Agent: "deploy-bot", OnBehalfOf: "alice", Tool: "trigger_deploy", Class: "destructive", Outcome: audit.OK, Approver: "bob@example.com"},
		{Time: now.Add(-time.Minute), Agent: "ro-bot", Tool: "trigger_deploy", Class: "destructive", Outcome: audit.Denied, Error: "render is <read-only>"},
	}
	dash := &approvalweb.Dashboard{
		Upstream: "render",
		Events:   func(context.Context, int) ([]audit.Event, error) { return events, nil },
		Counts: func(ctx context.Context, since time.Time) (approvalweb.Counts, error) {
			return approvalweb.CountEvents(ctx, listed(events), since)
		},
		Report: func(context.Context) (privilege.Report, error) {
			return privilege.Report{Upstream: "render", Agents: []privilege.Agent{{Agent: "greedy-bot", Granted: "destructive", Used: "read", Verdict: "over-privileged",
				Suggestion: []privilege.Suggestion{{Summary: "Narrow it to render:read.", Command: "writ token issue -agent greedy-bot -scope render:read"}}}}}, nil
		},
		Tools: func() []gateway.ToolInfo {
			return []gateway.ToolInfo{
				{Name: "calm_tool", Status: gateway.ToolAccepted, Class: policy.Read},
				{Name: "sly_tool", Status: gateway.ToolChanged, Class: policy.Read, AcceptedClass: policy.Destructive},
			}
		},
		Credential: func() *upstream.CredentialStatus {
			return &upstream.CredentialStatus{Source: "oauth http://sts/oauth/token", Fingerprint: "abc123def456", Refreshes: 3}
		},
	}
	e.rebuild(t, pol, dash)
}

func TestDashboard(t *testing.T) {
	e := setup(t)
	withDashboard(t, e, viewerPolicy{onlyBob})
	e.pending(t)
	c := e2e.NewClient()
	code, html := e.signIn(t, c, "/dashboard", "bob@example.com")
	if code != 200 {
		t.Fatalf("bob: %d\n%s", code, html)
	}
	for _, want := range []string{
		`<a href="/dashboard" class="active" aria-current="page">Dashboard</a>`,
		`Calls, last 24h</div><div class="figure">2</div>`,    // the 48h-old call doesn't count
		`Denied, last 24h</div><div class="figure">1</div>`,   //
		`Approved by a human, 24h</div><div class="figure">1`, //
		`Waiting for approval</div><div class="figure">1</div>`,
		"greedy-bot", "over-privileged", "writ token issue -agent greedy-bot -scope render:read",
		"sly_tool", "was destructive, now read", "writ tools accept",
		"abc123def456", "deploy-bot for alice", "bob@example.com",
		`<td class="why">render is &lt;read-only&gt;</td>`, // why it was denied
	} {
		if !strings.Contains(html, want) {
			t.Errorf("dashboard missing %q", want)
		}
	}
	if strings.Contains(html, "calm_tool") {
		t.Error("the dashboard lists a tool that needs no review")
	}
	if strings.Contains(html, "rnd_") {
		t.Error("the dashboard must never show a credential")
	}
	// Newest call first.
	if strings.Index(html, "ro-bot") > strings.Index(html, "deploy-bot for alice") {
		t.Error("recent calls should be newest first")
	}

	m := e2e.NewClient()
	if code, html := e.signIn(t, m, "/dashboard", "mallory@example.net"); code != http.StatusForbidden || !strings.Contains(html, "can&#39;t view its dashboard") {
		t.Fatalf("mallory: %d\n%s", code, html)
	}
}

func TestDashboardFailsClosed(t *testing.T) {
	e := setup(t)
	withDashboard(t, e, onlyBob) // a policy with no dashboard rule
	c := e2e.NewClient()
	if code, _ := e.signIn(t, c, "/dashboard", "bob@example.com"); code != http.StatusForbidden {
		t.Fatalf("no viewer rule should mean no access: %d", code)
	}
	e2 := setup(t) // no dashboard configured
	if code, _ := e2.signIn(t, e2e.NewClient(), "/dashboard", "bob@example.com"); code != http.StatusNotFound {
		t.Fatalf("no dashboard: %d", code)
	}
}

// Browsers send "Origin: null" on form posts when the page's referrer
// policy is "no-referrer", which made every real approval fail the origin
// check. The site must use a policy that keeps the real Origin, and a post
// carrying it (as a browser sends) must work.
func TestBrowserFormPostWithOrigin(t *testing.T) {
	e := setup(t)
	r := e.pending(t)
	c := e2e.NewClient()
	_, html := e.signIn(t, c, "/r/"+r.ID, "bob@example.com")
	resp, err := c.Get(e.site.URL + "/r/" + r.ID)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if p := resp.Header.Get("Referrer-Policy"); p == "no-referrer" || p == "" {
		t.Fatalf("Referrer-Policy %q makes browsers send Origin: null on form posts", p)
	}
	form := url.Values{"action": {"approve"}, "csrf": {e2e.CSRF(t, html)}}
	if code, body := post(t, c, e.site.URL+"/r/"+r.ID, form, e.site.URL); code != http.StatusOK {
		t.Fatalf("browser-style approve: %d %s", code, body)
	}
	if got, _ := e.store.Get(r.ID); got.Status != approval.Approved {
		t.Fatalf("not approved: %+v", got)
	}
}

// The approver sees what they approve: no invisible or reordered text, and a
// note about every value left out.
func TestRequestPageHidesNothingSilently(t *testing.T) {
	e := setup(t)
	r, err := e.store.Submit(context.Background(), approval.Request{
		Upstream: "render", Tool: "trigger_deploy\u202e", Reasons: []string{"production\u3164"},
		Args:   json.RawMessage("{\"serviceId\":\"srv-\u202egnigats\",\"envVars\":[{\"value\":\"[REDACTED]\"}]}"),
		Hidden: []string{"envVars[0].value", "a\u200b.token"},
	}, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	_, html := e.signIn(t, e2e.NewClient(), "/r/"+r.ID, "bob@example.com")
	for _, want := range []string{`srv-\u202egnigats`, "Not shown", "<code>envVars[0].value</code>", `<code>a\u200b.token</code>`, `trigger_deploy\u202e on`, `production\u3164`} {
		if !strings.Contains(html, want) {
			t.Errorf("page doesn't contain %q:\n%s", want, html)
		}
	}
}

// listed is an audit log with these events and no more.
type listed []audit.Event

func (l listed) List(context.Context, audit.Query) ([]audit.Event, error) { return l, nil }
