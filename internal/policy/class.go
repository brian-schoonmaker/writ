// Package policy decides whether a tool call may proceed.
//
// Decisions are made by OPA (Open Policy Agent), embedded in the gateway and
// configured exactly as in production: policies arrive as OPA bundles from a
// bundle service (or a file), named by standard OPA configuration. See
// docs/adr/0007-opa-policy.md.
package policy

import (
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Class is what a tool does, which is what policies reason about.
type Class string

// Tool classes.
const (
	// Read tools don't change anything.
	Read Class = "read"
	// Write tools change things additively or reversibly.
	Write Class = "write"
	// Destructive tools can lose data or disrupt service (deploys, deletes,
	// env var changes).
	Destructive Class = "destructive"
	// Unknown tools couldn't be classified. Policies should deny them.
	Unknown Class = "unknown"
)

// CheckToolClasses reports names and classes an operator can't have meant.
// Unknown isn't accepted: leaving a tool out already means that.
func CheckToolClasses(classes map[string]Class) error {
	var errs []error
	for _, name := range slices.Sorted(maps.Keys(classes)) {
		switch c := classes[name]; {
		case name == "":
			errs = append(errs, errors.New("a tool class needs a tool name"))
		case c != Read && c != Write && c != Destructive:
			errs = append(errs, fmt.Errorf("tool %s: class %q: want read, write, or destructive", name, c))
		}
	}
	return errors.Join(errs...)
}

// Profile classifies an upstream's tools. Each adapter provides one; the
// generic adapter uses AnnotationProfile.
type Profile interface {
	Classify(t *mcp.Tool) Class
}

// AnnotationProfile classifies tools from the MCP annotations the upstream
// publishes. Annotations are hints from a possibly untrusted server, so a
// tool without them is Unknown rather than assumed safe, and a tool that
// isn't read-only is Destructive unless it explicitly says otherwise (the MCP
// spec's default for destructiveHint is true).
type AnnotationProfile struct{}

// Classify implements Profile.
func (AnnotationProfile) Classify(t *mcp.Tool) Class {
	a := t.Annotations
	switch {
	case a == nil:
		return Unknown
	case a.ReadOnlyHint:
		return Read
	case a.DestructiveHint != nil && !*a.DestructiveHint:
		return Write
	default:
		return Destructive
	}
}

// Overrides wraps a profile with per-tool classifications that take
// precedence, for upstreams whose own hints are wrong or missing.
type Overrides struct {
	Base  Profile
	Tools map[string]Class
}

// Classify implements Profile.
func (o Overrides) Classify(t *mcp.Tool) Class {
	if c, ok := o.Tools[t.Name]; ok {
		return c
	}
	return o.Base.Classify(t)
}
