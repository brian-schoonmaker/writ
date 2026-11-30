// Package gateway is the core of Writ: an MCP server that mirrors an
// upstream's tools and forwards calls to it.
//
// Slice 1 forwards everything unchanged. Later slices insert policy,
// approval, audit, and credential handling into Gateway.call without the
// upstream knowing.
package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/brian-schoonmaker/writ/internal/approval"
	"github.com/brian-schoonmaker/writ/internal/audit"
	"github.com/brian-schoonmaker/writ/internal/identity"
	"github.com/brian-schoonmaker/writ/internal/policy"
	"github.com/brian-schoonmaker/writ/internal/telemetry"
	"github.com/brian-schoonmaker/writ/internal/upstream"
)

// Version is reported to downstream clients during initialization.
const Version = "0.1.0"

// Gateway mirrors one upstream's tools and forwards calls to it.
type Gateway struct {
	up       upstream.Upstream
	log      *slog.Logger
	server   *mcp.Server
	profile  policy.Profile
	resolver policy.Resolver // nil: calls carry no resources
	engine   policy.Engine   // nil: no policy, every call is forwarded
	// approvals holds calls awaiting a human; nil means approvals are
	// unavailable and calls that need one are denied.
	approvals       approval.Queue
	approvalDefault time.Duration // when the policy names no timeout
	approvalMax     time.Duration // cap on any timeout

	mu      sync.Mutex
	session *mcp.ClientSession      // nil until connected, and after a failure
	tools   map[string]policy.Class // tools registered on server, by class
}

// New returns a gateway for up. Call Sync (or WaitReady) before serving.
func New(up upstream.Upstream, log *slog.Logger) *Gateway {
	return &Gateway{
		up:      up,
		log:     log.With("upstream", up.Name()),
		server:  mcp.NewServer(&mcp.Implementation{Name: "writ", Version: Version}, nil),
		profile: policy.AnnotationProfile{},
		tools:   map[string]policy.Class{},
	}
}

// SetProfile sets how the upstream's tools are classified. The default reads
// MCP annotations. Call it before Sync.
func (g *Gateway) SetProfile(p policy.Profile) { g.profile = p }

// SetResolver sets how the resources a call acts on are found and described
// for policy. Call it before serving.
func (g *Gateway) SetResolver(r policy.Resolver) { g.resolver = r }

// EnableApprovals lets policy require human approval. Calls wait in q until
// resolved or until their timeout: the policy's, else def, never above max.
func (g *Gateway) EnableApprovals(q approval.Queue, def, maxTimeout time.Duration) {
	g.approvals, g.approvalDefault, g.approvalMax = q, def, maxTimeout
}

