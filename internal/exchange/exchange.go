// Package exchange implements OAuth 2.0 Token Exchange (RFC 8693) for
// workloads: an agent running in Kubernetes trades its ServiceAccount token
// for a short-lived Writ token, so it never stores a secret.
//
//	POST /token
//	Content-Type: application/x-www-form-urlencoded
//
//	grant_type=urn:ietf:params:oauth:grant-type:token-exchange
//	&subject_token=<projected ServiceAccount JWT>
//	&subject_token_type=urn:ietf:params:oauth:token-type:jwt
//	&scope=render:read            (optional; must be within the grant)
package exchange

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/brian-schoonmaker/writ/internal/httpx"
	"github.com/brian-schoonmaker/writ/internal/identity"
	"github.com/brian-schoonmaker/writ/internal/k8sauth"
)

// RFC 8693 identifiers.
const (
	GrantType    = "urn:ietf:params:oauth:grant-type:token-exchange"
	TokenTypeJWT = "urn:ietf:params:oauth:token-type:jwt" //nolint:gosec // an RFC 8693 identifier, not a credential
)

// Grant allows one ServiceAccount to obtain tokens with Scopes. OnBehalfOf is
// the person its agent acts for, who can't approve the agent's calls. Without
// one, nobody can.
type Grant struct {
	Namespace      string   `json:"namespace"`
	ServiceAccount string   `json:"serviceAccount"`
	OnBehalfOf     string   `json:"onBehalfOf,omitempty"`
	Scopes         []string `json:"scopes"`
}

// LoadGrants reads grants from a JSON file (written by the controller).
func LoadGrants(path string) ([]Grant, error) {
	b, err := os.ReadFile(path) //nolint:gosec // operator-supplied path
	if err != nil {
		return nil, fmt.Errorf("token exchange grants: %w", err)
	}
	var g []Grant
	if err := json.Unmarshal(b, &g); err != nil {
		return nil, fmt.Errorf("token exchange grants %s: %w", path, err)
	}
	return g, nil
}

// SubjectVerifier checks a subject token (k8sauth.Verifier in a cluster).
type SubjectVerifier interface {
	Verify(ctx context.Context, token string) (k8sauth.Subject, error)
}

// Handler serves the token endpoint.
type Handler struct {
	Issuer   *identity.Issuer
	Verifier SubjectVerifier
	Grants   []Grant
	Log      *slog.Logger
	Now      func() time.Time
}

func (h *Handler) now() time.Time {
	if h.Now != nil {
		return h.Now()
	}
	return time.Now()
}

// ServeHTTP implements http.Handler.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		oauthError(w, http.StatusMethodNotAllowed, "invalid_request", "use POST")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if err := r.ParseForm(); err != nil {
		oauthError(w, http.StatusBadRequest, "invalid_request", "body must be application/x-www-form-urlencoded")
		return
	}
	if r.PostForm.Get("grant_type") != GrantType {
		oauthError(w, http.StatusBadRequest, "unsupported_grant_type", "grant_type must be "+GrantType)
		return
	}
	subjectToken := r.PostForm.Get("subject_token")
	if subjectToken == "" || r.PostForm.Get("subject_token_type") != TokenTypeJWT {
		oauthError(w, http.StatusBadRequest, "invalid_request", "subject_token and subject_token_type="+TokenTypeJWT+" are required")
		return
	}

	sub, err := h.Verifier.Verify(r.Context(), subjectToken)
	if err != nil {
		h.Log.Info("token exchange rejected", "reason", err)
		oauthError(w, http.StatusBadRequest, "invalid_grant", "the subject token is not a valid service account token for this gateway")
		return
	}
	i := slices.IndexFunc(h.Grants, func(g Grant) bool {
		return g.Namespace == sub.Namespace && g.ServiceAccount == sub.ServiceAccount
	})
	if i < 0 {
		h.Log.Info("token exchange denied: no grant", "namespace", sub.Namespace, "serviceAccount", sub.ServiceAccount)
		oauthError(w, http.StatusBadRequest, "unauthorized_client",
			fmt.Sprintf("service account %s/%s has no grant on this gateway", sub.Namespace, sub.ServiceAccount))
		return
	}
	scopes := h.Grants[i].Scopes
	if req := strings.Fields(r.PostForm.Get("scope")); len(req) > 0 {
		for _, s := range req {
			if !Covers(scopes, s) {
				oauthError(w, http.StatusBadRequest, "invalid_scope", fmt.Sprintf("scope %q is not granted (granted: %s)", s, strings.Join(scopes, " ")))
				return
			}
		}
		scopes = req
	}

	// Never outlive the credential that was exchanged.
	ttl := min(identity.DefaultTTL, sub.Expires.Sub(h.now()))
	if ttl < time.Minute {
		oauthError(w, http.StatusBadRequest, "invalid_grant", "the subject token expires in less than a minute")
		return
	}
	task := "service account " + sub.Namespace + "/" + sub.ServiceAccount
	if sub.Pod != "" {
		task = "pod " + sub.Namespace + "/" + sub.Pod
	}
	tok, rec, err := h.Issuer.Issue(r.Context(), identity.Grant{
		Agent: sub.ServiceAccount + "@" + sub.Namespace, OnBehalfOf: h.Grants[i].OnBehalfOf, Task: task, Scopes: scopes, TTL: ttl, IssuedBy: "token-exchange",
	})
	if err != nil {
		oauthError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	h.Log.Info("token exchanged", "agent", rec.Agent, "on_behalf_of", rec.OnBehalfOf, "token", rec.ID, "scopes", strings.Join(scopes, " "), "task", task)

	w.Header().Set("Cache-Control", "no-store")
	httpx.JSON(w, http.StatusOK, map[string]any{
		"access_token":      tok,
		"issued_token_type": TokenTypeJWT,
		"token_type":        "Bearer",
		"expires_in":        int(time.Until(rec.Expires).Seconds()),
		"scope":             strings.Join(scopes, " "),
	})
}

var levels = map[string]int{"read": 1, "write": 2, "destructive": 3, "*": 3}

// Covers reports whether granted scopes include requested, using the same
// hierarchy as policy: <upstream>:destructive ⊇ :write ⊇ :read, and
// <upstream>:* or * include everything.
func Covers(granted []string, requested string) bool {
	ru, rc, ok := strings.Cut(requested, ":")
	if !ok {
		return slices.Contains(granted, requested) // only "*" itself
	}
	need, known := levels[rc]
	if !known {
		return false
	}
	for _, g := range granted {
		if g == "*" {
			return true
		}
		gu, gc, ok := strings.Cut(g, ":")
		if ok && gu == ru && levels[gc] >= need {
			return true
		}
	}
	return false
}

func oauthError(w http.ResponseWriter, status int, code, desc string) {
	w.Header().Set("Cache-Control", "no-store")
	httpx.JSON(w, status, map[string]string{"error": code, "error_description": desc})
}
