package lab

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/brian-schoonmaker/writ/internal/policy"
	"github.com/brian-schoonmaker/writ/internal/render"
)

// Tool is a tool an upstream kind offers, as Writ classifies it: what the
// console's scenario builder offers to call.
type Tool struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Class       string          `json:"class"`
	InputSchema json.RawMessage `json:"inputSchema,omitempty"`
}

// UpstreamKinds are the upstreams a sandbox can run.
var UpstreamKinds = []string{UpstreamRenderSim, UpstreamFake}

// Catalog lists the tools an upstream kind offers through a gateway, by
// starting a sandbox and asking it.
func Catalog(ctx context.Context, kind string) ([]Tool, error) {
	sb, err := Start(ctx, &Setup{APIVersion: APIVersion, Kind: KindSetup, Name: "catalog", Upstream: UpstreamSpec{Kind: kind}}, nil)
	if err != nil {
		return nil, err
	}
	defer sb.Close()
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "writ-lab-catalog", Version: "1"}, nil).Connect(ctx,
		&mcp.StreamableClientTransport{Endpoint: sb.URL, HTTPClient: http.DefaultClient, DisableStandaloneSSE: true}, nil)
	if err != nil {
		return nil, fmt.Errorf("catalog %s: %w", kind, err)
	}
	defer func() { _ = cs.Close() }()
	var profile policy.Profile = policy.AnnotationProfile{}
	if kind == UpstreamRenderSim {
		profile = render.Profile()
	}
	var out []Tool
	for t, err := range cs.Tools(ctx, nil) {
		if err != nil {
			return nil, fmt.Errorf("catalog %s: %w", kind, err)
		}
		schema, _ := json.Marshal(t.InputSchema)
		out = append(out, Tool{Name: t.Name, Description: t.Description, Class: string(profile.Classify(t)), InputSchema: schema})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}
