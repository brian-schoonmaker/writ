package lab

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"

	"github.com/brian-schoonmaker/writ/internal/gateway"
)

// Tool is a tool an upstream offers, as Writ classifies it: what the
// console's scenario builder offers to call.
type Tool struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Class       string          `json:"class"`
	InputSchema json.RawMessage `json:"inputSchema,omitempty"`
}

// UpstreamKinds are the upstreams a sandbox can run by itself.
var UpstreamKinds = []string{UpstreamRenderSim, UpstreamFake}

// Catalog lists the tools an upstream offers, by starting a sandbox and asking
// its gateway, which knows more than any one agent is shown. For a real server it's also a connection test: it
// connects as a run would, and calls nothing.
func Catalog(ctx context.Context, spec UpstreamSpec, servers *Servers, log *slog.Logger) ([]Tool, error) {
	sb, err := Start(ctx, &Setup{APIVersion: APIVersion, Kind: KindSetup, Name: "catalog", Upstream: spec}, servers, log)
	if err != nil {
		return nil, err
	}
	defer sb.Close()
	out := []Tool{} // in order of name
	for _, t := range sb.stack.Gateway.Tools() {
		if t.Status != gateway.ToolAccepted { // not a valid definition
			continue
		}
		var def struct {
			Description string          `json:"description"`
			InputSchema json.RawMessage `json:"inputSchema"`
		}
		if err := json.Unmarshal(t.Definition, &def); err != nil {
			return nil, fmt.Errorf("catalog %s: tool %s: %w", spec.PolicyName(), t.Name, err)
		}
		out = append(out, Tool{Name: t.Name, Description: def.Description, Class: string(t.Class), InputSchema: def.InputSchema})
	}
	return out, nil
}
