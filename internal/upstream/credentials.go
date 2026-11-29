package upstream

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
)

// Refresher is a CredentialSource that can drop a credential the upstream
// rejected, so the next Token call fetches or re-reads a fresh one. The
// gateway then retries the request once.
type Refresher interface {
	Invalidate(rejected string)
}

// CredentialStatus describes the current credential without revealing it.
type CredentialStatus struct {
	Source string `json:"source"`
	// Fingerprint is the first 12 hex digits of the credential's SHA-256,
	// for matching it in logs without exposing it.
	Fingerprint string    `json:"fingerprint,omitempty"`
	Expires     time.Time `json:"expires,omitzero"`
	Refreshes   int       `json:"refreshes"`
	LastRefresh time.Time `json:"lastRefresh,omitzero"`
	LastError   string    `json:"lastError,omitempty"`
}

// Describer reports a source's status (admin API /credentials).
type Describer interface {
	Status() CredentialStatus
}

// Fingerprint identifies a credential without revealing it.
func Fingerprint(tok string) string {
	if tok == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(tok))
	return hex.EncodeToString(sum[:6])
}

// Status implements Describer.
func (e EnvToken) Status() CredentialStatus {
	return CredentialStatus{Source: "env " + e.Var, Fingerprint: Fingerprint(os.Getenv(e.Var))}
}

// FileToken reads the credential from a file and re-reads it when the file
// changes, so whatever rotates the file (a Kubernetes Secret volume, Vault
// Agent, external-secrets, a cron job) rotates the gateway's credential
// without a restart.
type FileToken struct {
	Path string
	Log  *slog.Logger

	mu        sync.Mutex
	tok       string
	mod       time.Time
	size      int64
	stale     bool
	refreshes int
	last      time.Time
	lastErr   string
}

// Token implements CredentialSource.
func (f *FileToken) Token(context.Context) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fi, err := os.Stat(f.Path)
	if err != nil {
		f.lastErr = err.Error()
		return "", fmt.Errorf("credential file: %w", err)
	}
	if f.tok != "" && !f.stale && fi.ModTime().Equal(f.mod) && fi.Size() == f.size {
		return f.tok, nil
	}
	b, err := os.ReadFile(f.Path)
	if err != nil {
		f.lastErr = err.Error()
		return "", fmt.Errorf("credential file: %w", err)
	}
	tok := strings.TrimSpace(string(b))
	if tok == "" {
		f.lastErr = "file is empty"
		return "", fmt.Errorf("credential file %s is empty", f.Path)
	}
	if tok != f.tok {
		if f.tok != "" && f.Log != nil {
			f.Log.Info("upstream credential rotated", "source", "file", "fingerprint", Fingerprint(tok))
		}
		f.refreshes++
		f.last = time.Now()
	}
	f.tok, f.mod, f.size, f.stale, f.lastErr = tok, fi.ModTime(), fi.Size(), false, ""
	return tok, nil
}

// Invalidate implements Refresher: re-read the file on the next call.
func (f *FileToken) Invalidate(rejected string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if rejected == f.tok {
		f.stale = true
	}
}

// Status implements Describer.
func (f *FileToken) Status() CredentialStatus {
	f.mu.Lock()
	defer f.mu.Unlock()
	return CredentialStatus{Source: "file " + f.Path, Fingerprint: Fingerprint(f.tok), Refreshes: f.refreshes, LastRefresh: f.last, LastError: f.lastErr}
}

// OAuthToken fetches short-lived credentials from an OAuth 2.0 token
// endpoint with the client credentials grant (RFC 6749 §4.4), caches each
// until shortly before it expires, and fetches a new one then. A leaked
// upstream credential is only good until it expires.
type OAuthToken struct {
	TokenURL     string
	ClientID     string
	ClientSecret string
	Scope        string
	HTTP         *http.Client
	Log          *slog.Logger
	Now          func() time.Time

	mu        sync.Mutex
	tok       string
	expires   time.Time
	refreshAt time.Time
	refreshes int
	last      time.Time
	lastErr   string
}

