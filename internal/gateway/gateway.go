// Package gateway is the core of Writ: an MCP server that mirrors an
// upstream's tools and forwards the calls that policy, and where policy says
// so a human, allow.
package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/brian-schoonmaker/writ/internal/approval"
	"github.com/brian-schoonmaker/writ/internal/audit"
	"github.com/brian-schoonmaker/writ/internal/identity"
	"github.com/brian-schoonmaker/writ/internal/policy"
	"github.com/brian-schoonmaker/writ/internal/telemetry"
	"github.com/brian-schoonmaker/writ/internal/toolpin"
	"github.com/brian-schoonmaker/writ/internal/upstream"
	"github.com/brian-schoonmaker/writ/internal/version"
)

// Gateway mirrors one upstream's tools and forwards calls to it.
type Gateway struct {
	up       upstream.Upstream
	log      *slog.Logger
	server   *mcp.Server
	profile  policy.Profile
	classes  map[string]policy.Class // the operator's, over profile's
	resolver policy.Resolver         // nil: calls carry no resources
	engine   policy.Engine           // nil: no policy, every call is forwarded
	// approvals holds calls awaiting a human; nil means approvals are
	// unavailable and calls that need one are denied.
	approvals       approval.Queue
	approvalDefault time.Duration // when the policy names no timeout
	approvalMax     time.Duration // cap on any timeout
	// tokens re-checks a caller's token after an approval; set by HTTPHandler.
	tokens tokenChecker
	limits limiter
	filter ToolFilter // nil: every tool that isn't held is shown

	// pins has the accepted tool definitions; syncMu guards it and offered,
	// and keeps an older list from replacing a newer one.
	syncMu  sync.Mutex
	pins    *toolpin.Store
	offered map[string]*mcp.Tool

	connMu  sync.Mutex // held while connecting
	mu      sync.Mutex
	session *mcp.ClientSession  // nil until connected, and after a failure
	tools   map[string]ToolInfo // tools registered on server; nil before the first sync
}

// tokenChecker says whether an issued token may still be used
// (*identity.Issuer).
type tokenChecker interface {
	Active(ctx context.Context, tokenID string) error
}

// New returns a gateway for up. Call Sync (or WaitReady) before serving.
func New(up upstream.Upstream, log *slog.Logger) *Gateway {
	g := &Gateway{
		up:      up,
		log:     log.With("upstream", up.Name()),
		server:  mcp.NewServer(&mcp.Implementation{Name: "writ", Version: version.String()}, nil),
		profile: policy.AnnotationProfile{},
		pins:    &toolpin.Store{},
	}
	g.server.AddReceivingMiddleware(g.limitCalls, g.listUsable)
	return g
}

// SetProfile sets how the upstream's tools are classified. The default reads
// MCP annotations. Call it before Sync.
func (g *Gateway) SetProfile(p policy.Profile) { g.profile = p }

// SetToolClasses says what some tools do, by name, whatever the profile makes
// of them. Everything after (target lookups, policy, approvals, the audit log)
// sees that class. Call it before Sync.
func (g *Gateway) SetToolClasses(classes map[string]policy.Class) { g.classes = classes }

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

// EnableAudit records every tool call to l, except that a caller over its
// limit gets one record a minute with a count. Call it before serving.
func (g *Gateway) EnableAudit(l audit.Log) {
	g.server.AddReceivingMiddleware(g.recordCalls(audit.Middleware(l, g.up.Name(), g.log)))
}

// Server is the MCP server agents connect to.
func (g *Gateway) Server() *mcp.Server { return g.server }

