package render

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/brian-schoonmaker/writ/internal/policy"
	"github.com/brian-schoonmaker/writ/internal/upstream"
)

// Resolver finds what a tool call targets and looks up its environment with
// Render's read-only tools, using the gateway's credentials. Most tools name a
// service (serviceId); those for logs, metrics, and databases name services,
// Postgres databases, or Key Value stores. Results are cached for TTL; failures
// aren't cached, and they produce an unresolved resource so policy can deny
// rather than guess.
//
// Some of Render's destructive tools don't name a service: approve_blueprint
// and update_blueprint change every service in a blueprint, cancel_flow_run
// and create_workflow_version act on workflows. Render offers no lookup from
// those to an environment, so they get an unresolved resource too. A serviceId
// the agent adds to such a call says nothing about what the call changes, so it
// only counts for tools that the catalog says take one.
type Resolver struct {
	TTL time.Duration

	mu    sync.Mutex
	cache map[string]cached
	now   func() time.Time
}

type cached struct {
	res     policy.Resource
	expires time.Time
}

// NewResolver returns a Resolver that caches lookups for ttl.
func NewResolver(ttl time.Duration) *Resolver {
	return &Resolver{TTL: ttl, cache: map[string]cached{}, now: time.Now}
}

// maxTargets is the most targets looked up for one call. The agent chooses how
// many it names, and each may cost Render a request.
const maxTargets = 20

// lookups says how to look up each kind of target: the tool, and its argument.
var lookups = map[string]struct{ tool, param string }{
	"service":   {"get_service", "serviceId"},
	"postgres":  {"get_postgres", "postgresId"},
	"key_value": {"get_key_value", "keyValueId"},
}

// Resolve implements policy.Resolver.
func (r *Resolver) Resolve(ctx context.Context, l policy.Lookup) []policy.Resource {
	targets := targetsOf(l)
	if len(targets) == 0 {
		return untargeted(l)
	}
	if more := len(targets) - maxTargets; more > 0 {
		targets = append(targets[:maxTargets], policy.Resource{
			Type: "resource", ID: fmt.Sprintf("(%d more)", more), Error: fmt.Sprintf("Writ looks up at most %d targets of a call", maxTargets),
		})
	}
	for i, t := range targets {
		if t.Error == "" {
			targets[i] = r.lookup(ctx, l, t)
		}
	}
	return targets
}

// targetsOf lists what a call names, before any of it is looked up. Only
// arguments the catalog says the tool takes count.
func targetsOf(l policy.Lookup) []policy.Resource {
	e, ok := entry(l.Tool.Name)
	if !ok {
		return nil
	}
	var out []policy.Resource
	for _, kind := range []string{"service", "postgres", "key_value"} {
		param := lookups[kind].param
		if id, _ := l.Args[param].(string); id != "" && e.takes(param) {
			out = append(out, policy.Resource{Type: kind, ID: id})
		}
	}
	if id, _ := l.Args["resourceId"].(string); id != "" && e.takes("resourceId") {
		out = append(out, byID(id))
	}
	if ids, _ := l.Args["resource"].([]any); e.takes("resource") {
		seen := map[string]bool{}
		for _, v := range ids {
			id, ok := v.(string)
			if !ok || id == "" {
				out = append(out, policy.Resource{Type: "resource", ID: "(none)", Error: "the call names a resource without an ID"})
				continue
			}
			if !seen[id] {
				seen[id] = true
				out = append(out, byID(id))
			}
		}
	}
	return out
}

// byID tells from its prefix what an ID is for, as arguments that take any kind
// of resource need.
func byID(id string) policy.Resource {
	prefix, _, _ := strings.Cut(id, "-")
	switch prefix {
	case "srv", "crn":
		return policy.Resource{Type: "service", ID: id}
	case "dpg":
		return policy.Resource{Type: "postgres", ID: id}
	case "red":
		return policy.Resource{Type: "key_value", ID: id}
	}
	return policy.Resource{Type: "resource", ID: id, Error: "Writ can't look up the environment of this kind of resource"}
}

// lookup fills in a target's name and environment.
func (r *Resolver) lookup(ctx context.Context, l policy.Lookup, res policy.Resource) policy.Resource {
	key := res.Type + " " + res.ID
	if !l.Fresh {
		if found, ok := r.lookupCache(key); ok {
			return found
		}
	}

	// The error ends up in the audit log and in approval requests, so it
	// doesn't quote Render. The agent can call the tool to see more.
	how := lookups[res.Type]
	out, err := l.Call(ctx, how.tool, map[string]any{how.param: res.ID})
	switch {
	case err != nil:
		res.Error = how.tool + " failed: " + upstream.Cause(err)
	case out.IsError:
		res.Error = how.tool + " returned an error"
	default:
		var found struct {
			ID            string `json:"id"`
			Name          string `json:"name"`
			EnvironmentID string `json:"environmentId"`
		}
		if err := json.Unmarshal([]byte(jsonObject(upstream.Text(out))), &found); err != nil || found.ID != res.ID {
			res.Error = fmt.Sprintf("unexpected %s response for %s", how.tool, res.ID)
			break
		}
		res.Name, res.EnvironmentID, res.Resolved = found.Name, found.EnvironmentID, true
		r.store(key, res)
	}
	return res
}

// entry is the catalog's entry for a tool.
func entry(tool string) (CatalogEntry, bool) {
	c, err := LoadCatalog()
	if err != nil {
		return CatalogEntry{}, false
	}
	for _, e := range c.Tools {
		if e.Name == tool {
			return e, true
		}
	}
	return CatalogEntry{}, false
}

// takesService reports whether a tool acts on the service its serviceId names.
func takesService(tool string) bool {
	e, ok := entry(tool)
	return ok && e.takes("serviceId")
}

// untargeted describes a call that names no target: nothing for reads and
// for tools that only add something new, an unknown target for the rest.
func untargeted(l policy.Lookup) []policy.Resource {
	if l.Tool.Class != policy.Destructive {
		return []policy.Resource{}
	}
	res := policy.Resource{Type: "service", ID: "(none)", Error: "the call names no serviceId"}
	if _, ok := l.Args["serviceId"]; ok && !takesService(l.Tool.Name) {
		res.Error = "Writ doesn't know this tool to act on the service that serviceId names"
	}
	if id, ok := l.Args["blueprintId"].(string); ok && id != "" {
		res = policy.Resource{Type: "blueprint", ID: id, Error: "Render can't say which environments a blueprint changes"}
	}
	return []policy.Resource{res}
}

func (r *Resolver) lookupCache(key string) (policy.Resource, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	c, ok := r.cache[key]
	if !ok || r.now().After(c.expires) {
		return policy.Resource{}, false
	}
	return c.res, true
}

func (r *Resolver) store(key string, res policy.Resource) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.cache[key] = cached{res: res, expires: r.now().Add(r.TTL)}
}

// jsonObject trims text Render may add around a JSON object.
func jsonObject(s string) string {
	start, end := strings.Index(s, "{"), strings.LastIndex(s, "}")
	if start < 0 || end < start {
		return s
	}
	return s[start : end+1]
}
