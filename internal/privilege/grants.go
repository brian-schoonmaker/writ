package privilege

import (
	"slices"
	"sort"
	"strings"

	"github.com/brian-schoonmaker/writ/internal/identity"
)

// grants are an agent's scopes on one upstream, without any that another
// already covers.
type grants []identity.Scope

// scopesOn picks what applies to upstream. "*" becomes that upstream's own
// widest scope, so that what is suggested names it.
func scopesOn(upstream string, scopes []string) grants {
	var g grants
	for _, s := range scopes {
		sc, err := identity.ParseScope(s)
		if err != nil {
			continue
		}
		if sc.Upstream == "*" {
			sc = identity.Scope{Upstream: upstream, Class: "destructive"}
		}
		if sc.Upstream == upstream && (sc.Tool != "" || sc.Level() > 0) {
			g = g.with(sc)
		}
	}
	return g
}

// with adds s, unless something covers it already, and drops what it covers.
func (g grants) with(s identity.Scope) grants {
	if g.cover(s) {
		return g
	}
	return append(slices.DeleteFunc(slices.Clone(g), s.Covers), s)
}

func (g grants) cover(s identity.Scope) bool {
	return slices.ContainsFunc(g, func(have identity.Scope) bool { return have.Covers(s) })
}

func (g grants) covers(other grants) bool {
	return !slices.ContainsFunc(other, func(s identity.Scope) bool { return !g.cover(s) })
}

// level is the highest class of tool granted as a class.
func (g grants) level() int {
	best := 0
	for _, s := range g {
		best = max(best, s.Level())
	}
	return best
}

func (g grants) namesTools() bool {
	return slices.ContainsFunc(g, func(s identity.Scope) bool { return s.Tool != "" })
}

// narrowed is what would still allow the tools used (by level): scopes for
// tools that were used, and scopes for classes no higher than the rest needed.
// It never allows anything g doesn't.
func (g grants) narrowed(used map[string]int) grants {
	class := 0 // the highest that no scope names the tool of
	for tool, level := range used {
		if !slices.ContainsFunc(g, func(s identity.Scope) bool { return s.Tool == tool }) {
			class = max(class, level)
		}
	}
	var out grants
	for _, s := range g {
		_, wasUsed := used[s.Tool]
		switch {
		case s.Tool != "" && wasUsed:
			out = out.with(s)
		case s.Tool == "" && class > 0:
			if s.Level() > class {
				s.Class = names[class]
			}
			out = out.with(s)
		}
	}
	return out
}

// byTool lists scopes for exactly the tools used, in the environments g allows
// them in. It is empty if g has no scope for a whole class to replace.
func (g grants) byTool(used map[string]int) []string {
	if g.level() == 0 {
		return nil
	}
	var out grants
	for tool, level := range used {
		for _, s := range g {
			if s.Tool != tool && s.Level() < level {
				continue
			}
			exact := identity.Scope{Upstream: s.Upstream, Tool: tool, Environment: s.Environment}
			if _, err := identity.ParseScope(exact.String()); err != nil {
				return nil // a name that scopes can't have
			}
			out = out.with(exact)
		}
	}
	return out.strings()
}

func (g grants) strings() []string {
	out := make([]string, len(g))
	for i, s := range g {
		out[i] = s.String()
	}
	sort.Strings(out)
	return out
}

// String sums up what is granted, e.g. "read, 2 tools (only staging)".
func (g grants) String() string {
	var parts, envs []string
	if l := g.level(); l > 0 {
		parts = append(parts, names[l])
	}
	tools := map[string]bool{}
	everywhere := false
	for _, s := range g {
		if s.Tool != "" {
			tools[s.Tool] = true
		}
		everywhere = everywhere || s.Environment == ""
		envs = appendNew(envs, s.Environment)
	}
	if len(tools) > 0 {
		parts = append(parts, plural(len(tools), "tool"))
	}
	if len(parts) == 0 {
		return names[0]
	}
	out := strings.Join(parts, ", ")
	if !everywhere {
		sort.Strings(envs)
		out += " (only " + strings.Join(envs, ", ") + ")"
	}
	return out
}
