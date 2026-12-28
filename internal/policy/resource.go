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

// NotLookedUp stands in for a call's targets in the audit log when the caller
// couldn't use the tool whatever they are, so the gateway didn't look.
var NotLookedUp = Resource{Type: "target", ID: "(not looked up)", Error: "the call was denied before its target was looked up"}

// CallFunc calls an upstream tool on the gateway's own behalf (not the
// agent's): it bypasses policy and isn't recorded as an agent call.
type CallFunc func(ctx context.Context, tool string, args map[string]any) (*mcp.CallToolResult, error)

// Lookup is a tool call whose targets a Resolver must find.
type Lookup struct {
	Tool ToolInput
	Args map[string]any
	// Fresh skips cached facts. The gateway sets it when it checks a call
	// again after a human approved it.
	Fresh bool
	// Call reaches the upstream's lookup tools.
	Call CallFunc
}

// Resolver finds the resources a tool call acts on. Each adapter may provide
// one; without it, calls carry no resources.
//
// A resolver must not stay silent about a destructive call whose target it
// can't work out: it returns a resource with Resolved false, so policy sees
// an unknown target rather than no target.
type Resolver interface {
	Resolve(ctx context.Context, l Lookup) []Resource
}