func (o *OAuthToken) now() time.Time {
	if o.Now != nil {
		return o.Now()
	}
	return time.Now()
}

// Token implements CredentialSource. Callers share one fetch.
func (o *OAuthToken) Token(ctx context.Context) (string, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.tok != "" && o.now().Before(o.refreshAt) {
		return o.tok, nil
	}
	tok, ttl, err := o.fetch(ctx)
	if err != nil {
		o.lastErr = err.Error()
		// Keep using a still-valid credential if the endpoint hiccups.
		if o.tok != "" && o.now().Before(o.expires) {
			if o.Log != nil {
				o.Log.Warn("upstream credential refresh failed; using the current one until it expires", "error", err, "expires_in", o.expires.Sub(o.now()).Round(time.Second))
			}
			return o.tok, nil
		}
		return "", err
	}
	now := o.now()
	o.tok, o.expires, o.lastErr = tok, now.Add(ttl), ""
	// Refresh with a third of the lifetime left (at most a minute early).
	o.refreshAt = o.expires.Add(-min(ttl/3, time.Minute))
	o.refreshes++
	o.last = now
	if o.Log != nil {
		o.Log.Info("upstream credential refreshed", "source", "oauth", "fingerprint", Fingerprint(tok), "expires_in", ttl)
	}
	return tok, nil
}

func (o *OAuthToken) fetch(ctx context.Context) (string, time.Duration, error) {
	form := url.Values{"grant_type": {"client_credentials"}}
	if o.Scope != "" {
		form.Set("scope", o.Scope)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, o.TokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", 0, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.SetBasicAuth(url.QueryEscape(o.ClientID), url.QueryEscape(o.ClientSecret))
	c := o.HTTP
	if c == nil {
		c = &http.Client{Timeout: 10 * time.Second}
	}
	resp, err := c.Do(req) //nolint:gosec // operator-configured token endpoint
	if err != nil {
		return "", 0, fmt.Errorf("token endpoint: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	var r struct {
		AccessToken string `json:"access_token"`
		TokenType   string `json:"token_type"`
		ExpiresIn   int64  `json:"expires_in"`
		Error       string `json:"error"`
	}
	_ = json.Unmarshal(body, &r)
	switch {
	case resp.StatusCode != http.StatusOK:
		msg := r.Error
		if msg == "" {
			msg = resp.Status
		}
		return "", 0, fmt.Errorf("token endpoint refused: %s", msg)
	case r.AccessToken == "":
		return "", 0, errors.New("token endpoint returned no access_token")
	case r.TokenType != "" && !strings.EqualFold(r.TokenType, "bearer"):
		return "", 0, fmt.Errorf("token endpoint returned token_type %q, want Bearer", r.TokenType)
	case r.ExpiresIn <= 0:
		return "", 0, errors.New("token endpoint returned no expires_in; Writ only uses expiring credentials")
	}
	return r.AccessToken, time.Duration(r.ExpiresIn) * time.Second, nil
}

// Invalidate implements Refresher: the upstream rejected tok (revoked
// early), so fetch a new one next time.
func (o *OAuthToken) Invalidate(rejected string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if rejected == o.tok {
		o.refreshAt = time.Time{}
		o.expires = time.Time{}
	}
}

// Status implements Describer.
func (o *OAuthToken) Status() CredentialStatus {
	o.mu.Lock()
	defer o.mu.Unlock()
	return CredentialStatus{Source: "oauth " + o.TokenURL, Fingerprint: Fingerprint(o.tok), Expires: o.expires,
		Refreshes: o.refreshes, LastRefresh: o.last, LastError: o.lastErr}
}

// HTTPClientFor returns an HTTP client that sends creds to the upstream
// the way an HTTP upstream does (bearer token, refresh-and-retry once).
func HTTPClientFor(creds CredentialSource) *http.Client {
	return (&HTTP{Credentials: creds}).httpClient()
}
