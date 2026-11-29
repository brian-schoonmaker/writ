package audit

import (
	"context"
	"log/slog"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/brian-schoonmaker/writ/internal/identity"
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
				Tool:     call.Params.Name,
				Args:     Redact(call.Params.Arguments),
				Outcome:  Started,
			}
			if call.Extra != nil {
				if id, ok := identity.FromTokenInfo(call.Extra.TokenInfo); ok {
					ev.Agent, ev.OnBehalfOf, ev.TokenID = id.Agent, id.OnBehalfOf, id.TokenID
				}
			}
			if ss := call.Session; ss != nil {
				ev.Session = ss.ID()
				if p := ss.InitializeParams(); p != nil && p.ClientInfo != nil {
					ev.Client = strings.Trim(p.ClientInfo.Name+"/"+p.ClientInfo.Version, "/")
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
			return res, err
		}
	}
}

func classify(ev *Event, res mcp.Result, err error) {
	switch r, _ := res.(*mcp.CallToolResult); {
	case err != nil:
		ev.Outcome, ev.Error = ProtocolError, truncate(err.Error(), maxErrorLen)
	case r != nil && r.IsError:
		ev.Outcome, ev.Error = ToolError, truncate(firstText(r), maxErrorLen)
	default:
		ev.Outcome = OK
	}
}

func firstText(r *mcp.CallToolResult) string {
	for _, c := range r.Content {
		if t, ok := c.(*mcp.TextContent); ok {
			return t.Text
		}
	}
	return ""
}
