package gateway

import (
	"net/http"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/brian-schoonmaker/writ/internal/identity"
)

// sessionTimeout closes sessions their agent left behind. A call that's waiting
// for a person keeps its session open.
const sessionTimeout = time.Hour

// HTTPHandler serves the gateway as streamable HTTP MCP. With an issuer,
// bearer tokens are verified (and sessions bound to them); without one, any
// request carrying a token is refused, since nothing could verify it. Call it
// before serving.
// writ serve and the scenario lab both use it, so they share one request
// path.
func (g *Gateway) HTTPHandler(issuer *identity.Issuer) http.Handler {
	// JSONResponse keeps responses readable with curl (no SSE framing).
	var h http.Handler = mcp.NewStreamableHTTPHandler(
		func(*http.Request) *mcp.Server { return g.server },
		&mcp.StreamableHTTPOptions{JSONResponse: true, SessionTimeout: sessionTimeout},
	)
	if issuer != nil {
		g.tokens = issuer
		return issuer.Middleware(h)
	}
	return rejectTokens(h)
}

func rejectTokens(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token"`)
			http.Error(w, "this gateway does not issue or accept agent tokens (start writ serve with -identity-dir)", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}