// EnablePolicy makes e decide every call before it is forwarded. Call it
// before serving.
func (g *Gateway) EnablePolicy(e policy.Engine) { g.engine = e }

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
	seen := make(map[string]policy.Class, len(upstreamTools))
	for _, t := range upstreamTools {
		class := g.profile.Classify(t)
		seen[t.Name] = class
		g.server.AddTool(t, g.handler(t.Name, class))
	}
	var removed []string
	for name := range g.tools {
		if _, ok := seen[name]; !ok {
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

func (g *Gateway) handler(name string, class policy.Class) mcp.ToolHandler {
	return func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		audit.SetClass(ctx, string(class))
		if denied := g.authorize(ctx, name, class, req); denied != nil {
			return denied, nil
		}
		return g.call(ctx, name, req.Params.Arguments)
	}
}

// authorize asks the policy engine about a call. It returns nil to proceed,
// or the tool error to send the agent instead. Policy errors deny.
func (g *Gateway) authorize(ctx context.Context, name string, class policy.Class, req *mcp.CallToolRequest) *mcp.CallToolResult {
	if g.engine == nil {
		return nil
	}
	in := policy.Input{
		Upstream:  g.up.Name(),
		Tool:      policy.ToolInput{Name: name, Class: class},
		Args:      map[string]any{},
		Resources: []policy.Resource{},
	}
	if len(req.Params.Arguments) > 0 {
		if err := json.Unmarshal(req.Params.Arguments, &in.Args); err != nil {
			return g.deny(ctx, name, nil, "arguments must be a JSON object")
		}
	}
	if g.resolver != nil {
		rctx, span := telemetry.Tracer().Start(ctx, "writ.resolve")
		in.Resources = g.resolver.Resolve(rctx, name, in.Args, g.internalCall)
		span.SetAttributes(attribute.Int("writ.resources", len(in.Resources)))
		span.End()
		if b, err := json.Marshal(in.Resources); err == nil && len(in.Resources) > 0 {
			audit.SetResources(ctx, b)
		}
	}
	if req.Extra != nil {
		if id, ok := identity.FromTokenInfo(req.Extra.TokenInfo); ok {
			in.Agent = &policy.Agent{ID: id.Agent, OnBehalfOf: id.OnBehalfOf, Task: id.Task, TokenID: id.TokenID, Scopes: id.Scopes}
		}
	}
	if ss := req.Session; ss != nil {
		in.Session = ss.ID()
		if p := ss.InitializeParams(); p != nil && p.ClientInfo != nil {
			in.Client = strings.Trim(p.ClientInfo.Name+"/"+p.ClientInfo.Version, "/")
		}
	}

	pctx, span := telemetry.Tracer().Start(ctx, "writ.policy")
	d, err := g.engine.Decide(pctx, in)
	audit.SetDecision(ctx, d.ID, d.Revision)
	span.SetAttributes(
		attribute.String("writ.decision", decisionName(d, err)),
		attribute.String("writ.policy.decision_id", d.ID),
		attribute.String("writ.policy.revision", d.Revision),
		attribute.String("writ.policy.reasons", strings.Join(d.Reasons, "; ")),
	)
	if err != nil {
		span.SetStatus(codes.Error, "policy evaluation failed")
	}
	span.End()
	if err != nil {
		g.log.Error("policy evaluation failed; denying", "tool", name, "error", err)
		return g.deny(ctx, name, nil, "the policy could not be evaluated")
	}
	if d.RequireApproval {
		return g.awaitApproval(ctx, in, d)
	}
	if !d.Allow {
		reasons := d.Reasons
		if len(reasons) == 0 {
			reasons = []string{"no reason given"}
		}
		return g.deny(ctx, name, reasons, "")
	}
	return nil
}

// awaitApproval parks the call until a human approves or denies it, or it
// times out. It returns nil to proceed, or the denial to send the agent.
func (g *Gateway) awaitApproval(ctx context.Context, in policy.Input, d policy.Decision) *mcp.CallToolResult {
	name := in.Tool.Name
	if g.approvals == nil {
		return g.deny(ctx, name, nil, "approval required ("+strings.Join(d.Reasons, "; ")+"), but this gateway has no approval channel")
	}
	timeout := d.ApprovalTimeout
	if timeout <= 0 {
		timeout = g.approvalDefault
	}
	timeout = min(timeout, g.approvalMax)

	ctx, span := telemetry.Tracer().Start(ctx, "writ.approval", trace.WithAttributes(
		attribute.String("writ.approval.reasons", strings.Join(d.Reasons, "; ")),
		attribute.Int64("writ.approval.timeout_seconds", int64(timeout.Seconds()))))
	defer span.End()

	raw, _ := json.Marshal(in.Args)
	resources, _ := json.Marshal(in.Resources)
	req, err := g.approvals.Submit(ctx, approval.Request{
		Upstream: in.Upstream, Tool: name, Class: string(in.Tool.Class),
		Args: audit.Redact(raw), Resources: resources, Reasons: d.Reasons,
		Client: in.Client, Session: in.Session, Agent: agentID(in.Agent), OnBehalfOf: onBehalfOf(in.Agent),
	}, timeout)
	if err != nil {
		g.log.Error("could not create approval request; denying", "tool", name, "error", err)
		return g.deny(ctx, name, nil, "approval required, but the request could not be created")
	}
	audit.SetApproval(ctx, req.ID, "")
	g.log.Info("awaiting approval", "tool", name, "approval", req.ID, "timeout", timeout, "reasons", strings.Join(d.Reasons, "; "))

	final, err := g.approvals.Wait(ctx, req.ID)
	if err != nil {
		return g.deny(ctx, name, nil, "approval "+req.ID+" could not be tracked: "+err.Error())
	}
	audit.SetApproval(ctx, req.ID, final.Approver)
	span.SetAttributes(attribute.String("writ.approval.id", req.ID),
		attribute.String("writ.approval.status", string(final.Status)),
		attribute.String("writ.approver", final.Approver))
	switch final.Status {
	case approval.Approved:
		g.log.Info("approved", "tool", name, "approval", req.ID, "approver", final.Approver)
		return nil
	case approval.Denied:
		msg := fmt.Sprintf("approval %s denied by %s", req.ID, final.Approver)
		if final.Comment != "" {
			msg += ": " + final.Comment
		}
		return g.deny(ctx, name, []string{msg}, "")
	case approval.Expired:
		return g.deny(ctx, name, []string{fmt.Sprintf("approval %s timed out after %s with no decision", req.ID, timeout)}, "")
	default:
		return g.deny(ctx, name, []string{fmt.Sprintf("approval %s ended: %s", req.ID, final.Status)}, "")
	}
}

func decisionName(d policy.Decision, err error) string {
	switch {
	case err != nil:
		return "error"
	case d.RequireApproval:
		return "approve"
	case d.Allow:
		return "allow"
	default:
		return "deny"
	}
}

func agentID(a *policy.Agent) string {
	if a == nil {
		return ""
	}
	return a.ID
}

func onBehalfOf(a *policy.Agent) string {
	if a == nil {
		return ""
	}
	return a.OnBehalfOf
}

// internalCall calls an upstream tool for the gateway itself, e.g. to look up
// a resource's environment. It skips policy and the agent audit trail.
func (g *Gateway) internalCall(ctx context.Context, tool string, args map[string]any) (*mcp.CallToolResult, error) {
	params := &mcp.CallToolParams{Name: tool, Arguments: args}
	res, err := g.forward(ctx, params)
	if err != nil && notDelivered(err) {
		res, err = g.forward(ctx, params)
	}
	g.log.Debug("internal call", "tool", tool, "error", err)
	return res, err
}

func (g *Gateway) deny(ctx context.Context, name string, reasons []string, internal string) *mcp.CallToolResult {
	detail := strings.Join(reasons, "; ")
	if internal != "" {
		detail = internal
	}
	g.log.Info("denied by policy", "tool", name, "reasons", detail)
	audit.SetOutcome(ctx, audit.Denied, detail)
	return toolError("writ: denied by policy: " + detail)
}

// call forwards one tool call. Upstream results, including tool errors
// (IsError), pass through unchanged; upstream protocol errors are returned as
// protocol errors.
func (g *Gateway) call(ctx context.Context, name string, args any) (*mcp.CallToolResult, error) {
	params := &mcp.CallToolParams{Name: name, Arguments: args}
	start := time.Now()
	ctx, span := telemetry.Tracer().Start(ctx, "upstream tools/call "+name, trace.WithSpanKind(trace.SpanKindClient),
		trace.WithAttributes(attribute.String("writ.upstream", g.up.Name()), attribute.String("gen_ai.tool.name", name)))
	defer span.End()
	defer func() {
		if ev := audit.FromContext(ctx); ev != nil && ev.Outcome != audit.Started {
			span.SetAttributes(attribute.String("writ.outcome", string(ev.Outcome)))
			span.SetStatus(codes.Error, string(ev.Outcome))
		}
	}()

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
