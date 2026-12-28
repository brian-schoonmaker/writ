// Package upstream connects Writ to the MCP servers it protects.
//
// An Upstream only knows how to open a client session. Everything the gateway
// layers on top (policy, approval, audit) works the same for every upstream,
// which is what makes adapters swappable. See docs/adr/0002-adapter-seam.md.
package upstream

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"slices"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/brian-schoonmaker/writ/internal/telemetry"
	"github.com/brian-schoonmaker/writ/internal/version"
)

// Upstream opens client sessions to one MCP server.
type Upstream interface {
	// Name identifies the upstream in logs, errors, and (later) policy.
	Name() string
	// Connect opens a new, initialized client session. Errors are not
	// prefixed with the upstream's name; callers add that context.
	Connect(ctx context.Context) (*mcp.ClientSession, error)
}

// clientImpl is how Writ identifies itself to upstream servers.
var clientImpl = &mcp.Implementation{Name: "writ", Version: version.String()}

// Command is an upstream reached by spawning a process and speaking MCP over
// its stdio. Each Connect starts a fresh process.
type Command struct {
	ID   string
	Argv []string
	// PassEnv names variables of the gateway's environment that the process
	// gets too. Without it, the process only gets the ones in baseEnv: the
	// gateway's environment holds secrets that aren't the upstream's.
	PassEnv []string
}

// NewCommand parses a space-separated command line, e.g. "./bin/writ-dev fake".
// Every variable named in passEnv must be set.
func NewCommand(id, cmdLine string, passEnv []string) (*Command, error) {
	argv := strings.Fields(cmdLine)
	if len(argv) == 0 {
		return nil, errors.New("upstream command is empty")
	}
	for _, name := range passEnv {
		if _, ok := os.LookupEnv(name); !ok {
			return nil, fmt.Errorf("environment variable %s, to pass to the upstream command, is not set", name)
		}
	}
	return &Command{ID: id, Argv: argv, PassEnv: passEnv}, nil
}

// baseEnv is what every upstream process gets: enough to find programs, a
// home, and a locale. None of them hold secrets.
var baseEnv = []string{"PATH", "HOME", "USER", "LOGNAME", "SHELL", "TERM", "TMPDIR", "TZ", "LANG"}

// environ is the process's whole environment.
func (c *Command) environ() []string {
	env := []string{} // not nil, which exec.Cmd takes as "inherit everything"
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		if slices.Contains(baseEnv, name) || strings.HasPrefix(name, "LC_") || slices.Contains(c.PassEnv, name) {
			env = append(env, kv)
		}
	}
	return env
}

// Name implements Upstream.
func (c *Command) Name() string { return c.ID }

// Connect implements Upstream.
func (c *Command) Connect(ctx context.Context) (*mcp.ClientSession, error) {
	cmd := exec.Command(c.Argv[0], c.Argv[1:]...) //nolint:gosec // operator-configured upstream command
	cmd.Stderr = os.Stderr
	cmd.Env = c.environ()
	return mcp.NewClient(clientImpl, nil).Connect(ctx, &mcp.CommandTransport{Command: cmd}, nil)
}

// CredentialSource supplies the secret the gateway presents to an upstream.
// Agents never see it. Token is called per request, so a source can rotate
// credentials without reconnecting (see FileToken and OAuthToken).
type CredentialSource interface {
	Token(ctx context.Context) (string, error)
}

// ErrUnauthorized means the upstream rejected the gateway's credentials
// (HTTP 401 or 403). Retrying with the same credentials won't help.
var ErrUnauthorized = errors.New("upstream rejected the gateway's credentials")

// ErrRedirected means the upstream answered with a redirect to another origin.
// Following it would hand that origin the agent's arguments and the gateway's
// credential, which is added to every request.
var ErrRedirected = errors.New("the server redirects to another address; use that one if you trust it")

// sameOrigin follows redirects within the upstream (e.g. /mcp to /mcp/) only.
func sameOrigin(req *http.Request, via []*http.Request) error {
	from := via[0].URL
	if req.URL.Scheme != from.Scheme || !strings.EqualFold(req.URL.Host, from.Host) {
		return ErrRedirected
	}
	if len(via) >= 10 {
		return errors.New("too many redirects")
	}
	return nil
}

// EnvToken reads a bearer token from an environment variable.
type EnvToken struct{ Var string }

// Token implements CredentialSource.
func (e EnvToken) Token(context.Context) (string, error) {
	v := os.Getenv(e.Var)
	if v == "" {
		return "", fmt.Errorf("environment variable %s is not set", e.Var)
	}
	return v, nil
}

