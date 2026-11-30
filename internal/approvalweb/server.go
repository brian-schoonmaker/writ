// Package approvalweb is the approvals site: approvers sign in with their
// company SSO (OpenID Connect), open a request from a shared link, and
// approve or deny it. Who may approve what is decided by policy
// (data.writ.approvals.decision), and the audit log records the approver's
// verified email. No Kubernetes or host access is needed.
package approvalweb

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"golang.org/x/oauth2"

	"github.com/brian-schoonmaker/writ/internal/approval"
	"github.com/brian-schoonmaker/writ/internal/oidc"
	"github.com/brian-schoonmaker/writ/internal/policy"
)

// Policy decides whether a signed-in person may approve a request.
type Policy interface {
	DecideApprover(ctx context.Context, in policy.ApproverInput) (policy.Decision, error)
}

// Store holds approval requests: in the gateway's memory (Memory) or as
// Kubernetes AccessRequests (k8sapprove.Store).
type Store interface {
	List(ctx context.Context) ([]approval.Request, error)
	Get(ctx context.Context, id string) (approval.Request, error)
	// Resolve records a signed-in approver's decision.
	Resolve(ctx context.Context, id string, approve bool, approver, comment string) (approval.Request, error)
}

// Memory adapts the gateway's in-memory approval.Store.
type Memory struct{ S *approval.Store }

// List implements Store.
func (m Memory) List(context.Context) ([]approval.Request, error) { return m.S.List(""), nil }

// Get implements Store.
func (m Memory) Get(_ context.Context, id string) (approval.Request, error) { return m.S.Get(id) }

// Resolve implements Store.
func (m Memory) Resolve(_ context.Context, id string, approve bool, approver, comment string) (approval.Request, error) {
	return m.S.ResolveVia(id, approve, approver, comment, approval.ViaSSO)
}

// Login is an OIDC sign-in (oidc.Provider implements it).
type Login interface {
	AuthCodeURL(ctx context.Context, state, nonce, verifier string) (string, error)
	Exchange(ctx context.Context, code, nonce, verifier string) (oidc.Claims, error)
}

// Server serves the approvals site.
type Server struct {
	// BaseURL is the site's public URL, e.g. https://approvals.example.com;
	// links and the OIDC redirect URL (BaseURL + /callback) are built from it.
	BaseURL *url.URL
	Issuer  string // the OIDC issuer, recorded with each approver
	Login   Login
	Store   Store
	Policy  Policy
	// Key signs session cookies. A random key per process is fine: a
	// restart signs everyone out.
	Key        []byte
	SessionTTL time.Duration // default 8h
	// Dashboard, if set, is served at /dashboard to the upstream's approvers.
	Dashboard *Dashboard
	Log       *slog.Logger
	Now       func() time.Time
}

// Link returns the shareable URL of a request.
func (s *Server) Link(id string) string {
	return s.BaseURL.JoinPath("r", id).String()
}

const (
	sessionCookie = "writ_session"
	loginCookie   = "writ_login"
)

type session struct {
	Email   string `json:"email"`
	Name    string `json:"name"`
	CSRF    string `json:"csrf"`
	Expires int64  `json:"exp"`
}

type pendingLogin struct {
	State, Nonce, Verifier, Next string
	Expires                      int64 `json:"exp"`
}

// Handler returns the site's routes.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok\n")) })
	mux.HandleFunc("GET /login", s.login)
	mux.HandleFunc("GET /callback", s.callback)
	mux.HandleFunc("POST /logout", s.logout)
	mux.HandleFunc("GET /{$}", s.list)
	mux.HandleFunc("GET /r/{id}", s.show)
	mux.HandleFunc("GET /dashboard", s.dashboard)
	mux.HandleFunc("POST /r/{id}", s.resolve)
	return headers(mux)
}

// headers applies to every response: no framing (clickjacking), no
// scripts, forms only to this site, nothing cached, and no Referer to other
// sites (the callback URL carries an authorization code). The policy must
// not be "no-referrer": with it, browsers send "Origin: null" on form posts,
// and formCSRF (rightly) refuses them.
func headers(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
		h.Set("X-Frame-Options", "DENY")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

func (s *Server) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Server) secure() bool { return s.BaseURL.Scheme == "https" }

