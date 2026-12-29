package exchange_test

import (
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/brian-schoonmaker/writ/internal/exchange"
	"github.com/brian-schoonmaker/writ/internal/identity"
	"github.com/brian-schoonmaker/writ/internal/k8sapi"
	"github.com/brian-schoonmaker/writ/internal/k8sauth"
)

const issuer = "https://kubernetes.default.svc.cluster.local"

// fakeCluster serves OIDC discovery and a JWKS like a Kubernetes API server,
// and signs ServiceAccount-shaped tokens.
type fakeCluster struct {
	key *rsa.PrivateKey
	kid string
	srv *httptest.Server
}

func newCluster(t *testing.T) *fakeCluster {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	c := &fakeCluster{key: key, kid: "k1"}
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"issuer": issuer, "jwks_uri": "https://10.0.0.1:6443/openid/v1/jwks"})
	})
	mux.HandleFunc("/openid/v1/jwks", func(w http.ResponseWriter, r *http.Request) {
		// Like the real API server: only application/jwk-set+json.
		if !strings.Contains(r.Header.Get("Accept"), "application/jwk-set+json") {
			http.Error(w, "406: Not Acceptable", http.StatusNotAcceptable)
			return
		}
		w.Header().Set("Content-Type", "application/jwk-set+json")
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]string{{
			"kty": "RSA", "alg": "RS256", "use": "sig", "kid": c.kid,
			"n": base64.RawURLEncoding.EncodeToString(key.N.Bytes()),
			"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.E)).Bytes()),
		}}})
	})
	c.srv = httptest.NewServer(mux)
	t.Cleanup(c.srv.Close)
	return c
}

type tokenOpts struct {
	aud, ns, sa, pod, iss string
	exp                   time.Duration
	key                   *rsa.PrivateKey
}

func (c *fakeCluster) token(t *testing.T, o tokenOpts) string {
	t.Helper()
	if o.iss == "" {
		o.iss = issuer
	}
	if o.exp == 0 {
		o.exp = time.Hour
	}
	if o.key == nil {
		o.key = c.key
	}
	k8s := map[string]any{"namespace": o.ns, "serviceaccount": map[string]string{"name": o.sa, "uid": "u1"}}
	if o.pod != "" {
		k8s["pod"] = map[string]string{"name": o.pod, "uid": "p1"}
	}
	tok := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.MapClaims{
		"iss": o.iss, "aud": []string{o.aud}, "sub": "system:serviceaccount:" + o.ns + ":" + o.sa,
		"iat": time.Now().Unix(), "nbf": time.Now().Unix(), "exp": time.Now().Add(o.exp).Unix(), "kubernetes.io": k8s,
	})
	tok.Header["kid"] = c.kid
	s, err := tok.SignedString(o.key)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func setup(t *testing.T, grants []exchange.Grant) (*fakeCluster, *httptest.Server, *identity.Issuer) {
	t.Helper()
	c := newCluster(t)
	dir := t.TempDir()
	iss, err := identity.Open(filepath.Join(dir, "signing.key"), filepath.Join(dir, "tokens.db"), "writ:render")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = iss.Close() })
	h := &exchange.Handler{
		Issuer:   iss,
		Verifier: &k8sauth.Verifier{API: &k8sapi.Client{Base: c.srv.URL}, Audience: "writ:render"},
		Grants:   grants,
		Log:      slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)
	return c, ts, iss
}

func post(t *testing.T, url string, form url.Values) (int, map[string]any) {
	t.Helper()
	resp, err := http.PostForm(url, form)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var body map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&body)
	return resp.StatusCode, body
}

func exchangeForm(subject string, extra ...string) url.Values {
	v := url.Values{"grant_type": {exchange.GrantType}, "subject_token": {subject}, "subject_token_type": {exchange.TokenTypeJWT}}
	for i := 0; i+1 < len(extra); i += 2 {
		v.Set(extra[i], extra[i+1])
	}
	return v
}

var grants = []exchange.Grant{{Namespace: "writ-demo", ServiceAccount: "deploy-agent", Scopes: []string{"render:read", "render:write"}}}

func TestExchangeIssuesScopedWritToken(t *testing.T) {
	c, ts, iss := setup(t, grants)
	sa := c.token(t, tokenOpts{aud: "writ:render", ns: "writ-demo", sa: "deploy-agent", pod: "agent-7f9c"})

	code, body := post(t, ts.URL, exchangeForm(sa))
	if code != 200 {
		t.Fatalf("status %d: %v", code, body)
	}
	if body["issued_token_type"] != exchange.TokenTypeJWT || body["token_type"] != "Bearer" || body["scope"] != "render:read render:write" {
		t.Errorf("response: %v", body)
	}
	if exp, _ := body["expires_in"].(float64); exp > 900 || exp < 800 {
		t.Errorf("expires_in %v, want ~900 (capped at 15m)", body["expires_in"])
	}
	id, _, err := iss.Verify(body["access_token"].(string))
	if err != nil || id.Agent != "deploy-agent@writ-demo" || id.Task != "pod writ-demo/agent-7f9c" {
		t.Fatalf("issued identity: %+v %v", id, err)
	}
}