// HTTP is an upstream reached over MCP streamable HTTP.
type HTTP struct {
	ID       string
	Endpoint string
	// Credentials, if set, is sent as "Authorization: Bearer <token>" on
	// every request to the upstream.
	Credentials CredentialSource
	// Client is optional; defaults to http.DefaultClient. Redirects to another
	// origin aren't followed, whatever it says.
	Client *http.Client
}

// Name implements Upstream.
func (h *HTTP) Name() string { return h.ID }

// Connect implements Upstream.
func (h *HTTP) Connect(ctx context.Context) (*mcp.ClientSession, error) {
	t := &mcp.StreamableClientTransport{
		Endpoint:   h.Endpoint,
		HTTPClient: h.httpClient(),
		// The gateway doesn't consume server-initiated messages yet, and a
		// standing SSE stream turns an upstream restart into a noisy failure.
		DisableStandaloneSSE: true,
	}
	return mcp.NewClient(clientImpl, nil).Connect(ctx, t, nil)
}

func (h *HTTP) httpClient() *http.Client {
	base := h.Client
	if base == nil {
		base = http.DefaultClient
	}
	next := base.Transport
	if next == nil {
		next = http.DefaultTransport
	}
	if h.Credentials != nil {
		next = bearer{creds: h.Credentials, next: next}
	}
	c := *base
	c.CheckRedirect = sameOrigin
	// Outermost, so a credential retry stays inside one traced request and
	// the upstream receives the traceparent header.
	c.Transport = telemetry.Transport(next)
	return &c
}

// bearer injects the upstream credential into each request.
type bearer struct {
	creds CredentialSource
	next  http.RoundTripper
}

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	tok, err := b.creds.Token(r.Context())
	if err != nil {
		return nil, fmt.Errorf("upstream credentials: %w", err)
	}
	resp, err := b.send(r, tok)
	if err != nil {
		return nil, err
	}
	if !rejected(resp) {
		return resp, nil
	}
	// The credential was rotated or revoked under us: drop it, get a fresh
	// one, and retry once, so the agent never sees the rotation.
	ref, ok := b.creds.(Refresher)
	if ok && (r.Body == nil || r.GetBody != nil) {
		ref.Invalidate(tok)
		if fresh, err := b.creds.Token(r.Context()); err == nil && fresh != tok {
			_ = resp.Body.Close()
			if resp, err = b.send(r, fresh); err != nil {
				return nil, err
			}
			if !rejected(resp) {
				return resp, nil
			}
		}
	}
	_ = resp.Body.Close()
	return nil, fmt.Errorf("%w (HTTP %d)", ErrUnauthorized, resp.StatusCode)
}

func (b bearer) send(r *http.Request, tok string) (*http.Response, error) {
	c := r.Clone(r.Context())
	if r.GetBody != nil {
		body, err := r.GetBody()
		if err != nil {
			return nil, err
		}
		c.Body = body
	}
	c.Header.Set("Authorization", "Bearer "+tok)
	return b.next.RoundTrip(c)
}

func rejected(resp *http.Response) bool {
	return resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden
}

// Cause says why a call failed, in words that are safe to store and to show
// an agent. The error itself may quote the upstream, or its URL, whose query
// can hold an API key.
func Cause(err error) string {
	var netErr *net.OpError
	var urlErr *url.Error
	var rpcErr *jsonrpc.Error
	switch {
	case errors.Is(err, ErrUnauthorized):
		return ErrUnauthorized.Error()
	case errors.Is(err, ErrRedirected):
		return ErrRedirected.Error()
	case errors.As(err, &netErr):
		return netErr.Error() // e.g. dial tcp 127.0.0.1:80: connect: connection refused
	case errors.Is(err, mcp.ErrSessionMissing):
		return "the upstream ended the session"
	case errors.Is(err, mcp.ErrConnectionClosed):
		return "the connection closed"
	case errors.Is(err, context.DeadlineExceeded):
		return "timed out"
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.As(err, &urlErr):
		return "the connection failed"
	case errors.As(err, &rpcErr):
		return fmt.Sprintf("JSON-RPC error %d", rpcErr.Code)
	}
	return "the request failed"
}

// Text is a tool result's first text content, or "".
func Text(res *mcp.CallToolResult) string {
	for _, c := range res.Content {
		if t, ok := c.(*mcp.TextContent); ok {
			return t.Text
		}
	}
	return ""
}
