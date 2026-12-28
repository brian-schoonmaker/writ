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

// Resolver finds the Render service a tool call targets (its serviceId
// argument) and looks up the service's environment with Render's read-only
// get_service tool, using the gateway's credentials. Results are cached for
// TTL; failures aren't cached, and they produce an unresolved resource so
// policy can deny rather than guess.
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

// Resolve implements policy.Resolver.
func (r *Resolver) Resolve(ctx context.Context, l policy.Lookup) []policy.Resource {
	id, ok := l.Args["serviceId"].(string)
	if !ok || id == "" || !takesService(l.Tool.Name) {
		return untargeted(l)
	}
	if !l.Fresh {
		if res, ok := r.lookupCache(id); ok {
			return []policy.Resource{res}
		}
	}

	// The error ends up in the audit log and in approval requests, so it
	// doesn't quote Render. The agent can call get_service to see more.
	res := policy.Resource{Type: "service", ID: id}
	out, err := l.Call(ctx, "get_service", map[string]any{"serviceId": id})
	switch {
	case err != nil:
		res.Error = "get_service failed: " + upstream.Cause(err)
	case out.IsError:
		res.Error = "get_service returned an error"
	default:
		var svc struct {
			ID            string `json:"id"`
			Name          string `json:"name"`
			EnvironmentID string `json:"environmentId"`
		}
		if err := json.Unmarshal([]byte(jsonObject(upstream.Text(out))), &svc); err != nil || svc.ID != id {
			res.Error = fmt.Sprintf("unexpected get_service response for %s", id)
			break
		}
		res.Name, res.EnvironmentID, res.Resolved = svc.Name, svc.EnvironmentID, true
		r.store(id, res)
	}
	return []policy.Resource{res}
}

// takesService reports whether a tool acts on the service its serviceId names.
func takesService(tool string) bool {
	c, err := LoadCatalog()
	if err != nil {
		return false
	}
	for _, e := range c.Tools {
		if e.Name == tool {
			return e.takes("serviceId")
		}
	}
	return false
}

// untargeted describes a call that names no service: nothing for reads and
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

func (r *Resolver) lookupCache(id string) (policy.Resource, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	c, ok := r.cache[id]
	if !ok || r.now().After(c.expires) {
		return policy.Resource{}, false
	}
	return c.res, true
}

func (r *Resolver) store(id string, res policy.Resource) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.cache[id] = cached{res: res, expires: r.now().Add(r.TTL)}
}

// jsonObject trims text Render may add around a JSON object.
func jsonObject(s string) string {
	start, end := strings.Index(s, "{"), strings.LastIndex(s, "}")
	if start < 0 || end < start {
		return s
	}
	return s[start : end+1]
}
