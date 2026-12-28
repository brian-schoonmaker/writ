// Package render is Writ's adapter for the Render MCP server
// (https://render.com/docs/mcp-server).
//
// It composes the generic pieces from package upstream: a streamable-HTTP
// upstream plus a credential source holding the Render API key. Agents talk to
// Writ and never see the key. The tool catalog (catalog.json) is generated from
// Render's source; the offline simulator (package rendersim) and the Render
// policy profile use it.
package render

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/brian-schoonmaker/writ/internal/policy"
	"github.com/brian-schoonmaker/writ/internal/upstream"
)

const (
	// Endpoint is Render's hosted MCP server.
	Endpoint = "https://mcp.render.com/mcp"
	// TokenEnv is the environment variable holding the Render API key.
	TokenEnv = "RENDER_API_KEY" //nolint:gosec // the variable's name, not a credential
	// UpstreamName identifies Render in logs, errors, and policy.
	UpstreamName = "render"
)

// Options configures the Render adapter. Zero values mean the defaults above;
// overriding Endpoint points the adapter at the simulator.
type Options struct {
	Endpoint string
	TokenEnv string
	// Credentials, if set, replaces the API key from TokenEnv (e.g. a
	// rotating file or short-lived credentials from a token service).
	Credentials upstream.CredentialSource
}

// NewUpstream returns the Render adapter: Render's endpoint with the API key
// from the environment injected as a bearer token.
func NewUpstream(o Options) *upstream.HTTP {
	if o.Endpoint == "" {
		o.Endpoint = Endpoint
	}
	if o.TokenEnv == "" {
		o.TokenEnv = TokenEnv
	}
	var creds upstream.CredentialSource = upstream.EnvToken{Var: o.TokenEnv}
	if o.Credentials != nil {
		creds = o.Credentials
	}
	return &upstream.HTTP{ID: UpstreamName, Endpoint: o.Endpoint, Credentials: creds}
}

//go:embed catalog.json
var catalogJSON []byte

// CatalogEntry is one Render tool as extracted by tools/rendercatalog.
type CatalogEntry struct {
	Name           string          `json:"name"`
	Description    string          `json:"description"`
	Annotations    *Annotations    `json:"annotations"`
	InputSchema    json.RawMessage `json:"inputSchema"`
	ParamsResolved bool            `json:"paramsResolved"`
	SourceFile     string          `json:"sourceFile"`
}

// Annotations are Render's declared tool hints; nil fields were not declared.
type Annotations struct {
	Title           string `json:"title"`
	ReadOnlyHint    *bool  `json:"readOnlyHint"`
	DestructiveHint *bool  `json:"destructiveHint"`
	IdempotentHint  *bool  `json:"idempotentHint"`
	OpenWorldHint   *bool  `json:"openWorldHint"`
}

// Catalog is Render's tool list at a specific source commit.
type Catalog struct {
	Source string         `json:"source"`
	Commit string         `json:"commit"`
	Tools  []CatalogEntry `json:"tools"`
}

var (
	catalogOnce sync.Once
	catalog     Catalog
	catalogErr  error
)

// LoadCatalog returns the embedded catalog.
func LoadCatalog() (Catalog, error) {
	catalogOnce.Do(func() {
		if err := json.Unmarshal(catalogJSON, &catalog); err != nil {
			catalogErr = fmt.Errorf("render catalog: %w", err)
		}
	})
	return catalog, catalogErr
}

// Required lists the entry's required parameters.
func (e CatalogEntry) Required() []string {
	var s struct {
		Required []string `json:"required"`
	}
	_ = json.Unmarshal(e.InputSchema, &s)
	return s.Required
}

// takes reports whether the entry declares a parameter.
func (e CatalogEntry) takes(param string) bool {
	var s struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	_ = json.Unmarshal(e.InputSchema, &s)
	_, ok := s.Properties[param]
	return ok
}

// Tool converts the entry to an MCP tool definition.
func (e CatalogEntry) Tool() *mcp.Tool {
	t := &mcp.Tool{
		Name:        e.Name,
		Description: e.Description,
		InputSchema: e.InputSchema,
	}
	if a := e.Annotations; a != nil {
		t.Title = a.Title
		t.Annotations = &mcp.ToolAnnotations{
			Title:           a.Title,
			ReadOnlyHint:    a.ReadOnlyHint != nil && *a.ReadOnlyHint,
			DestructiveHint: a.DestructiveHint,
			IdempotentHint:  a.IdempotentHint != nil && *a.IdempotentHint,
			OpenWorldHint:   a.OpenWorldHint,
		}
	}
	return t
}

// Profile classifies Render's tools for policy. It trusts Render's published
// annotations except where they misdescribe what a tool does:
//
//   - list_workspaces only lists workspaces, but Render doesn't mark it
//     read-only.
//   - select_workspace only chooses which workspace later calls in the same
//     MCP session target; it changes nothing in the account.
//   - start_task_run and start_flow_run run the workflow's code, in production
//     if that's where it lives, like run_cron_job. Render marks that one
//     destructive but not these.
//
// Without the first two, a read-only policy would block an agent from even
// finding its workspace. Without the last two, a run in a protected environment
// would need no approval.
func Profile() policy.Profile {
	return policy.Overrides{
		Base: policy.AnnotationProfile{},
		Tools: map[string]policy.Class{
			"list_workspaces":  policy.Read,
			"select_workspace": policy.Read,
			"start_task_run":   policy.Destructive,
			"start_flow_run":   policy.Destructive,
		},
	}
}
