package labapi

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"golang.org/x/oauth2"

	"github.com/brian-schoonmaker/writ/internal/oidc"
	"github.com/brian-schoonmaker/writ/internal/policy"
)

// Login is the OIDC sign-in the lab uses (*oidc.Provider).
type Login interface {
	AuthCodeURL(ctx context.Context, state, nonce, verifier string) (string, error)
	Exchange(ctx context.Context, code, nonce, verifier string) (oidc.Claims, error)
}

// Authorizer decides what a signed-in person may do in the lab
// (*policy.OPA, data.writ.lab.decision).
type Authorizer interface {
	DecideLab(ctx context.Context, in policy.LabInput) (policy.Decision, error)
}

// Auth turns on sign-in for a lab that serves more than its own machine.
// People sign in with OIDC; policy decides what each may do (view, edit,
// run, decide); and decisions on waiting calls are always made as the
// signed-in person.
type Auth struct {
	// BaseURL is the lab's public URL; the OIDC redirect is BaseURL +
	// /auth/callback, and requests must name its host.
	BaseURL *url.URL
	Login   Login
	Policy  Authorizer
	// Key signs session cookies (32 random bytes).
	Key        []byte
	SessionTTL time.Duration
	Log        *slog.Logger
}

// User is a signed-in person.
type User struct {
	Email string `json:"email"`
	Name  string `json:"name,omitempty"`
}

const (
	sessionCookie = "writ_lab_session"
	loginCookie   = "writ_lab_login"
)

type session struct {
	User
	Expires int64 `json:"exp"`
}

type pendingLogin struct {
	State, Nonce, Verifier, Next string
	Expires                      int64
}

func (a *Auth) secure() bool { return a.BaseURL.Scheme == "https" }

