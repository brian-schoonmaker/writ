package identity

import (
	"context"
	"errors"
	"net/http"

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
