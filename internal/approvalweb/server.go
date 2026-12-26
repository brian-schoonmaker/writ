// Package approvalweb is the approvals site: approvers sign in with their
// company SSO (OpenID Connect), open a request from a shared link, and
// approve or deny it. Who may approve what is decided by policy
// (data.writ.approvals.decision), and the audit log records the approver's
// verified email. No Kubernetes or host access is needed.
package approvalweb

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode"
	"unicode/utf16"

	"github.com/brian-schoonmaker/writ/internal/approval"
	"github.com/brian-schoonmaker/writ/internal/httpx"
	"github.com/brian-schoonmaker/writ/internal/policy"
	"github.com/brian-schoonmaker/writ/internal/websession"
	"github.com/brian-schoonmaker/writ/internal/webui"
)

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

// Server serves the approvals site.
type Server struct {
	// BaseURL is the site's public URL, e.g. https://approvals.example.com;
	// links and the OIDC redirect URL (BaseURL + /callback) are built from it.
	BaseURL *url.URL
	Issuer  string // the OIDC issuer, recorded with each approver
	Login   websession.Login
	Store   Store
	Policy  approval.ApproverPolicy
	// Key signs session cookies. A random key per process is fine: a
	// restart signs everyone out.
	Key        []byte
	SessionTTL time.Duration // default 8h
	// Dashboard, if set, is served at /dashboard to the upstream's approvers.
	Dashboard *Dashboard
	// Sites are linked to from every page.
	Sites []webui.Link
	Log   *slog.Logger
	Now   func() time.Time
}

// Link returns the shareable URL of a request.
func (s *Server) Link(id string) string {
	return s.BaseURL.JoinPath("r", id).String()
}

type session = websession.Session

// auth signs approvers in and reads their sessions.
func (s *Server) auth() *websession.Manager {
	return &websession.Manager{
		BaseURL: s.BaseURL, Login: s.Login, Cookie: "writ_session", Key: s.Key, TTL: s.SessionTTL, Log: s.Log, Now: s.Now,
		Fail: func(w http.ResponseWriter, status int, title, msg string) {
			s.page(w, status, "message", pageData{Title: title, Message: msg, Link: "/login", LinkText: "Try again"})
		},
	}
}

// Handler returns the site's routes.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", httpx.Healthz)
	mux.HandleFunc("GET /login", s.auth().SignIn)
	mux.HandleFunc("GET /callback", s.auth().Callback)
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

// requireSession sends a signed-out visitor to sign in, then back here.
func (s *Server) requireSession(w http.ResponseWriter, r *http.Request) (session, bool) {
	sess, ok := s.auth().Current(r)
	if !ok {
		http.Redirect(w, r, "/login?next="+url.QueryEscape(r.URL.RequestURI()), http.StatusFound)
	}
	return sess, ok
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	if sess, ok := s.auth().Current(r); ok && s.formCSRF(r, sess) {
		s.auth().SignOut(w)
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
	views := map[string]bool{}           // by upstream
	for i := len(all) - 1; i >= 0; i-- { // newest first
		up := all[i].Upstream
		if _, asked := views[up]; !asked {
			views[up], _ = s.mayView(r.Context(), sess, up)
		}
		if !views[up] {
			continue
		}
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
	if ok, why := s.mayView(r.Context(), sess, req.Upstream); !ok {
		s.notAllowed(w, sess, why)
		return
	}
	d := pageData{Title: "Request " + req.ID, Session: sess, Request: &req, Resources: pretty(req.Resources), Args: pretty(req.Args)}
	if req.Status == approval.Pending {
		d.Allowed, d.Denials = s.mayApprove(r.Context(), sess, req)
	}
	s.page(w, http.StatusOK, "request", d)
}

func (s *Server) resolve(w http.ResponseWriter, r *http.Request) {
	sess, ok := s.auth().Current(r)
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
	reasons, err := approval.Refusal(ctx, s.Policy, policy.Approver{Email: sess.Email, Name: sess.Name, Issuer: s.Issuer}, req)
	if err != nil {
		s.Log.Error("approver policy failed; refusing", "approval", req.ID, "error", err)
	}
	return len(reasons) == 0, reasons
}

// pretty indents JSON for a page.
func pretty(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var out bytes.Buffer
	if json.Indent(&out, raw, "", "  ") != nil {
		return string(raw)
	}
	return escapeInvisible(out.String())
}

// escapeInvisible writes characters that don't show, or that reorder text
// around them (bidirectional overrides, zero-width spaces), as \u escapes,
// so an agent can't make arguments look like something else.
func escapeInvisible(s string) string {
	var out strings.Builder
	for _, c := range s {
		if c == ' ' || !unicode.In(c, unicode.Cf, unicode.Zs, unicode.Co) {
			out.WriteRune(c)
			continue
		}
		for _, u := range utf16.Encode([]rune{c}) {
			fmt.Fprintf(&out, `\u%04x`, u)
		}
	}
	return out.String()
}

type pageData struct {
	Page     webui.Page // filled in by frame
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

// frame fills in what goes around a page at path.
func (s *Server) frame(d pageData, path string) pageData {
	d.Page = webui.Page{Title: d.Title, Site: "approvals", Sites: s.Sites, User: d.Session.Email, CSRF: d.Session.CSRF, Narrow: path != "/dashboard"}
	if d.Refresh {
		d.Page.Refresh = 5
	}
	if d.Session.Email != "" {
		d.Page.Pages = append(d.Page.Pages, webui.Link{Name: "Requests", URL: "/", Current: path == "/"})
		if s.Dashboard != nil {
			d.Page.Pages = append(d.Page.Pages, webui.Link{Name: "Dashboard", URL: "/dashboard", Current: path == "/dashboard"})
		}
	}
	return d
}

func (s *Server) page(w http.ResponseWriter, status int, name string, d pageData) {
	path := ""
	if name == "list" {
		path = "/"
	}
	d = s.frame(d, path)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	if err := pages.ExecuteTemplate(w, name, d); err != nil {
		s.Log.Error("render page", "page", name, "error", err)
	}
}