// The grant says whom the workload's agent acts for; the workload can't.
func TestExchangeNamesThePersonInTheGrant(t *testing.T) {
	c, ts, iss := setup(t, []exchange.Grant{{Namespace: "writ-demo", ServiceAccount: "deploy-agent", OnBehalfOf: "alice@example.com", Scopes: []string{"render:read"}}})
	sa := c.token(t, tokenOpts{aud: "writ:render", ns: "writ-demo", sa: "deploy-agent"})
	code, body := post(t, ts.URL, exchangeForm(sa, "on_behalf_of", "bob@example.com"))
	if code != 200 {
		t.Fatalf("status %d: %v", code, body)
	}
	id, _, err := iss.Verify(body["access_token"].(string))
	if err != nil || id.Agent != "deploy-agent@writ-demo" || id.OnBehalfOf != "alice@example.com" {
		t.Fatalf("issued identity: %+v %v", id, err)
	}
}

func TestExchangeNarrowsScopes(t *testing.T) {
	c, ts, iss := setup(t, grants)
	sa := c.token(t, tokenOpts{aud: "writ:render", ns: "writ-demo", sa: "deploy-agent"})
	code, body := post(t, ts.URL, exchangeForm(sa, "scope", "render:read"))
	if code != 200 || body["scope"] != "render:read" {
		t.Fatalf("narrowed: %d %v", code, body)
	}
	id, _, _ := iss.Verify(body["access_token"].(string))
	if len(id.Scopes) != 1 || id.Task != "service account writ-demo/deploy-agent" {
		t.Errorf("identity %+v", id)
	}
	code, body = post(t, ts.URL, exchangeForm(sa, "scope", "render:destructive"))
	if code != 400 || body["error"] != "invalid_scope" {
		t.Errorf("widening: %d %v", code, body)
	}
}

func TestExchangeNeverOutlivesTheSubjectToken(t *testing.T) {
	c, ts, _ := setup(t, grants)
	sa := c.token(t, tokenOpts{aud: "writ:render", ns: "writ-demo", sa: "deploy-agent", exp: 5 * time.Minute})
	_, body := post(t, ts.URL, exchangeForm(sa))
	if exp, _ := body["expires_in"].(float64); exp > 300 || exp < 250 {
		t.Fatalf("expires_in %v, want ≤ the subject token's 5m", body["expires_in"])
	}
}

func TestExchangeRejects(t *testing.T) {
	c, ts, _ := setup(t, grants)
	other, _ := rsa.GenerateKey(rand.Reader, 2048)
	tests := []struct {
		name string
		form url.Values
		code int
		err  string
	}{
		{"wrong grant type", url.Values{"grant_type": {"password"}}, 400, "unsupported_grant_type"},
		{"missing subject", url.Values{"grant_type": {exchange.GrantType}}, 400, "invalid_request"},
		{"API server audience (a pod's default token)", exchangeForm(c.token(t, tokenOpts{aud: issuer, ns: "writ-demo", sa: "deploy-agent"})), 400, "invalid_grant"},
		{"another gateway's audience", exchangeForm(c.token(t, tokenOpts{aud: "writ:files", ns: "writ-demo", sa: "deploy-agent"})), 400, "invalid_grant"},
		{"wrong issuer", exchangeForm(c.token(t, tokenOpts{aud: "writ:render", ns: "writ-demo", sa: "deploy-agent", iss: "https://evil"})), 400, "invalid_grant"},
		{"signed by another key", exchangeForm(c.token(t, tokenOpts{aud: "writ:render", ns: "writ-demo", sa: "deploy-agent", key: other})), 400, "invalid_grant"},
		{"expired", exchangeForm(c.token(t, tokenOpts{aud: "writ:render", ns: "writ-demo", sa: "deploy-agent", exp: -time.Minute})), 400, "invalid_grant"},
		{"no grant for this service account", exchangeForm(c.token(t, tokenOpts{aud: "writ:render", ns: "writ-demo", sa: "default"})), 400, "unauthorized_client"},
		{"same name, other namespace", exchangeForm(c.token(t, tokenOpts{aud: "writ:render", ns: "other", sa: "deploy-agent"})), 400, "unauthorized_client"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			code, body := post(t, ts.URL, tc.form)
			if code != tc.code || body["error"] != tc.err {
				t.Errorf("got %d %v, want %d %s", code, body, tc.code, tc.err)
			}
		})
	}

	resp, _ := http.Get(ts.URL)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("GET: %d", resp.StatusCode)
	}
}

func TestCovers(t *testing.T) {
	tests := []struct {
		granted []string
		req     string
		want    bool
	}{
		{[]string{"render:destructive"}, "render:read", true},
		{[]string{"render:destructive"}, "render:write", true},
		{[]string{"render:write"}, "render:destructive", false},
		{[]string{"render:read"}, "render:read", true},
		{[]string{"render:*"}, "render:destructive", true},
		{[]string{"*"}, "files:write", true},
		{[]string{"render:destructive"}, "files:read", false},
		{[]string{"render:destructive"}, "*", false},
		{[]string{"render:destructive"}, "render:admin", false},
		{[]string{"*"}, "*", true},
	}
	for _, tc := range tests {
		if got := exchange.Covers(tc.granted, tc.req); got != tc.want {
			t.Errorf("Covers(%v, %q) = %v, want %v", tc.granted, tc.req, got, tc.want)
		}
	}
}