func random() string {
	b := make([]byte, 24)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// --- signed cookies ---

func (s *Server) sign(v any) string {
	b, _ := json.Marshal(v)
	payload := base64.RawURLEncoding.EncodeToString(b)
	m := hmac.New(sha256.New, s.Key)
	m.Write([]byte(payload))
	return payload + "." + base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

func (s *Server) unsign(raw string, v any) bool {
	payload, mac, ok := strings.Cut(raw, ".")
	if !ok {
		return false
	}
	m := hmac.New(sha256.New, s.Key)
	m.Write([]byte(payload))
	want := base64.RawURLEncoding.EncodeToString(m.Sum(nil))
	if subtle.ConstantTimeCompare([]byte(mac), []byte(want)) != 1 {
		return false
	}
	b, err := base64.RawURLEncoding.DecodeString(payload)
	return err == nil && json.Unmarshal(b, v) == nil
}

// Cookies are Secure whenever BaseURL is https; only a plain-http local
// development URL gets non-Secure cookies, which browsers wouldn't send
// otherwise.
func (s *Server) setCookie(w http.ResponseWriter, name, value string, maxAge time.Duration) {
	http.SetCookie(w, &http.Cookie{ //nolint:gosec // Secure follows the site's scheme (see above)
		Name: name, Value: value, Path: "/", MaxAge: int(maxAge.Seconds()),
		HttpOnly: true, Secure: s.secure(), SameSite: http.SameSiteLaxMode,
	})
}

func (s *Server) clearCookie(w http.ResponseWriter, name string) {
	http.SetCookie(w, &http.Cookie{ //nolint:gosec // Secure follows the site's scheme, as in setCookie
		Name: name, Value: "", Path: "/", MaxAge: -1,
		HttpOnly: true, Secure: s.secure(), SameSite: http.SameSiteLaxMode,
	})
}

func (s *Server) session(r *http.Request) (session, bool) {
	c, err := r.Cookie(sessionCookie)
	if err != nil {
		return session{}, false
	}
	var sess session
	if !s.unsign(c.Value, &sess) || s.now().Unix() > sess.Expires || sess.Email == "" {
		return session{}, false
	}
	return sess, true
}

// requireSession sends a signed-out visitor to sign in, then back here.
func (s *Server) requireSession(w http.ResponseWriter, r *http.Request) (session, bool) {
	sess, ok := s.session(r)
	if !ok {
		http.Redirect(w, r, "/login?next="+url.QueryEscape(r.URL.RequestURI()), http.StatusFound)
	}
	return sess, ok
}

// safeNext allows only local paths, so the login can't be used to bounce
// someone to another site.
func safeNext(next string) string {
	if !strings.HasPrefix(next, "/") || strings.HasPrefix(next, "//") || strings.ContainsAny(next, "\\\r\n") {
		return "/"
	}
	return next
}

// --- sign-in ---

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	pl := pendingLogin{
		State: random(), Nonce: random(), Verifier: oauth2.GenerateVerifier(),
		Next: safeNext(r.URL.Query().Get("next")), Expires: s.now().Add(10 * time.Minute).Unix(),
	}
	dest, err := s.Login.AuthCodeURL(r.Context(), pl.State, pl.Nonce, pl.Verifier)
	if err != nil {
		s.Log.Error("sign-in unavailable", "error", err)
		s.page(w, http.StatusBadGateway, "message", pageData{Title: "Sign-in unavailable", Message: "The identity provider can't be reached. Try again shortly."})
		return
	}
	s.setCookie(w, loginCookie, s.sign(pl), 10*time.Minute)
	http.Redirect(w, r, dest, http.StatusFound)
}

func (s *Server) callback(w http.ResponseWriter, r *http.Request) {
	fail := func(msg string, err error) {
		s.Log.Warn("sign-in failed", "reason", msg, "error", err)
		s.page(w, http.StatusUnauthorized, "message", pageData{Title: "Sign-in failed", Message: msg, Link: "/login", LinkText: "Try again"})
	}
	c, err := r.Cookie(loginCookie)
	var pl pendingLogin
	if err != nil || !s.unsign(c.Value, &pl) || s.now().Unix() > pl.Expires {
		fail("This sign-in expired or was started in another browser.", err)
		return
	}
	s.clearCookie(w, loginCookie) // single use
	q := r.URL.Query()
	if e := q.Get("error"); e != "" {
		fail("The identity provider refused the sign-in ("+e+").", nil)
		return
	}
	if subtle.ConstantTimeCompare([]byte(q.Get("state")), []byte(pl.State)) != 1 {
		fail("This sign-in doesn't match the one this browser started.", nil)
		return
	}
	claims, err := s.Login.Exchange(r.Context(), q.Get("code"), pl.Nonce, pl.Verifier)
	if err != nil {
		fail("The identity provider's answer couldn't be verified.", err)
		return
	}
	ttl := s.SessionTTL
	if ttl <= 0 {
		ttl = 8 * time.Hour
	}
	sess := session{Email: strings.ToLower(claims.Email), Name: claims.Name, CSRF: random(), Expires: s.now().Add(ttl).Unix()}
	s.setCookie(w, sessionCookie, s.sign(sess), ttl)
	s.Log.Info("approver signed in", "email", sess.Email)
	http.Redirect(w, r, safeNext(pl.Next), http.StatusFound)
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	if sess, ok := s.session(r); ok && s.formCSRF(r, sess) {
		s.clearCookie(w, sessionCookie)
	}
	s.page(w, http.StatusOK, "message", pageData{Title: "Signed out", Message: "You're signed out.", Link: "/", LinkText: "Sign in again"})
}

// formCSRF checks a state-changing form: the per-session token must match,
// and a browser-sent Origin must be this site. (SameSite=Lax cookies already
// keep other sites' forms from carrying the session.)
func (s *Server) formCSRF(r *http.Request, sess session) bool {
	if o := r.Header.Get("Origin"); o != "" && o != s.origin() {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(r.PostFormValue("csrf")), []byte(sess.CSRF)) == 1
}

func (s *Server) origin() string { return s.BaseURL.Scheme + "://" + s.BaseURL.Host }

// --- pages ---

func (s *Server) list(w http.ResponseWriter, r *http.Request) {
	sess, ok := s.requireSession(w, r)
	if !ok {
		return
	}
	all, err := s.Store.List(r.Context())
	if err != nil {
		s.Log.Error("list approvals", "error", err)
		s.page(w, http.StatusBadGateway, "message", pageData{Title: "Approvals unavailable", Session: sess, Message: "Approval requests can't be loaded right now. Try again shortly."})
		return
	}
	var pending, recent []approval.Request
	for i := len(all) - 1; i >= 0; i-- { // newest first
		if all[i].Status == approval.Pending {
			pending = append(pending, all[i])
		} else if len(recent) < 20 {
			recent = append(recent, all[i])
		}
	}
	s.page(w, http.StatusOK, "list", pageData{Title: "Approvals", Session: sess, Pending: pending, Recent: recent, Refresh: true})
}

func (s *Server) show(w http.ResponseWriter, r *http.Request) {
	sess, ok := s.requireSession(w, r)
	if !ok {
		return
	}
	req, err := s.Store.Get(r.Context(), r.PathValue("id"))
	if err != nil {
		if !errors.Is(err, approval.ErrNotFound) {
			s.Log.Error("get approval", "approval", r.PathValue("id"), "error", err)
		}
		s.page(w, http.StatusNotFound, "message", pageData{Title: "Not found", Session: sess, Message: "No approval request " + r.PathValue("id") + ". It may be old: the gateway keeps the most recent requests only.", Link: "/", LinkText: "All approvals"})
		return
	}
	d := pageData{Title: "Request " + req.ID, Session: sess, Request: &req, Resources: pretty(req.Resources), Args: pretty(req.Args)}
	if req.Status == approval.Pending {
		d.Allowed, d.Denials = s.mayApprove(r.Context(), sess, req)
	}
	s.page(w, http.StatusOK, "request", d)
}

func (s *Server) resolve(w http.ResponseWriter, r *http.Request) {
	sess, ok := s.session(r)
	if !ok {
		http.Redirect(w, r, "/login?next="+url.QueryEscape("/r/"+r.PathValue("id")), http.StatusSeeOther)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 8<<10)
	if !s.formCSRF(r, sess) {
		s.page(w, http.StatusForbidden, "message", pageData{Title: "Request refused", Session: sess, Message: "This form is stale or came from another site. Reload the request and try again.", Link: "/r/" + r.PathValue("id"), LinkText: "Reload"})
		return
	}
	action := r.PostFormValue("action")
	if action != "approve" && action != "deny" {
		http.Error(w, "action must be approve or deny", http.StatusBadRequest)
		return
	}
	req, err := s.Store.Get(r.Context(), r.PathValue("id"))
	if err != nil {
		s.page(w, http.StatusNotFound, "message", pageData{Title: "Not found", Session: sess, Message: "No approval request " + r.PathValue("id") + ".", Link: "/", LinkText: "All approvals"})
		return
	}
	// Denying is also a decision only approvers may make: otherwise anyone
	// who can sign in could block production changes.
	if allowed, why := s.mayApprove(r.Context(), sess, req); !allowed {
		s.Log.Warn("approval refused by policy", "approval", req.ID, "approver", sess.Email, "action", action, "reasons", strings.Join(why, "; "))
		s.page(w, http.StatusForbidden, "message", pageData{Title: "Not allowed", Session: sess, Message: "You can't " + action + " this request: " + strings.Join(why, "; "), Link: "/r/" + req.ID, LinkText: "Back to the request"})
		return
	}
	comment := strings.TrimSpace(r.PostFormValue("comment"))
	if len(comment) > 500 {
		comment = comment[:500]
	}
	res, err := s.Store.Resolve(r.Context(), req.ID, action == "approve", sess.Email, comment)
	if err != nil {
		status, msg := http.StatusInternalServerError, "Your decision couldn't be recorded. Try again."
		if errors.Is(err, approval.ErrAlreadyResolved) {
			status, msg = http.StatusConflict, "This request was already "+string(res.Status)+"."
		} else {
			s.Log.Error("record decision", "approval", req.ID, "error", err)
		}
		s.page(w, status, "message", pageData{Title: "Not changed", Session: sess, Message: msg, Link: "/r/" + req.ID, LinkText: "Back to the request"})
		return
	}
	s.Log.Info("approval resolved", "approval", res.ID, "status", res.Status, "approver", res.Approver, "via", res.Via)
	http.Redirect(w, r, "/r/"+res.ID, http.StatusSeeOther)
}

// mayApprove asks policy; any error means no.
func (s *Server) mayApprove(ctx context.Context, sess session, req approval.Request) (bool, []string) {
	d, err := s.Policy.DecideApprover(ctx, policy.ApproverInput{
		Approver: policy.Approver{Email: sess.Email, Name: sess.Name, Issuer: s.Issuer},
		Request: policy.ApprovalRequest{
			ID: req.ID, Upstream: req.Upstream, Tool: req.Tool, Class: req.Class,
			Agent: req.Agent, OnBehalfOf: req.OnBehalfOf, Resources: req.Resources, Reasons: req.Reasons,
		},
	})
	if err != nil {
		s.Log.Error("approver policy failed; refusing", "approval", req.ID, "error", err)
		return false, []string{"the approver policy could not be evaluated"}
	}
	if !d.Allow && len(d.Reasons) == 0 {
		d.Reasons = []string{"policy gave no reason"}
	}
	return d.Allow, d.Reasons
}

func pretty(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return string(raw)
	}
	b, _ := json.MarshalIndent(v, "", "  ")
	return string(b)
}

type pageData struct {
	Title    string
	Session  session
	Refresh  bool
	Message  string
	Link     string
	LinkText string

	Pending, Recent []approval.Request

	Request         *approval.Request
	Resources, Args string
	Allowed         bool
	Denials         []string
}

func (s *Server) page(w http.ResponseWriter, status int, name string, d pageData) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	if err := pages.ExecuteTemplate(w, name, d); err != nil {
		s.Log.Error("render page", "page", name, "error", err)
	}
}
