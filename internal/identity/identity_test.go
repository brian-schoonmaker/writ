package identity_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/modelcontextprotocol/go-sdk/auth"

	"github.com/brian-schoonmaker/writ/internal/identity"
)

func open(t *testing.T, dir, aud string) *identity.Issuer {
	t.Helper()
	iss, err := identity.Open(filepath.Join(dir, "signing.key"), filepath.Join(dir, "tokens.db"), aud)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = iss.Close() })
	return iss
}

func issue(t *testing.T, iss *identity.Issuer, g identity.Grant) (string, identity.Record) {
	t.Helper()
	tok, rec, err := iss.Issue(context.Background(), g)
	if err != nil {
		t.Fatal(err)
	}
	return tok, rec
}

func TestIssueAndVerifyDelegation(t *testing.T) {
	iss := open(t, t.TempDir(), "writ:render")
	tok, rec := issue(t, iss, identity.Grant{Agent: "deploy-bot", OnBehalfOf: "alice", Task: "ship v2", Scopes: []string{"render:write"}})

	id, exp, err := iss.Verify(tok)
	if err != nil {
		t.Fatal(err)
	}
	if id.Agent != "deploy-bot" || id.OnBehalfOf != "alice" || id.Task != "ship v2" || id.TokenID != rec.ID || len(id.Scopes) != 1 || id.Scopes[0] != "render:write" {
		t.Errorf("identity %+v", id)
	}
	if left := time.Until(exp); left > identity.DefaultTTL || left < identity.DefaultTTL-time.Minute {
		t.Errorf("expiry %s not ~15m away", exp)
	}

	// RFC 8693 shape: sub is the principal, act.sub the agent.
	var c struct {
		Sub string `json:"sub"`
		Act struct {
			Sub string `json:"sub"`
		} `json:"act"`
	}
	payload, _ := base64.RawURLEncoding.DecodeString(strings.Split(tok, ".")[1])
	if err := json.Unmarshal(payload, &c); err != nil || c.Sub != "alice" || c.Act.Sub != "deploy-bot" {
		t.Errorf("claims %s", payload)
	}
}

func TestAgentWithoutPrincipal(t *testing.T) {
	iss := open(t, t.TempDir(), "writ:render")
	tok, _ := issue(t, iss, identity.Grant{Agent: "ci", Scopes: []string{"render:read"}})
	id, _, err := iss.Verify(tok)
	if err != nil || id.Agent != "ci" || id.OnBehalfOf != "" {
		t.Fatalf("got %+v, %v", id, err)
	}
}

