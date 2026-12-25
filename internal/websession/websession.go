// Package websession signs people in to Writ's web pages with OpenID Connect
// and keeps them signed in with an HMAC-signed cookie. The approvals site and
// the lab console share it.
package websession

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"golang.org/x/oauth2"

	"github.com/brian-schoonmaker/writ/internal/oidc"
)

// Login is an OIDC sign-in (*oidc.Provider).
type Login interface {
	AuthCodeURL(ctx context.Context, state, nonce, verifier string) (string, error)
	Exchange(ctx context.Context, code, nonce, verifier string) (oidc.Claims, error)
}

// Session is a signed-in person.
type Session struct {
	Email string `json:"email"`
	Name  string `json:"name"`
	// CSRF is a per-session secret for form posts.
	CSRF    string `json:"csrf"`
	Expires int64  `json:"exp"`
}

// Manager signs people in and reads their sessions.
type Manager struct {
	BaseURL *url.URL // the site's public URL
	Login   Login
	// Cookie names the session cookie; the short-lived sign-in cookie is
	// Cookie + "_login".
	Cookie string
	Key    []byte        // signs cookies (32 random bytes)
	TTL    time.Duration // default 8h
	// Fail shows a sign-in problem.
	Fail func(w http.ResponseWriter, status int, title, message string)
	Log  *slog.Logger
	Now  func() time.Time
}

type pendingLogin struct {
	State, Nonce, Verifier, Next string
	Expires                      int64
}

const loginTTL = 10 * time.Minute

// Current is the signed-in person, if any.
func (m *Manager) Current(r *http.Request) (Session, bool) {
	var s Session
	c, err := r.Cookie(m.Cookie)
	if err != nil || !m.unsign(m.Cookie, c.Value, &s) || m.now().Unix() > s.Expires || s.Email == "" {
		return Session{}, false
	}
	return s, true
}

// SignIn sends the browser to the identity provider. The ?next= path is
// where they land afterwards.
func (m *Manager) SignIn(w http.ResponseWriter, r *http.Request) {
	pl := pendingLogin{
		State: random(), Nonce: random(), Verifier: oauth2.GenerateVerifier(),
		Next: SafeNext(r.URL.Query().Get("next")), Expires: m.now().Add(loginTTL).Unix(),
	}
	dest, err := m.Login.AuthCodeURL(r.Context(), pl.State, pl.Nonce, pl.Verifier)
	if err != nil {
		m.Log.Error("sign-in unavailable", "error", err)
		m.Fail(w, http.StatusBadGateway, "Sign-in unavailable", "The identity provider can't be reached. Try again shortly.")
		return
	}
	m.setCookie(w, m.loginCookie(), m.sign(m.loginCookie(), pl), loginTTL)
	http.Redirect(w, r, dest, http.StatusFound)
}

// Callback finishes a sign-in the same browser started.
func (m *Manager) Callback(w http.ResponseWriter, r *http.Request) {
	fail := func(msg string, err error) {
		m.Log.Warn("sign-in failed", "reason", msg, "error", err)
		m.Fail(w, http.StatusUnauthorized, "Sign-in failed", msg)
	}
	c, err := r.Cookie(m.loginCookie())
	var pl pendingLogin
	if err != nil || !m.unsign(m.loginCookie(), c.Value, &pl) || m.now().Unix() > pl.Expires {
		fail("This sign-in expired or was started in another browser.", err)
		return
	}
	m.setCookie(w, m.loginCookie(), "", -time.Second) // single use
	q := r.URL.Query()
	if e := q.Get("error"); e != "" {
		fail("The identity provider refused the sign-in.", nil)
		return
	}
	if subtle.ConstantTimeCompare([]byte(q.Get("state")), []byte(pl.State)) != 1 {
		fail("This sign-in doesn't match the one this browser started.", nil)
		return
	}
	claims, err := m.Login.Exchange(r.Context(), q.Get("code"), pl.Nonce, pl.Verifier)
	if err != nil {
		fail("The identity provider's answer couldn't be verified.", err)
		return
	}
	ttl := m.TTL
	if ttl <= 0 {
		ttl = 8 * time.Hour
	}
	s := Session{Email: strings.ToLower(claims.Email), Name: claims.Name, CSRF: random(), Expires: m.now().Add(ttl).Unix()}
	m.setCookie(w, m.Cookie, m.sign(m.Cookie, s), ttl)
	m.Log.Info("signed in", "email", s.Email)
	http.Redirect(w, r, SafeNext(pl.Next), http.StatusFound)
}

// SignOut ends the browser's session.
func (m *Manager) SignOut(w http.ResponseWriter) { m.setCookie(w, m.Cookie, "", -time.Second) }

// SafeNext allows only local paths, so a sign-in can't bounce someone to
// another site.
func SafeNext(next string) string {
	if !strings.HasPrefix(next, "/") || strings.HasPrefix(next, "//") || strings.ContainsAny(next, "\\\t\r\n") {
		return "/"
	}
	return next
}

func (m *Manager) loginCookie() string { return m.Cookie + "_login" }

func (m *Manager) now() time.Time {
	if m.Now != nil {
		return m.Now()
	}
	return time.Now()
}

func random() string {
	b := make([]byte, 24)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// mac covers the cookie's name, so one kind of cookie can't pass as another.
func (m *Manager) mac(name, payload string) string {
	h := hmac.New(sha256.New, m.Key)
	h.Write([]byte(name + "\x00" + payload))
	return base64.RawURLEncoding.EncodeToString(h.Sum(nil))
}

func (m *Manager) sign(name string, v any) string {
	b, _ := json.Marshal(v)
	payload := base64.RawURLEncoding.EncodeToString(b)
	return payload + "." + m.mac(name, payload)
}

func (m *Manager) unsign(name, raw string, v any) bool {
	payload, mac, ok := strings.Cut(raw, ".")
	if !ok || subtle.ConstantTimeCompare([]byte(mac), []byte(m.mac(name, payload))) != 1 {
		return false
	}
	b, err := base64.RawURLEncoding.DecodeString(payload)
	return err == nil && json.Unmarshal(b, v) == nil
}

// setCookie: Secure whenever the site is https. Only a plain-http local
// development URL gets non-Secure cookies, which browsers wouldn't send
// otherwise.
func (m *Manager) setCookie(w http.ResponseWriter, name, value string, maxAge time.Duration) {
	http.SetCookie(w, &http.Cookie{ //nolint:gosec // Secure follows the site's scheme (see above)
		Name: name, Value: value, Path: "/", MaxAge: int(maxAge.Seconds()),
		HttpOnly: true, Secure: m.BaseURL.Scheme == "https", SameSite: http.SameSiteLaxMode,
	})
}