// Close releases the upstream session.
func (g *Gateway) Close() error {
	g.connMu.Lock()
	defer g.connMu.Unlock()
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
		if errors.As(err, new(pinError)) {
			return err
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
// match the upstream's, except for tools that need an operator (see
// ToolStatus).
func (g *Gateway) Sync(ctx context.Context) error {
	cs, fresh, err := g.ensureSession(ctx)
	if err != nil || fresh {
		return err
	}
	if err = g.syncTools(ctx, cs); err == nil {
		return nil
	}
	g.dropSession(cs)
	if notDelivered(err) { // the upstream restarted
		_, _, err = g.ensureSession(ctx)
	}
	return err
}

// ensureSession returns the upstream session, connecting if there is none. A
// new session, which may be to a new version of the server, is fresh: its
// tools are synced before anything uses it.
func (g *Gateway) ensureSession(ctx context.Context) (cs *mcp.ClientSession, fresh bool, err error) {
	g.connMu.Lock()
	defer g.connMu.Unlock()
	g.mu.Lock()
	cs = g.session
	g.mu.Unlock()
	if cs != nil {
		return cs, false, nil
	}
	if cs, err = g.up.Connect(ctx); err != nil {
		return nil, false, err
	}
	if err := g.syncTools(ctx, cs); err != nil {
		_ = cs.Close()
		return nil, false, err
	}
	g.mu.Lock()
	g.session = cs
	g.mu.Unlock()
	g.log.Info("connected to upstream")
	return cs, true, nil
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

func (g *Gateway) handler(t ToolInfo) mcp.ToolHandler {
	name, class := t.Name, t.Class
	return func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		audit.SetClass(ctx, string(class))
		args, err := parseArgs(req.Params.Arguments)
		if err != nil {
			return g.deny(ctx, name, err.Error()), nil
		}
		// The one encoding of the arguments that leaves the gateway, made
		// from the value everything below judges.
		forward, err := encodeArgs(args)
		if err != nil {
			return g.deny(ctx, name, "arguments could not be encoded"), nil //nolint:nilerr // the agent gets a denial
		}
		if denied := g.authorize(ctx, policyInput(g.up.Name(), name, class, args, req), t.Digest); denied != nil {
			return denied, nil
		}
		return g.call(ctx, name, forward)
	}
}

// policyInput describes a call to policy, except for the resources it acts
// on, which decide looks up.
func policyInput(upstreamName, tool string, class policy.Class, args map[string]any, req *mcp.CallToolRequest) policy.Input {
	in := policy.Input{
		Upstream:  upstreamName,
		Tool:      policy.ToolInput{Name: tool, Class: class},
		Args:      args,
		Resources: []policy.Resource{},
	}
	in.Agent = agentFrom(req.Extra)
	if req.Session != nil {
		in.Session, in.Client = describeSession(req.Session)
	}
	return in
}

// agentFrom is the verified caller, or nil if it sent no token.
func agentFrom(extra *mcp.RequestExtra) *policy.Agent {
	if extra == nil {
		return nil
	}
	id, ok := identity.FromTokenInfo(extra.TokenInfo)
	if !ok {
		return nil
	}
	return &policy.Agent{ID: id.Agent, OnBehalfOf: id.OnBehalfOf, Task: id.Task, TokenID: id.TokenID, Scopes: id.Scopes}
}

// maxClient is the most of a client's name, which it chooses itself, that is
// kept in approval requests.
const maxClient = 200

func shorten(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

func describeSession(ss *mcp.ServerSession) (id, client string) {
	if p := ss.InitializeParams(); p != nil && p.ClientInfo != nil {
		client = shorten(strings.Trim(p.ClientInfo.Name+"/"+p.ClientInfo.Version, "/"), maxClient)
	}
	return ss.ID(), client
}

// authorize asks policy about a call and, if policy says so, a human. It
// returns nil to proceed, or the tool error to send the agent instead. digest
// is the tool definition the call was made against.
func (g *Gateway) authorize(ctx context.Context, in policy.Input, digest string) *mcp.CallToolResult {
	if g.engine == nil {
		return nil
	}
	in, d, err := g.decide(ctx, in, false)
	switch {
	case err != nil:
		return g.deny(ctx, in.Tool.Name, "the policy could not be evaluated")
	case d.RequireApproval:
		given, denied := g.awaitApproval(ctx, in, d)
		if denied != nil {
			return denied
		}
		if problem := g.recheck(ctx, in, d, digest); problem != "" {
			return g.deny(ctx, in.Tool.Name, fmt.Sprintf("approval %s was given by %s, but %s", given.ID, given.Approver, problem))
		}
		return nil
	case !d.Allow:
		return g.deny(ctx, in.Tool.Name, denialReasons(d))
	}
	return nil
}

// decide looks up the resources a call acts on and asks policy about it. It
// returns the input with those resources. Callers must treat an error as a
// denial. fresh skips cached resource facts.
//
// If policy denies the call whatever it acts on, for example because the caller
// has no token, nothing is looked up: the caller has no business learning about
// the target, or having the gateway's credential used.
func (g *Gateway) decide(ctx context.Context, in policy.Input, fresh bool) (policy.Input, policy.Decision, error) {
	if g.resolver != nil {
		if g.hopeless(ctx, in) {
			in.Resources = []policy.Resource{}
			d, err := g.ask(ctx, in)
			if err != nil || (!d.Allow && !d.RequireApproval) {
				if in.Tool.Class != policy.Read {
					setResources(ctx, []policy.Resource{policy.NotLookedUp})
				}
				return in, d, err
			}
		}
		rctx, span := telemetry.Tracer().Start(ctx, "writ.resolve")
		in.Resources = g.resolver.Resolve(rctx, policy.Lookup{Tool: in.Tool, Args: in.Args, Fresh: fresh, Call: g.internalCall})
		span.SetAttributes(attribute.Int("writ.resources", len(in.Resources)))
		span.End()
		setResources(ctx, in.Resources)
	}
	d, err := g.ask(ctx, in)
	return in, d, err
}

func setResources(ctx context.Context, rs []policy.Resource) {
	if b, err := json.Marshal(rs); err == nil && len(rs) > 0 {
		audit.SetResources(ctx, b)
	}
}

// hopeless reports whether policy would deny every call the caller could make
// to the tool. If policy can't say, the call is looked up and decided as usual.
func (g *Gateway) hopeless(ctx context.Context, in policy.Input) bool {
	if g.filter == nil {
		return false
	}
	hidden, err := g.filter.HiddenTools(ctx, policy.ListInput{
		Upstream: in.Upstream, Tools: []policy.ToolInput{in.Tool}, Agent: in.Agent, Client: in.Client, Session: in.Session,
	})
	if err != nil {
		g.log.Warn("could not tell whether the caller may use the tool; looking up its target", "tool", in.Tool.Name, "error", err)
		return false
	}
	_, ok := hidden[in.Tool.Name]
	return ok
}

// ask has policy decide a call.
func (g *Gateway) ask(ctx context.Context, in policy.Input) (policy.Decision, error) {
	pctx, span := telemetry.Tracer().Start(ctx, "writ.policy")
	defer span.End()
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
		g.log.Error("policy evaluation failed; denying", "tool", in.Tool.Name, "error", err)
	}
	return d, err
}

func denialReasons(d policy.Decision) string {
	if len(d.Reasons) == 0 {
		return "no reason given"
	}
	return strings.Join(d.Reasons, "; ")
}

// awaitApproval parks the call until a human approves or denies it, or it
// times out. It returns the approval, or the denial to send the agent.
func (g *Gateway) awaitApproval(ctx context.Context, in policy.Input, d policy.Decision) (approval.Request, *mcp.CallToolResult) {
	name := in.Tool.Name
	why := strings.Join(d.Reasons, "; ")
	if g.approvals == nil {
		return approval.Request{}, g.deny(ctx, name, "approval required ("+why+"), but this gateway has no approval channel")
	}
	// Nobody should approve what they can't see.
	shown, hidden, err := audit.Review(in.Args)
	if err != nil {
		return approval.Request{}, g.deny(ctx, name, "approval required ("+why+"), but "+err.Error())
	}
	timeout := d.ApprovalTimeout
	if timeout <= 0 {
		timeout = g.approvalDefault
	}
	timeout = min(timeout, g.approvalMax)

	ctx, span := telemetry.Tracer().Start(ctx, "writ.approval", trace.WithAttributes(
		attribute.String("writ.approval.reasons", why),
		attribute.Int64("writ.approval.timeout_seconds", int64(timeout.Seconds()))))
	defer span.End()

	resources, _ := json.Marshal(in.Resources)
	var agent policy.Agent
	if in.Agent != nil {
		agent = *in.Agent
	}
	who := caller{agent.ID, agent.OnBehalfOf}
	place := g.limits.startAsk(who, time.Now(), timeout)
	if place == nil {
		g.log.Warn("over the limit of waiting approvals; denying", "caller", who.String(), "tool", name)
		return approval.Request{}, g.deny(ctx, name, fmt.Sprintf("approval required (%s), but the limit is %d waiting requests for %s, "+
			"counting any it stopped waiting for; try again once they are decided or expire", why, g.limits.WaitingApprovals, who))
	}
	req, err := g.approvals.Submit(ctx, approval.Request{
		Upstream: in.Upstream, Tool: name, Class: string(in.Tool.Class),
		Args: shown, Hidden: hidden, Resources: resources, Reasons: d.Reasons,
		Client: in.Client, Session: in.Session, Agent: agent.ID, OnBehalfOf: agent.OnBehalfOf,
	}, timeout)
	if err != nil {
		g.limits.endAsk(who, place)
		g.log.Error("could not create approval request; denying", "tool", name, "error", err)
		return approval.Request{}, g.deny(ctx, name, "approval required, but the request could not be created")
	}
	audit.SetApproval(ctx, req.ID, "")
	g.log.Info("awaiting approval", "tool", name, "approval", req.ID, "timeout", timeout, "reasons", why)

	final, err := g.approvals.Wait(ctx, req.ID)
	if err != nil {
		return approval.Request{}, g.deny(ctx, name, "approval "+req.ID+" could not be tracked: "+err.Error())
	}
	if final.Status != approval.Canceled {
		g.limits.endAsk(who, place)
	}
	audit.SetApproval(ctx, req.ID, final.Approver)
	span.SetAttributes(attribute.String("writ.approval.id", req.ID),
		attribute.String("writ.approval.status", string(final.Status)),
		attribute.String("writ.approver", final.Approver))
	switch final.Status {
	case approval.Approved:
		g.log.Info("approved", "tool", name, "approval", req.ID, "approver", final.Approver)
		return final, nil
	case approval.Denied:
		msg := fmt.Sprintf("approval %s denied by %s", req.ID, final.Approver)
		if final.Comment != "" {
			msg += ": " + final.Comment
		}
		return approval.Request{}, g.deny(ctx, name, msg)
	case approval.Expired:
		return approval.Request{}, g.deny(ctx, name, fmt.Sprintf("approval %s timed out after %s with no decision", req.ID, timeout))
	default:
		return approval.Request{}, g.deny(ctx, name, fmt.Sprintf("approval %s ended: %s", req.ID, final.Status))
	}
}

// recheck decides an approved call again, since it may have waited up to an
// hour: the token may have been revoked or have expired, the policy may have
// changed, and so may the target or the tool itself. It returns "" if the
// approval still covers the call, or what changed.
func (g *Gateway) recheck(ctx context.Context, was policy.Input, d policy.Decision, digest string) string {
	if was.Agent != nil {
		if g.tokens == nil {
			return "the agent's token could not be checked again"
		}
		if err := g.tokens.Active(ctx, was.Agent.TokenID); err != nil {
			g.log.Warn("token no longer usable after approval", "token", was.Agent.TokenID, "error", err)
			return "the agent's token is no longer valid: " + err.Error()
		}
	}
	if err := g.Sync(ctx); err != nil {
		g.log.Warn("could not check the tool again after approval", "tool", was.Tool.Name, "error", err)
		return "the tool's definition could not be checked again"
	}
	if t, ok := g.tool(was.Tool.Name); !ok || t.held() || t.Digest != digest {
		return "the server changed the tool while the call waited"
	}
	now, again, err := g.decide(ctx, was, true)
	switch {
	case err != nil:
		return "the policy could not be evaluated again"
	case again.Allow:
		return ""
	case !again.RequireApproval:
		return "policy no longer allows the call: " + denialReasons(again)
	case !slices.Equal(now.Resources, was.Resources) || !slices.Equal(again.Reasons, d.Reasons):
		return "what the call acts on changed while it waited; ask again"
	}
	return ""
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

func (g *Gateway) deny(ctx context.Context, name, reason string) *mcp.CallToolResult {
	g.log.Info("denied by policy", "tool", name, "reasons", reason)
	audit.SetOutcome(ctx, audit.Denied, reason)
	return toolError("writ: denied by policy: " + reason)
}

// call forwards one tool call. Upstream results, including tool errors
// (IsError), pass through unchanged; upstream protocol errors are returned as
// protocol errors.
func (g *Gateway) call(ctx context.Context, name string, args json.RawMessage) (*mcp.CallToolResult, error) {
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

	var held heldError
	switch {
	case errors.As(err, &held):
		return g.deny(ctx, name, held.why), nil
	case err != nil && errors.Is(err, upstream.ErrUnauthorized):
		g.log.Warn("upstream rejected credentials", "tool", name, "error", err)
		audit.SetOutcome(ctx, audit.Unauthorized, upstream.Cause(err))
		return toolError(fmt.Sprintf("writ: upstream %q rejected the gateway's credentials; "+
			"an operator needs to fix the configured API key", g.up.Name())), nil
	case err != nil && isTransportError(err):
		g.log.Warn("upstream unavailable", "tool", name, "error", err)
		audit.SetOutcome(ctx, audit.Unavailable, upstream.Cause(err))
		return unavailable(g.up.Name(), err), nil
	case err != nil:
		g.log.Info("upstream call failed", "tool", name, "error", err)
		if !fromUpstream(err) {
			audit.SetOutcome(ctx, audit.ProtocolError, upstream.Cause(err))
			return nil, fmt.Errorf("writ: upstream %q: %s", g.up.Name(), upstream.Cause(err))
		}
		return nil, err
	default:
		g.log.Debug("forwarded", "tool", name, "is_error", res.IsError, "duration", time.Since(start))
		return res, nil
	}
}

func (g *Gateway) forward(ctx context.Context, params *mcp.CallToolParams) (*mcp.CallToolResult, error) {
	cs, _, err := g.ensureSession(ctx)
	if err != nil {
		return nil, err
	}
	// Connecting may have shown that the tool changed.
	if t, ok := g.tool(params.Name); ok && t.held() {
		return nil, heldError{t.why()}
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
	return toolError(fmt.Sprintf("writ: upstream %q is unavailable: %s", upstreamName, upstream.Cause(err)))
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

// fromUpstream reports whether err is a JSON-RPC error the upstream sent, which
// is the agent's to read. Other errors are the gateway's own, and can contain
// the upstream's URL.
func fromUpstream(err error) bool {
	var rpcErr *jsonrpc.Error
	var urlErr *url.Error
	return errors.As(err, &rpcErr) && !errors.As(err, &urlErr)
}

// isTransportError reports errors that mean the session is unusable, as
// opposed to a JSON-RPC error returned by a healthy upstream.
func isTransportError(err error) bool {
	return notDelivered(err) || slices.ContainsFunc([]error{
		mcp.ErrConnectionClosed,
		io.EOF, io.ErrClosedPipe, os.ErrClosed, syscall.EPIPE, // a program that exited, during the call
	}, func(gone error) bool { return errors.Is(err, gone) })
}