func TestVerifyRejects(t *testing.T) {
	iss := open(t, t.TempDir(), "writ:render")
	good, _ := issue(t, iss, identity.Grant{Agent: "a", Scopes: []string{"render:read"}})

	other := open(t, t.TempDir(), "writ:render") // different key, same audience
	foreign, _ := issue(t, other, identity.Grant{Agent: "a", Scopes: []string{"render:read"}})

	parts := strings.Split(good, ".")
	tampered := parts[0] + "." + base64.RawURLEncoding.EncodeToString([]byte(
		`{"sub":"admin","aud":["writ:render"],"iss":"writ:render","exp":9999999999,"jti":"x","scope":"*"}`)) + "." + parts[2]
	none, _ := jwt.NewWithClaims(jwt.SigningMethodNone, jwt.MapClaims{
		"sub": "admin", "aud": "writ:render", "iss": "writ:render", "exp": time.Now().Add(time.Hour).Unix(), "jti": "x", "scope": "*",
	}).SignedString(jwt.UnsafeAllowNoneSignatureType)

	for name, tok := range map[string]string{
		"tampered payload":    tampered,
		"signed by other key": foreign,
		"alg none":            none,
		"garbage":             "not.a.token",
		"empty":               "",
	} {
		if _, _, err := iss.Verify(tok); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestWrongAudienceRejected(t *testing.T) {
	fakeGW := open(t, t.TempDir(), "writ:fake")
	tok, _ := issue(t, fakeGW, identity.Grant{Agent: "a", Scopes: []string{"*"}})
	renderGW := open(t, t.TempDir(), "writ:render")
	if _, _, err := renderGW.Verify(tok); err == nil {
		t.Fatal("a token for writ:fake must not work on writ:render")
	}
}

func TestExpiredRejected(t *testing.T) {
	iss := open(t, t.TempDir(), "writ:render")
	tok, _ := issue(t, iss, identity.Grant{Agent: "a", Scopes: []string{"render:read"}, TTL: time.Second})
	time.Sleep(7 * time.Second) // TTL plus the 5s clock-skew leeway
	if _, _, err := iss.Verify(tok); !errors.Is(err, jwt.ErrTokenExpired) {
		t.Fatalf("want expired, got %v", err)
	}
}

func TestRevocationPersists(t *testing.T) {
	dir := t.TempDir()
	iss := open(t, dir, "writ:render")
	tok, rec := issue(t, iss, identity.Grant{Agent: "a", Scopes: []string{"render:read"}})
	if _, err := iss.Revoke(context.Background(), rec.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := iss.Verify(tok); !errors.Is(err, identity.ErrRevoked) {
		t.Fatalf("want ErrRevoked, got %v", err)
	}
	_ = iss.Close()

	// After a restart: same key (the old token still parses) and still revoked.
	again := open(t, dir, "writ:render")
	if _, _, err := again.Verify(tok); !errors.Is(err, identity.ErrRevoked) {
		t.Fatalf("after reopen: want ErrRevoked, got %v", err)
	}
	if _, err := again.Revoke(context.Background(), "tok_nope"); !errors.Is(err, identity.ErrNotFound) {
		t.Errorf("unknown id: %v", err)
	}
	active, _ := again.List(context.Background(), false)
	all, _ := again.List(context.Background(), true)
	if len(active) != 0 || len(all) != 1 || all[0].Revoked == nil {
		t.Errorf("active=%d all=%+v", len(active), all)
	}
}

func TestIssueValidates(t *testing.T) {
	iss := open(t, t.TempDir(), "writ:render")
	for _, g := range []identity.Grant{
		{Agent: "", Scopes: []string{"render:read"}},
		{Agent: "has space", Scopes: []string{"render:read"}},
		{Agent: "a", Scopes: nil},
		{Agent: "a", Scopes: []string{"render:admin"}},
		{Agent: "a", Scopes: []string{"render:read"}, TTL: 48 * time.Hour},
		{Agent: "a", OnBehalfOf: "bad/name", Scopes: []string{"render:read"}},
	} {
		if _, _, err := iss.Issue(context.Background(), g); err == nil {
			t.Errorf("accepted %+v", g)
		}
	}
}

func TestMiddleware(t *testing.T) {
	iss := open(t, t.TempDir(), "writ:render")
	tok, _ := issue(t, iss, identity.Grant{Agent: "bot", OnBehalfOf: "alice", Scopes: []string{"render:read"}})

	var seen *auth.TokenInfo
	h := iss.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = auth.TokenInfoFromContext(r.Context())
		w.WriteHeader(http.StatusNoContent)
	}))
	do := func(authz string) int {
		seen = nil
		req := httptest.NewRequest(http.MethodPost, "/mcp", nil)
		if authz != "" {
			req.Header.Set("Authorization", authz)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}

	if c := do(""); c != http.StatusNoContent || seen != nil {
		t.Errorf("anonymous: %d %+v", c, seen)
	}
	if c := do("Bearer " + tok); c != http.StatusNoContent {
		t.Errorf("valid token: %d", c)
	}
	id, ok := identity.FromTokenInfo(seen)
	if !ok || id.Agent != "bot" || id.OnBehalfOf != "alice" || seen.UserID != "alice/bot" {
		t.Errorf("identity: %+v ok=%v userID=%q", id, ok, seen.UserID)
	}
	req := httptest.NewRequest(http.MethodPost, "/mcp", nil)
	req.Header.Set("Authorization", "Bearer nope")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized || !strings.HasPrefix(rec.Header().Get("WWW-Authenticate"), `Bearer realm="writ:render"`) {
		t.Errorf("bad token: %d %q, want 401 with a Bearer challenge", rec.Code, rec.Header().Get("WWW-Authenticate"))
	}
}

func TestAdminRequiresCSRFHeader(t *testing.T) {
	iss := open(t, t.TempDir(), "writ:render")
	mux := http.NewServeMux()
	iss.Register(mux)
	ts := httptest.NewServer(mux)
	defer ts.Close()

	body := `{"agent":"a","scopes":["render:read"]}`
	resp, err := http.Post(ts.URL+"/tokens", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("no CSRF header: %d, want 403", resp.StatusCode)
	}
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/tokens", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(identity.CSRFHeader, "1")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("with header: %d, want 200", resp.StatusCode)
	}
}
