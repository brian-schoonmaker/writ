package policy

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Resource is something a tool call acts on, with the facts a policy needs
// about it. The gateway resolves these before asking for a decision (the
// "policy information point"); policies interpret them.
type Resource struct {
	Type          string `json:"type"`
	ID            string `json:"id"`
	Name          string `json:"name,omitempty"`
	EnvironmentID string `json:"environmentId,omitempty"`
	// Resolved is false when the facts couldn't be looked up. Policies should
	// treat an unresolved resource as unknown, not as unprotected.
	Resolved bool   `json:"resolved"`
	Error    string `json:"error,omitempty"`
}

// CallFunc calls an upstream tool on the gateway's own behalf (not the
// agent's): it bypasses policy and isn't recorded as an agent call.
type CallFunc func(ctx context.Context, tool string, args map[string]any) (*mcp.CallToolResult, error)

// Resolver finds the resources a tool call acts on. Each adapter may provide
// one; without it, calls carry no resources.
type Resolver interface {
	Resolve(ctx context.Context, tool string, args map[string]any, call CallFunc) []Resource
}
