package audit

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/brian-schoonmaker/writ/internal/identity"
	"github.com/brian-schoonmaker/writ/internal/upstream"
)

// Middleware records every tools/call handled by an MCP server, including
// calls to tools that don't exist. Install it with Server.AddReceivingMiddleware.
//
// It is fail-closed: if the event can't be recorded, the call is answered
// with a tool error and never forwarded.
func Middleware(l Log, upstream string, log *slog.Logger) mcp.Middleware {
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			call, ok := req.(*mcp.CallToolRequest)
			if method != "tools/call" || !ok || call.Params == nil {
				return next(ctx, method, req)
			}

			ev := &Event{
				Time:     time.Now(),
				Upstream: upstream,
				Tool:     truncate(call.Params.Name, maxNameLen),
				Args:     Redact(call.Params.Arguments),
				Outcome:  Started,
			}
			if sc := trace.SpanContextFromContext(ctx); sc.IsValid() {
				ev.TraceID = sc.TraceID().String()
			}
			if call.Extra != nil {
				if id, ok := identity.FromTokenInfo(call.Extra.TokenInfo); ok {
					ev.Agent, ev.OnBehalfOf, ev.TokenID = id.Agent, id.OnBehalfOf, id.TokenID
				}
			}
			if ss := call.Session; ss != nil {
				ev.Session = ss.ID()
				if p := ss.InitializeParams(); p != nil && p.ClientInfo != nil {
					ev.Client = truncate(strings.Trim(p.ClientInfo.Name+"/"+p.ClientInfo.Version, "/"), maxNameLen)
				}
			}

			if err := l.Begin(ctx, ev); err != nil {
				log.Error("audit log unavailable; refusing call", "tool", ev.Tool, "error", err)
				return &mcp.CallToolResult{
					IsError: true,
					Content: []mcp.Content{&mcp.TextContent{Text: "writ: the audit log is unavailable, so the call was not forwarded"}},
				}, nil
			}

			start := time.Now()
			res, err := next(WithEvent(ctx, ev), method, req)
			ev.DurationMS = time.Since(start).Milliseconds()
			if ev.Outcome == Started {
				classify(ev, res, err)
			}

			// Record the outcome even if the agent disconnected mid-call.
			if ferr := l.Finish(context.WithoutCancel(ctx), ev); ferr != nil {
				log.Error("audit log: could not record outcome", "id", ev.ID, "tool", ev.Tool, "error", ferr)
			}
			annotate(trace.SpanFromContext(ctx), ev)
			return res, err
		}
	}
}

// classify records how a call that reached the upstream ended. What the
// upstream said about an error isn't kept, like any other result: it can
// quote connection strings, tokens, or records.
func classify(ev *Event, res mcp.Result, err error) {
	switch r, _ := res.(*mcp.CallToolResult); {
	case err != nil:
		ev.Outcome, ev.Error = ProtocolError, upstream.Cause(err)
	case r != nil && r.IsError:
		ev.Outcome, ev.Error = ToolError, fmt.Sprintf("the tool returned an error (%d bytes, not recorded)", len(upstream.Text(r)))
	default:
		ev.Outcome = OK
	}
}

// annotate links the call's span (if it's traced) to its audit event.
func annotate(span trace.Span, ev *Event) {
	if !span.IsRecording() {
		return
	}
	span.SetAttributes(
		attribute.Int64("writ.audit.id", ev.ID),
		attribute.Int64("writ.audit.seq", ev.Seq),
		attribute.String("writ.outcome", string(ev.Outcome)),
	)
	for k, v := range map[string]string{"writ.agent": ev.Agent, "writ.on_behalf_of": ev.OnBehalfOf, "writ.class": ev.Class, "writ.approver": ev.Approver} {
		if v != "" {
			span.SetAttributes(attribute.String(k, v))
		}
	}
}
