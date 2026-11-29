// Package gateway is the core of Writ: an MCP server that mirrors an
// upstream's tools and forwards calls to it.
//
// Slice 1 forwards everything unchanged. Later slices insert policy,
// approval, audit, and credential handling into Gateway.call without the
// upstream knowing.
package gateway

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"sync"
	"syscall"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/brian-schoonmaker/writ/internal/audit"
	"github.com/brian-schoonmaker/writ/internal/upstream"
)

// Version is reported to downstream clients during initialization.
const Version = "0.1.0"

// Gateway mirrors one upstream's tools and forwards calls to it.
type Gateway struct {
	up     upstream.Upstream
	log    *slog.Logger
	server *mcp.Server

	mu      sync.Mutex
	session *mcp.ClientSession // nil until connected, and after a failure
	tools   map[string]bool    // names currently registered on server
}

// New returns a gateway for up. Call Sync (or WaitReady) before serving.
func New(up upstream.Upstream, log *slog.Logger) *Gateway {
	return &Gateway{
		up:     up,
		log:    log.With("upstream", up.Name()),
		server: mcp.NewServer(&mcp.Implementation{Name: "writ", Version: Version}, nil),
		tools:  map[string]bool{},
	}
}

// EnableAudit records every tool call to l. Call it before serving.
func (g *Gateway) EnableAudit(l audit.Log) {
	g.server.AddReceivingMiddleware(audit.Middleware(l, g.up.Name(), g.log))
}

// Server is the MCP server agents connect to.
func (g *Gateway) Server() *mcp.Server { return g.server }

// Close releases the upstream session.
func (g *Gateway) Close() error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.session == nil {
		return nil
	}
	err := g.session.Close()
	g.session = nil
	return err
}

// WaitReady retries Sync with backoff until it succeeds or ctx ends, so the
// gateway can start before its upstream does.
func (g *Gateway) WaitReady(ctx context.Context) error {
	delay := 250 * time.Millisecond
	for {
		err := g.Sync(ctx)
		if err == nil {
			return nil
		}
		if errors.Is(err, upstream.ErrUnauthorized) {
			return fmt.Errorf("upstream %s: %w; check the configured API key", g.up.Name(), err)
		}
		g.log.Warn("upstream not ready; retrying", "error", err, "in", delay)
		select {
		case <-ctx.Done():
			return fmt.Errorf("waiting for upstream: %w", err)
		case <-time.After(delay):
		}
		delay = min(delay*2, 5*time.Second)
	}
}

// Sync connects to the upstream if needed and makes the gateway's tool list
// match the upstream's.
func (g *Gateway) Sync(ctx context.Context) error {
	cs, err := g.ensureSession(ctx)
	if err != nil {
		return err
	}
	return g.syncTools(ctx, cs)
}

func (g *Gateway) ensureSession(ctx context.Context) (*mcp.ClientSession, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.session != nil {
		return g.session, nil
	}
	cs, err := g.up.Connect(ctx)
	if err != nil {
		return nil, err
	}
	g.session = cs
	g.log.Info("connected to upstream")
	return cs, nil
}

// dropSession forgets cs so the next call reconnects. It is a no-op if another
// goroutine already replaced the session.
func (g *Gateway) dropSession(cs *mcp.ClientSession) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.session == cs {
		_ = cs.Close()
		g.session = nil
	}
}

func (g *Gateway) syncTools(ctx context.Context, cs *mcp.ClientSession) error {
	var upstreamTools []*mcp.Tool
	for t, err := range cs.Tools(ctx, nil) {
		if err != nil {
			g.dropSession(cs)
			return fmt.Errorf("list upstream tools: %w", err)
		}
		upstreamTools = append(upstreamTools, t)
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	seen := make(map[string]bool, len(upstreamTools))
	for _, t := range upstreamTools {
		seen[t.Name] = true
		g.server.AddTool(t, g.handler(t.Name))
	}
	var removed []string
	for name := range g.tools {
		if !seen[name] {
			removed = append(removed, name)
		}
	}
	if len(removed) > 0 {
		g.server.RemoveTools(removed...)
	}
	g.tools = seen
	g.log.Info("synced tools", "count", len(seen), "removed", len(removed))
	return nil
}

func (g *Gateway) handler(name string) mcp.ToolHandler {
	return func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return g.call(ctx, name, req.Params.Arguments)
	}
}

// call forwards one tool call. Upstream results, including tool errors
// (IsError), pass through unchanged; upstream protocol errors are returned as
// protocol errors.
func (g *Gateway) call(ctx context.Context, name string, args any) (*mcp.CallToolResult, error) {
	params := &mcp.CallToolParams{Name: name, Arguments: args}
	start := time.Now()

	res, err := g.forward(ctx, params)
	if err != nil && notDelivered(err) {
		// The upstream never saw the request (it restarted, or isn't up), so
		// retrying on a fresh session cannot run the tool twice.
		g.log.Info("upstream session lost; reconnecting", "tool", name, "error", err)
		res, err = g.forward(ctx, params)
	}

	switch {
	case err != nil && errors.Is(err, upstream.ErrUnauthorized):
		g.log.Warn("upstream rejected credentials", "tool", name, "error", err)
		audit.SetOutcome(ctx, audit.Unauthorized, err.Error())
		return toolError(fmt.Sprintf("writ: upstream %q rejected the gateway's credentials; "+
			"an operator needs to fix the configured API key", g.up.Name())), nil
	case err != nil && isTransportError(err):
		g.log.Warn("upstream unavailable", "tool", name, "error", err)
		audit.SetOutcome(ctx, audit.Unavailable, err.Error())
		return unavailable(g.up.Name(), err), nil
	case err != nil:
		g.log.Info("upstream returned protocol error", "tool", name, "error", err)
		return nil, err
	default:
		g.log.Debug("forwarded", "tool", name, "is_error", res.IsError, "duration", time.Since(start))
		return res, nil
	}
}

func (g *Gateway) forward(ctx context.Context, params *mcp.CallToolParams) (*mcp.CallToolResult, error) {
	cs, err := g.ensureSession(ctx)
	if err != nil {
		return nil, err
	}
	res, err := cs.CallTool(ctx, params)
	if err != nil && isTransportError(err) {
		g.dropSession(cs)
	}
	return res, err
}

// unavailable reports a gateway-side failure as a tool error, so the agent
// (and the human behind it) can see what happened and try again later.
func unavailable(upstreamName string, err error) *mcp.CallToolResult {
	return toolError(fmt.Sprintf("writ: upstream %q is unavailable: %v", upstreamName, err))
}

func toolError(msg string) *mcp.CallToolResult {
	return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: msg}}}
}

// notDelivered reports errors that guarantee the upstream did not execute the
// request, which makes a single retry safe.
func notDelivered(err error) bool {
	var dnsErr *net.DNSError
	return errors.Is(err, mcp.ErrSessionMissing) ||
		errors.Is(err, syscall.ECONNREFUSED) ||
		errors.As(err, &dnsErr)
}

// isTransportError reports errors that mean the session is unusable, as
// opposed to a JSON-RPC error returned by a healthy upstream.
func isTransportError(err error) bool {
	return notDelivered(err) || errors.Is(err, mcp.ErrConnectionClosed)
}