func (a *Auth) sign(v any) string {
	b, _ := json.Marshal(v)
	payload := base64.RawURLEncoding.EncodeToString(b)
	m := hmac.New(sha256.New, a.Key)
	m.Write([]byte(payload))
	return payload + "." + base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

func (a *Auth) unsign(raw string, v any) bool {
	payload, mac, ok := strings.Cut(raw, ".")
	if !ok {
		return false
	}
	m := hmac.New(sha256.New, a.Key)
	m.Write([]byte(payload))
	if subtle.ConstantTimeCompare([]byte(mac), []byte(base64.RawURLEncoding.EncodeToString(m.Sum(nil)))) != 1 {
		return false
	}
	b, err := base64.RawURLEncoding.DecodeString(payload)
	return err == nil && json.Unmarshal(b, v) == nil
}

// Cookies are Secure whenever the lab's URL is https.
func (a *Auth) setCookie(w http.ResponseWriter, name, value string, maxAge time.Duration) {
	http.SetCookie(w, &http.Cookie{ //nolint:gosec // Secure follows the lab's scheme (see above)
		Name: name, Value: value, Path: "/", MaxAge: int(maxAge.Seconds()),
		HttpOnly: true, Secure: a.secure(), SameSite: http.SameSiteLaxMode,
	})
}

func (a *Auth) clearCookie(w http.ResponseWriter, name string) {
	a.setCookie(w, name, "", -time.Second)
}

// user is the signed-in person, if any.
func (a *Auth) user(r *http.Request) (User, bool) {
	c, err := r.Cookie(sessionCookie)
	if err != nil {
		return User{}, false
	}
	var s session
	if !a.unsign(c.Value, &s) || time.Now().Unix() > s.Expires || s.Email == "" {
		return User{}, false
	}
	return s.User, true
}

// may asks policy whether u may take action, with its reasons if not.
// Policy errors deny.
func (a *Auth) may(ctx context.Context, u User, action string) (bool, []string) {
	d, err := a.Policy.DecideLab(ctx, policy.LabInput{User: policy.Approver{Email: u.Email, Name: u.Name}, Action: action})
	if err != nil {
		a.Log.Error("lab policy unavailable; denying", "action", action, "error", err)
		return false, []string{"the lab's policy could not be evaluated"}
	}
	return d.Allow, d.Reasons
}

// register serves /auth/login, /auth/callback, and /auth/logout.
func (a *Auth) register(mux *http.ServeMux) {
	mux.HandleFunc("GET /auth/login", a.login)
	mux.HandleFunc("GET /auth/callback", a.callback)
	mux.HandleFunc("POST /auth/logout", a.logout)
}

func random() string {
	b := make([]byte, 24)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// safeNext allows only local paths, so sign-in can't bounce people elsewhere.
func safeNext(next string) string {
	if !strings.HasPrefix(next, "/") || strings.HasPrefix(next, "//") || strings.ContainsAny(next, "\\\r\n") {
		return "/"
	}
	return next
}

func (a *Auth) login(w http.ResponseWriter, r *http.Request) {
	pl := pendingLogin{State: random(), Nonce: random(), Verifier: oauth2.GenerateVerifier(), Next: safeNext(r.URL.Query().Get("next")), Expires: time.Now().Add(10 * time.Minute).Unix()}
	dest, err := a.Login.AuthCodeURL(r.Context(), pl.State, pl.Nonce, pl.Verifier)
	if err != nil {
		a.Log.Error("sign-in unavailable", "error", err)
		message(w, http.StatusBadGateway, "Sign-in unavailable", "The identity provider can't be reached. Try again shortly.")
		return
	}
	a.setCookie(w, loginCookie, a.sign(pl), 10*time.Minute)
	http.Redirect(w, r, dest, http.StatusFound)
}

func (a *Auth) callback(w http.ResponseWriter, r *http.Request) {
	fail := func(msg string, err error) {
		a.Log.Warn("lab sign-in failed", "reason", msg, "error", err)
		message(w, http.StatusUnauthorized, "Sign-in failed", msg+` <a href="/auth/login">Try again</a>.`)
	}
	c, err := r.Cookie(loginCookie)
	var pl pendingLogin
	if err != nil || !a.unsign(c.Value, &pl) || time.Now().Unix() > pl.Expires {
		fail("This sign-in expired or was started in another browser.", err)
		return
	}
	a.clearCookie(w, loginCookie) // single use
	q := r.URL.Query()
	if e := q.Get("error"); e != "" {
		fail("The identity provider refused the sign-in.", nil)
		return
	}
	if subtle.ConstantTimeCompare([]byte(q.Get("state")), []byte(pl.State)) != 1 {
		fail("This sign-in doesn't match the one this browser started.", nil)
		return
	}
	claims, err := a.Login.Exchange(r.Context(), q.Get("code"), pl.Nonce, pl.Verifier)
	if err != nil {
		fail("The identity provider's answer couldn't be verified.", err)
		return
	}
	ttl := a.SessionTTL
	if ttl <= 0 {
		ttl = 8 * time.Hour
	}
	s := session{User: User{Email: strings.ToLower(claims.Email), Name: claims.Name}, Expires: time.Now().Add(ttl).Unix()}
	a.setCookie(w, sessionCookie, a.sign(s), ttl)
	a.Log.Info("lab sign-in", "email", s.Email)
	http.Redirect(w, r, safeNext(pl.Next), http.StatusFound)
}

func (a *Auth) logout(w http.ResponseWriter, _ *http.Request) {
	a.clearCookie(w, sessionCookie)
	w.WriteHeader(http.StatusNoContent)
}

func message(w http.ResponseWriter, status int, title, body string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; frame-ancestors 'none'")
	w.WriteHeader(status)
	_, _ = fmt.Fprintf(w, `<!doctype html><meta charset="utf-8"><title>%s</title><style>body{font:16px/1.5 system-ui,sans-serif;max-width:36rem;margin:3rem auto;padding:0 1rem}</style><h1>%s</h1><p>%s</p>`, title, title, body)
}

type userKey struct{}

func withUser(ctx context.Context, u User) context.Context {
	return context.WithValue(ctx, userKey{}, u)
}

func userFrom(ctx context.Context) (User, bool) {
	u, ok := ctx.Value(userKey{}).(User)
	return u, ok
}
