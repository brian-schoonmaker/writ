// Package adminapi is a gateway's operator API: agent tokens, waiting
// approvals, the audit log, the least-privilege report, and the upstream
// credential's status. The writ CLI is its client.
//
// Whoever can use it can mint tokens for any agent, so every request needs
// the admin token, even on loopback: agents often run on the same machine as
// the gateway. It isn't meant for browsers and refuses them, which leaves
// web pages (DNS rebinding included) no way in.
package adminapi

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/brian-schoonmaker/writ/internal/approval"
	"github.com/brian-schoonmaker/writ/internal/audit"
	"github.com/brian-schoonmaker/writ/internal/gateway"
	"github.com/brian-schoonmaker/writ/internal/httpx"
	"github.com/brian-schoonmaker/writ/internal/identity"
	"github.com/brian-schoonmaker/writ/internal/policy"
	"github.com/brian-schoonmaker/writ/internal/privilege"
	"github.com/brian-schoonmaker/writ/internal/upstream"
)

// API is one gateway's admin API. Nil fields leave their endpoints out.
type API struct {
	Token    string // required of every request but /healthz and the JWKS
	Upstream upstream.Upstream
	Audit    *audit.SQLite
	Issuer   *identity.Issuer
	Tools    Tools
	// Approvals are the calls waiting in this gateway's memory.
	Approvals *approval.Store
	// Approvers decides who may approve or deny here. Nil makes approvals
	// read-only: with an approvals site, people decide there, signed in,
	// since this API can't tell who is really asking.
	Approvers approval.ApproverPolicy
	Log       *slog.Logger
}

// Tools are the upstream's tools (*gateway.Gateway).
type Tools interface {
	Tools() []gateway.ToolInfo
	AcceptTool(name, digest, by string) (gateway.ToolInfo, error)
}

