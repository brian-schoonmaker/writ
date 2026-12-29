package identity

import (
	"fmt"
	"regexp"
)

// Scope is one thing a token allows on an upstream: tools up to a class, or one
// tool; anywhere, or only on targets in one environment. The policy
// (policies/writ/authz.rego) decides calls by the same rules.
type Scope struct {
	Upstream    string // "*" for every upstream, and then Class is "*" too
	Class       string // read, write, destructive, or "*"; "" if Tool is set
	Tool        string
	Environment string // "" for anywhere
}

// The characters of a tool's name are those that MCP recommends.
var scopeRE = regexp.MustCompile(`^(?:\*|([a-z0-9_-]+)(?::(\*|read|write|destructive|unknown)|/([A-Za-z0-9_./-]{1,128}))(?:@([A-Za-z0-9._-]{1,64}))?)$`)

// ParseScope reads a scope such as render:read or render/list_logs@staging.
func ParseScope(s string) (Scope, error) {
	m := scopeRE.FindStringSubmatch(s)
	if m == nil {
		return Scope{}, fmt.Errorf("invalid scope %q (want <upstream>:<read|write|destructive|*> or <upstream>/<tool>, each optionally with @<environment>, or *)", s)
	}
	if s == "*" {
		return Scope{Upstream: "*", Class: "*"}, nil
	}
	return Scope{Upstream: m[1], Class: m[2], Tool: m[3], Environment: m[4]}, nil
}

func (s Scope) String() string {
	out := s.Upstream + ":" + s.Class
	switch {
	case s.Upstream == "*":
		return "*"
	case s.Tool != "":
		out = s.Upstream + "/" + s.Tool
	}
	if s.Environment != "" {
		out += "@" + s.Environment
	}
	return out
}

// Level orders classes: each includes the ones below it. It is 0 for a scope
// that names a tool.
func (s Scope) Level() int {
	return map[string]int{"read": 1, "write": 2, "destructive": 3, "*": 3}[s.Class]
}

// Covers reports whether s allows everything that o does. What class a tool has
// isn't known here, so only a scope for every class covers one that names a
// tool.
func (s Scope) Covers(o Scope) bool {
	if s.Upstream != "*" && (s.Upstream != o.Upstream || (s.Environment != "" && s.Environment != o.Environment)) {
		return false
	}
	if o.Tool != "" {
		return s.Tool == o.Tool || s.Level() == 3
	}
	return o.Level() > 0 && s.Level() >= o.Level()
}

// Covers reports whether one of the granted scopes allows everything that the
// requested one does.
func Covers(granted []string, requested string) bool {
	want, err := ParseScope(requested)
	if err != nil {
		return false
	}
	for _, g := range granted {
		if have, err := ParseScope(g); err == nil && have.Covers(want) {
			return true
		}
	}
	return false
}
