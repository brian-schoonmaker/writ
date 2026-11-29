package identity

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"mime"
	"net/http"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"
)

// Keys under auth.TokenInfo.Extra where the verified identity travels to
// the gateway, policy, and audit log.
const (
	ExtraAgent      = "agent"
	ExtraOnBehalfOf = "on_behalf_of"
	ExtraTask       = "task"
	ExtraTokenID    = "token_id"
)

// CSRFHeader must accompany token-issuing and revoking requests (same
// reasoning as approvals: a cross-site page can't send it).
const CSRFHeader = "X-Writ-Admin"

// Middleware authenticates agent requests. A request with a bearer token
// must carry a valid one (else 401). A request without one passes through
// as anonymous; policy decides what anonymous callers may do. The session is
// bound to the identity, so a session can't be reused by another caller.
func (i *Issuer) Middleware(next http.Handler) http.Handler {
	verify := auth.RequireBearerToken(func(_ context.Context, tok string, _ *http.Request) (*auth.TokenInfo, error) {
		id, exp, err := i.Verify(tok)
		if err != nil {
			return nil, errors.Join(auth.ErrInvalidToken, err)
		}
		return &auth.TokenInfo{
			UserID:     id.OnBehalfOf + "/" + id.Agent,
			Scopes:     id.Scopes,
			Expiration: exp,
			Extra: map[string]any{
				ExtraAgent: id.Agent, ExtraOnBehalfOf: id.OnBehalfOf,
				ExtraTask: id.Task, ExtraTokenID: id.TokenID,
			},
		}, nil
	}, nil)(next)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "" {
			next.ServeHTTP(w, r)
			return
		}
		verify.ServeHTTP(&challengeWriter{ResponseWriter: w, realm: i.audience}, r)
	})
}

// challengeWriter adds the RFC 6750 WWW-Authenticate challenge to a 401 that
// lacks one, so clients learn a (valid) bearer token is required.
type challengeWriter struct {
	http.ResponseWriter
	realm string
}

func (c *challengeWriter) WriteHeader(code int) {
	if code == http.StatusUnauthorized && c.Header().Get("WWW-Authenticate") == "" {
		c.Header().Set("WWW-Authenticate", `Bearer realm="`+c.realm+`", error="invalid_token"`)
	}
	c.ResponseWriter.WriteHeader(code)
}

// Flush and Unwrap keep streaming (SSE) working through the wrapper.
func (c *challengeWriter) Flush() {
	if f, ok := c.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (c *challengeWriter) Unwrap() http.ResponseWriter { return c.ResponseWriter }

// FromTokenInfo reads the identity Middleware attached, if any.
func FromTokenInfo(ti *auth.TokenInfo) (Identity, bool) {
	if ti == nil || ti.Extra == nil {
		return Identity{}, false
	}
	agent, _ := ti.Extra[ExtraAgent].(string)
	if agent == "" {
		return Identity{}, false
	}
	id := Identity{Agent: agent, Scopes: ti.Scopes}
	id.OnBehalfOf, _ = ti.Extra[ExtraOnBehalfOf].(string)
	id.Task, _ = ti.Extra[ExtraTask].(string)
	id.TokenID, _ = ti.Extra[ExtraTokenID].(string)
	return id, true
}

// Register adds token administration to an admin mux:
//
//	POST /tokens                {"agent", "onBehalfOf", "task", "scopes", "ttl": "15m", "issuedBy"}
//	GET  /tokens[?all=1]        issued tokens (never the token strings)
//	POST /tokens/{id}/revoke
//	GET  /.well-known/jwks.json verification key
func (i *Issuer) Register(mux *http.ServeMux) {
	mux.HandleFunc("POST /tokens", i.adminOnly(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Grant
			TTL string `json:"ttl"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&body); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "body must be JSON"})
			return
		}
		g := body.Grant
		if body.TTL != "" {
			d, err := time.ParseDuration(body.TTL)
			if err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "ttl must be a duration like 15m"})
				return
			}
			g.TTL = d
		}
		tok, rec, err := i.Issue(r.Context(), g)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"token": tok, "record": rec})
	}))
	mux.HandleFunc("GET /tokens", func(w http.ResponseWriter, r *http.Request) {
		recs, err := i.List(r.Context(), r.URL.Query().Get("all") != "")
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"tokens": recs})
	})
	mux.HandleFunc("POST /tokens/{id}/revoke", i.adminOnly(func(w http.ResponseWriter, r *http.Request) {
		rec, err := i.Revoke(r.Context(), r.PathValue("id"))
		if errors.Is(err, ErrNotFound) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
			return
		}
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, rec)
	}))
	mux.HandleFunc("GET /.well-known/jwks.json", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"keys": []map[string]string{{
			"kty": "OKP", "crv": "Ed25519", "alg": "EdDSA", "use": "sig",
			"kid": i.audience, "x": base64.RawURLEncoding.EncodeToString(i.PublicKey()),
		}}})
	})
}

func (i *Issuer) adminOnly(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if mt != "application/json" || strings.TrimSpace(r.Header.Get(CSRFHeader)) == "" {
			http.Error(w, "requires Content-Type: application/json and the "+CSRFHeader+" header", http.StatusForbidden)
			return
		}
		h(w, r)
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
