package labapi

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"time"

	"github.com/brian-schoonmaker/writ/internal/policy"
	"github.com/brian-schoonmaker/writ/internal/websession"
)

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
	Login   websession.Login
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

// sessions signs people in and reads their sessions.
func (a *Auth) sessions() *websession.Manager {
	return &websession.Manager{
		BaseURL: a.BaseURL, Login: a.Login, Cookie: "writ_lab_session", Key: a.Key, TTL: a.SessionTTL, Log: a.Log,
		Fail: signInFailed,
	}
}

// user is the signed-in person, if any.
func (a *Auth) user(r *http.Request) (User, bool) {
	s, ok := a.sessions().Current(r)
	return User{Email: s.Email, Name: s.Name}, ok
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
	m := a.sessions()
	mux.HandleFunc("GET /auth/login", m.SignIn)
	mux.HandleFunc("GET /auth/callback", m.Callback)
	mux.HandleFunc("POST /auth/logout", func(w http.ResponseWriter, _ *http.Request) {
		m.SignOut(w)
		w.WriteHeader(http.StatusNoContent)
	})
}

// signInFailed is the one page the API serves itself. title and msg are
// Writ's own fixed texts.
func signInFailed(w http.ResponseWriter, status int, title, msg string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; frame-ancestors 'none'")
	w.WriteHeader(status)
	_, _ = fmt.Fprintf(w, `<!doctype html><meta charset="utf-8"><title>%s</title><style>body{font:16px/1.5 system-ui,sans-serif;max-width:36rem;margin:3rem auto;padding:0 1rem}</style><h1>%s</h1><p>%s <a href="/auth/login">Try again</a>.</p>`, title, title, msg)
}

type userKey struct{}

func withUser(ctx context.Context, u User) context.Context {
	return context.WithValue(ctx, userKey{}, u)
}

func userFrom(ctx context.Context) (User, bool) {
	u, ok := ctx.Value(userKey{}).(User)
	return u, ok
}