// Handler returns the API's routes:
//
//	GET  /healthz                    open
//	GET  /.well-known/jwks.json      open: the public key that verifies tokens
//	POST /tokens                     {"agent", "onBehalfOf", "task", "scopes", "ttl": "15m", "issuedBy"}
//	GET  /tokens[?all=1]             issued tokens (never the token strings)
//	POST /tokens/{id}/revoke
//	GET  /tools                      the upstream's tools, and which are held
//	POST /tools/{name}/accept        {"digest", "by"}
//	GET  /approvals?status=pending
//	GET  /approvals/{id}
//	POST /approvals/{id}/approve     {"approver", "comment"}
//	POST /approvals/{id}/deny        same body
//	GET  /audit/events               see audit.Handler
//	GET  /audit/head, /audit/verify, /audit/public-key
//	GET  /report/privileges?since=14d
//	GET  /credentials                the upstream credential's source, fingerprint, and expiry
func (a *API) Handler() http.Handler {
	private := http.NewServeMux()
	if a.Issuer != nil {
		private.HandleFunc("POST /tokens", a.issueToken)
		private.HandleFunc("GET /tokens", a.listTokens)
		private.HandleFunc("POST /tokens/{id}/revoke", a.revokeToken)
	}
	if a.Tools != nil {
		private.HandleFunc("GET /tools", a.listTools)
		private.HandleFunc("POST /tools/{name}/accept", a.acceptTool)
	}
	if a.Approvals != nil {
		private.HandleFunc("GET /approvals", a.listApprovals)
		private.HandleFunc("GET /approvals/{id}", a.getApproval)
		private.HandleFunc("POST /approvals/{id}/approve", a.resolveApproval(true))
		private.HandleFunc("POST /approvals/{id}/deny", a.resolveApproval(false))
	}
	if a.Audit != nil {
		private.Handle("GET /audit/events", audit.Handler(a.Audit))
		audit.RegisterChain(private, a.Audit)
	} else {
		private.HandleFunc("GET /audit/events", func(w http.ResponseWriter, _ *http.Request) {
			httpx.Error(w, http.StatusNotFound, "audit log disabled (start writ serve with -audit-db)")
		})
	}
	if a.Audit != nil && a.Issuer != nil {
		private.Handle("GET /report/privileges", privilege.Handler(a.Upstream.Name(), a.Audit,
			func(ctx context.Context) ([]identity.Record, error) { return a.Issuer.List(ctx, true) }, time.Now))
	}
	if h, ok := a.Upstream.(*upstream.HTTP); ok {
		if d, ok := h.Credentials.(upstream.Describer); ok {
			private.HandleFunc("GET /credentials", func(w http.ResponseWriter, _ *http.Request) {
				httpx.JSON(w, http.StatusOK, map[string]any{"upstream": a.Upstream.Name(), "credential": d.Status()})
			})
		}
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", httpx.Healthz)
	if a.Issuer != nil {
		mux.HandleFunc("GET /.well-known/jwks.json", a.jwks)
	}
	mux.Handle("/", a.requireToken(private))
	return refuseBrowsers(mux)
}

// refuseBrowsers turns away requests only a browser sends. Browsers set
// these headers themselves, and pages can't remove them.
func refuseBrowsers(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "no-store")
		if r.Header.Get("Origin") != "" || r.Header.Get("Sec-Fetch-Site") != "" {
			httpx.Error(w, http.StatusForbidden, "the admin API isn't for browsers; use the writ CLI, or the approvals site to decide requests")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (a *API) requireToken(next http.Handler) http.Handler {
	want := sha256.Sum256([]byte(a.Token))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tok, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		got := sha256.Sum256([]byte(tok))
		if !ok || a.Token == "" || subtle.ConstantTimeCompare(got[:], want[:]) != 1 {
			w.Header().Set("WWW-Authenticate", `Bearer realm="writ-admin"`)
			httpx.Error(w, http.StatusUnauthorized, "the admin API needs the gateway's admin token: set $"+TokenEnv+", or -admin-token-file to the file writ serve logged at startup")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// --- tokens ---

func (a *API) issueToken(w http.ResponseWriter, r *http.Request) {
	var body struct {
		identity.Grant
		TTL string `json:"ttl"`
	}
	if !readJSON(w, r, &body) {
		return
	}
	g := body.Grant
	if body.TTL != "" {
		d, err := time.ParseDuration(body.TTL)
		if err != nil {
			httpx.Error(w, http.StatusBadRequest, "ttl must be a duration like 15m")
			return
		}
		g.TTL = d
	}
	tok, rec, err := a.Issuer.Issue(r.Context(), g)
	if err != nil {
		httpx.Error(w, http.StatusBadRequest, err.Error())
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"token": tok, "record": rec})
}

func (a *API) listTokens(w http.ResponseWriter, r *http.Request) {
	recs, err := a.Issuer.List(r.Context(), r.URL.Query().Get("all") != "")
	if err != nil {
		httpx.Error(w, http.StatusInternalServerError, err.Error())
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"tokens": recs})
}

func (a *API) revokeToken(w http.ResponseWriter, r *http.Request) {
	rec, err := a.Issuer.Revoke(r.Context(), r.PathValue("id"))
	switch {
	case errors.Is(err, identity.ErrNotFound):
		httpx.Error(w, http.StatusNotFound, err.Error())
	case err != nil:
		httpx.Error(w, http.StatusInternalServerError, err.Error())
	default:
		httpx.JSON(w, http.StatusOK, rec)
	}
}

func (a *API) jwks(w http.ResponseWriter, _ *http.Request) {
	httpx.JSON(w, http.StatusOK, map[string]any{"keys": []map[string]string{{
		"kty": "OKP", "crv": "Ed25519", "alg": "EdDSA", "use": "sig",
		"kid": a.Issuer.Audience(), "x": base64.RawURLEncoding.EncodeToString(a.Issuer.PublicKey()),
	}}})
}

// --- tools ---

func (a *API) listTools(w http.ResponseWriter, _ *http.Request) {
	httpx.JSON(w, http.StatusOK, map[string]any{"upstream": a.Upstream.Name(), "tools": a.Tools.Tools()})
}

// acceptTool takes the digest of the definition the operator saw, so that a
// server can't swap it between the look and the decision. Like issuedBy on a
// token, the operator's name is claimed.
func (a *API) acceptTool(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Digest string `json:"digest"`
		By     string `json:"by"`
	}
	if !readJSON(w, r, &body) {
		return
	}
	t, err := a.Tools.AcceptTool(r.PathValue("name"), body.Digest, body.By)
	switch {
	case err == nil:
		httpx.JSON(w, http.StatusOK, t)
	case errors.Is(err, gateway.ErrNoSuchTool):
		httpx.Error(w, http.StatusNotFound, err.Error())
	case errors.Is(err, gateway.ErrNotHeld), errors.Is(err, gateway.ErrUnusable), errors.Is(err, gateway.ErrToolChanged):
		httpx.Error(w, http.StatusConflict, err.Error())
	default:
		httpx.Error(w, http.StatusInternalServerError, err.Error())
	}
}

// --- approvals ---

func (a *API) listApprovals(w http.ResponseWriter, r *http.Request) {
	httpx.JSON(w, http.StatusOK, map[string]any{"approvals": a.Approvals.List(approval.Status(r.URL.Query().Get("status")))})
}

func (a *API) getApproval(w http.ResponseWriter, r *http.Request) {
	req, err := a.Approvals.Get(r.PathValue("id"))
	if err != nil {
		approvalError(w, err)
		return
	}
	httpx.JSON(w, http.StatusOK, req)
}

func (a *API) resolveApproval(approve bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if a.Approvers == nil {
			httpx.Error(w, http.StatusForbidden, "decide this request on the gateway's approvals site, where approvers sign in")
			return
		}
		var body struct {
			Approver string `json:"approver"`
			Comment  string `json:"comment"`
		}
		if !readJSON(w, r, &body) {
			return
		}
		who := strings.ToLower(strings.TrimSpace(body.Approver))
		if who == "" {
			approvalError(w, approval.ErrNoApprover)
			return
		}
		req, err := a.Approvals.Get(r.PathValue("id"))
		if err != nil {
			approvalError(w, err)
			return
		}
		// The name is only claimed, but the approver list and the two-person
		// rule still apply to it.
		reasons, err := approval.Refusal(r.Context(), a.Approvers, policy.Approver{Email: who}, req)
		if err != nil {
			a.Log.Error("approver policy failed; refusing", "approval", req.ID, "error", err)
		}
		if len(reasons) > 0 {
			httpx.Error(w, http.StatusForbidden, strings.Join(reasons, "; "))
			return
		}
		req, err = a.Approvals.ResolveVia(req.ID, approve, who, body.Comment, approval.ViaAdmin)
		if err != nil {
			approvalError(w, err)
			return
		}
		a.Log.Info("approval resolved", "approval", req.ID, "status", req.Status, "approver", req.Approver, "via", req.Via)
		httpx.JSON(w, http.StatusOK, req)
	}
}

func approvalError(w http.ResponseWriter, err error) {
	status := http.StatusInternalServerError
	switch {
	case errors.Is(err, approval.ErrNotFound):
		status = http.StatusNotFound
	case errors.Is(err, approval.ErrAlreadyResolved):
		status = http.StatusConflict
	case errors.Is(err, approval.ErrNoApprover):
		status = http.StatusBadRequest
	}
	httpx.Error(w, status, err.Error())
}

func readJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(v); err != nil {
		httpx.Error(w, http.StatusBadRequest, "body must be JSON")
		return false
	}
	return true
}
