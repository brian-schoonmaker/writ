package lab

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"sort"

	"github.com/modelcontextprotocol/go-sdk/mcp"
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

// Catalog lists the tools an upstream offers through a gateway, by starting
// a sandbox and asking it. For a real server it's also a connection test: it
// connects as a run would, and calls nothing.
func Catalog(ctx context.Context, spec UpstreamSpec, servers *Servers, log *slog.Logger) ([]Tool, error) {
	sb, err := Start(ctx, &Setup{APIVersion: APIVersion, Kind: KindSetup, Name: "catalog", Upstream: spec}, servers, log)
	if err != nil {
		return nil, err
	}
	defer sb.Close()
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "writ-lab-catalog", Version: "1"}, nil).Connect(ctx,
		&mcp.StreamableClientTransport{Endpoint: sb.URL, HTTPClient: http.DefaultClient, DisableStandaloneSSE: true}, nil)
	if err != nil {
		return nil, fmt.Errorf("catalog %s: %w", spec.PolicyName(), err)
	}
	defer func() { _ = cs.Close() }()
	out := []Tool{}
	for t, err := range cs.Tools(ctx, nil) {
		if err != nil {
			return nil, fmt.Errorf("catalog %s: %w", spec.PolicyName(), err)
		}
		schema, _ := json.Marshal(t.InputSchema)
		out = append(out, Tool{Name: t.Name, Description: t.Description, Class: string(sb.profile.Classify(t)), InputSchema: schema})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}
