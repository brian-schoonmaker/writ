package upstream_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/brian-schoonmaker/writ/internal/rendersim"
	"github.com/brian-schoonmaker/writ/internal/upstream"
)

// clock is a settable time source shared by the STS and the client.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) Add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

func newSTS(t *testing.T, ttl time.Duration) (*rendersim.STS, *httptest.Server, *clock) {
	t.Helper()
	clk := &clock{t: time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)}
	sts := &rendersim.STS{ClientID: "writ-gateway", ClientSecret: "s3cret", TTL: ttl, Now: clk.Now}
	ts := httptest.NewServer(sts)
	t.Cleanup(ts.Close)
	return sts, ts, clk
}

func TestOAuthTokenCachesAndRefreshes(t *testing.T) {
	_, ts, clk := newSTS(t, 30*time.Second)
	o := &upstream.OAuthToken{TokenURL: ts.URL + "/oauth/token", ClientID: "writ-gateway", ClientSecret: "s3cret", Now: clk.Now}
	ctx := context.Background()
	a, err := o.Token(ctx)
	if err != nil || !strings.HasPrefix(a, "rnd_sts_") {
		t.Fatalf("first token: %q %v", a, err)
	}
	clk.Add(15 * time.Second) // before 2/3 of the lifetime: cached
	if b, _ := o.Token(ctx); b != a {
		t.Fatal("token should be cached")
	}
	clk.Add(6 * time.Second) // past 2/3 (20s): refreshed early, before it expires
	b, _ := o.Token(ctx)
	if b == a {
		t.Fatal("token should have been refreshed")
	}
	st := o.Status()
	if st.Refreshes != 2 || st.Fingerprint != upstream.Fingerprint(b) || !st.Expires.Equal(clk.Now().Add(30*time.Second)) || strings.Contains(st.Fingerprint, b) {
		t.Fatalf("status: %+v", st)
	}
}

func TestOAuthTokenKeepsValidTokenWhenEndpointFails(t *testing.T) {
	_, ts, clk := newSTS(t, 30*time.Second)
	o := &upstream.OAuthToken{TokenURL: ts.URL + "/oauth/token", ClientID: "writ-gateway", ClientSecret: "s3cret", Now: clk.Now}
	a, _ := o.Token(context.Background())
	ts.Close() // the token endpoint goes away
	clk.Add(25 * time.Second)
	if b, err := o.Token(context.Background()); err != nil || b != a {
		t.Fatalf("should keep the still-valid token: %q %v", b, err)
	}
	clk.Add(10 * time.Second) // now expired
	if _, err := o.Token(context.Background()); err == nil {
		t.Fatal("an expired token must not be used")
	}
}

func TestOAuthTokenRejectsBadClientAndNonExpiringTokens(t *testing.T) {
	_, ts, _ := newSTS(t, 30*time.Second)
	o := &upstream.OAuthToken{TokenURL: ts.URL + "/oauth/token", ClientID: "writ-gateway", ClientSecret: "wrong"}
	if _, err := o.Token(context.Background()); err == nil || !strings.Contains(err.Error(), "invalid_client") {
		t.Fatalf("bad secret: %v", err)
	}
	forever := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"access_token":"k","token_type":"Bearer"}`)
	}))
	defer forever.Close()
	o = &upstream.OAuthToken{TokenURL: forever.URL, ClientID: "a", ClientSecret: "b"}
	if _, err := o.Token(context.Background()); err == nil || !strings.Contains(err.Error(), "only uses expiring credentials") {
		t.Fatalf("non-expiring token: %v", err)
	}
}

func TestFileTokenFollowsTheFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "token")
	_ = os.WriteFile(path, []byte("key-1\n"), 0o600)
	f := &upstream.FileToken{Path: path}
	if tok, _ := f.Token(context.Background()); tok != "key-1" {
		t.Fatalf("got %q", tok)
	}
	// Rotation by replacing the file (as kubelet does with Secret volumes).
	tmp := path + ".new"
	_ = os.WriteFile(tmp, []byte("key-2-longer"), 0o600)
	_ = os.Rename(tmp, path)
	if tok, _ := f.Token(context.Background()); tok != "key-2-longer" {
		t.Fatalf("after rotation: %q", tok)
	}
	if f.Status().Refreshes != 2 {
		t.Fatalf("status: %+v", f.Status())
	}
	_ = os.WriteFile(path, []byte("  "), 0o600)
	if _, err := f.Token(context.Background()); err == nil {
		t.Fatal("an empty file must be an error")
	}
}

// upstreamRequiring accepts requests whose bearer token valid() approves.
func upstreamRequiring(valid func(string) bool, hits *atomic.Int32) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		body, _ := io.ReadAll(r.Body)
		tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !valid(tok) {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = w.Write(body) // echo, to prove the retried body was intact
	}))
}

// When the upstream rejects a credential that was revoked early, the
// gateway drops it, gets a new one, and retries once: the caller never sees
// the rotation.
func TestRevokedCredentialIsReplacedTransparently(t *testing.T) {
	sts, ts, _ := newSTS(t, time.Hour)
	var hits atomic.Int32
	up := upstreamRequiring(sts.Valid, &hits)
	defer up.Close()
	o := &upstream.OAuthToken{TokenURL: ts.URL + "/oauth/token", ClientID: "writ-gateway", ClientSecret: "s3cret"}
	c := upstream.HTTPClientFor(o)

	post := func() (int, string) {
		resp, err := c.Post(up.URL, "application/json", strings.NewReader(`{"ping":1}`))
		if err != nil {
			return 0, err.Error()
		}
		defer func() { _ = resp.Body.Close() }()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	if code, body := post(); code != 200 || body != `{"ping":1}` {
		t.Fatalf("first call: %d %s", code, body)
	}
	before := o.Status().Fingerprint
	// Incident response: revoke every key.
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/oauth/revoke", nil)
	req.SetBasicAuth("writ-gateway", "s3cret")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("revoke: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("revoke: %s", resp.Status)
	}
	hits.Store(0)
	if code, body := post(); code != 200 || body != `{"ping":1}` {
		t.Fatalf("after revocation: %d %s", code, body)
	}
	if hits.Load() != 2 || o.Status().Fingerprint == before {
		t.Fatalf("want one rejected attempt and one retry with a new key; hits=%d", hits.Load())
	}
}

// A credential that is simply wrong (no fresh one to try) still surfaces as
// ErrUnauthorized after a single attempt.
func TestUnfixableRejectionIsReported(t *testing.T) {
	var hits atomic.Int32
	up := upstreamRequiring(func(string) bool { return false }, &hits)
	defer up.Close()
	path := filepath.Join(t.TempDir(), "token")
	_ = os.WriteFile(path, []byte("wrong"), 0o600)
	resp, err := upstream.HTTPClientFor(&upstream.FileToken{Path: path}).Post(up.URL, "application/json", strings.NewReader(`{}`))
	if err == nil {
		_ = resp.Body.Close()
	}
	if err == nil || !strings.Contains(err.Error(), "rejected the gateway's credentials") || hits.Load() != 1 {
		t.Fatalf("err=%v hits=%d (same token after re-read: no retry)", err, hits.Load())
	}
}
