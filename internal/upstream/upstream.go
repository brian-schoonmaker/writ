// Package upstream connects Writ to the MCP servers it protects.
//
// An Upstream only knows how to open a client session. Everything the gateway
// layers on top (policy, approval, audit) works the same for every upstream,
// which is what makes adapters swappable. See docs/adr/0002-adapter-seam.md.
package upstream

import (
	"context"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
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
var clientImpl = &mcp.Implementation{Name: "writ", Version: "0.1.0"}

// Command is an upstream reached by spawning a process and speaking MCP over
// its stdio. Each Connect starts a fresh process.
type Command struct {
	ID   string
	Argv []string
}

// NewCommand parses a space-separated command line, e.g. "./bin/fakemcp".
func NewCommand(id, cmdLine string) (*Command, error) {
	argv := strings.Fields(cmdLine)
	if len(argv) == 0 {
		return nil, errors.New("upstream command is empty")
	}
	return &Command{ID: id, Argv: argv}, nil
}

// Name implements Upstream.
func (c *Command) Name() string { return c.ID }

// Connect implements Upstream.
func (c *Command) Connect(ctx context.Context) (*mcp.ClientSession, error) {
	cmd := exec.Command(c.Argv[0], c.Argv[1:]...) //nolint:gosec // operator-configured upstream command
	cmd.Stderr = os.Stderr
	return mcp.NewClient(clientImpl, nil).Connect(ctx, &mcp.CommandTransport{Command: cmd}, nil)
}

// HTTP is an upstream reached over MCP streamable HTTP.
type HTTP struct {
	ID       string
	Endpoint string
	// Client is optional; credential injection (slice 2) plugs in here.
	Client *http.Client
}

// Name implements Upstream.
func (h *HTTP) Name() string { return h.ID }

// Connect implements Upstream.
func (h *HTTP) Connect(ctx context.Context) (*mcp.ClientSession, error) {
	t := &mcp.StreamableClientTransport{
		Endpoint:   h.Endpoint,
		HTTPClient: h.Client,
		// The gateway doesn't consume server-initiated messages yet, and a
		// standing SSE stream turns an upstream restart into a noisy failure.
		DisableStandaloneSSE: true,
	}
	return mcp.NewClient(clientImpl, nil).Connect(ctx, t, nil)
}
