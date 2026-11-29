package render

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/brian-schoonmaker/writ/internal/policy"
)

// Resolver finds the Render service a tool call targets (its serviceId
// argument) and looks up the service's environment with Render's read-only
// get_service tool, using the gateway's credentials. Results are cached for
// TTL; failures aren't cached, and they produce an unresolved resource so
// policy can deny rather than guess.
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
func (r *Resolver) Resolve(ctx context.Context, _ string, args map[string]any, call policy.CallFunc) []policy.Resource {
	id, ok := args["serviceId"].(string)
	if !ok || id == "" {
		return []policy.Resource{}
	}
	if res, ok := r.lookupCache(id); ok {
		return []policy.Resource{res}
	}

	res := policy.Resource{Type: "service", ID: id}
	out, err := call(ctx, "get_service", map[string]any{"serviceId": id})
	switch {
	case err != nil:
		res.Error = err.Error()
	case out.IsError:
		res.Error = firstText(out)
	default:
		var svc struct {
			ID            string `json:"id"`
			Name          string `json:"name"`
			EnvironmentID string `json:"environmentId"`
		}
		if err := json.Unmarshal([]byte(jsonObject(firstText(out))), &svc); err != nil || svc.ID != id {
			res.Error = fmt.Sprintf("unexpected get_service response for %s", id)
			break
		}
		res.Name, res.EnvironmentID, res.Resolved = svc.Name, svc.EnvironmentID, true
		r.store(id, res)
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

func firstText(res *mcp.CallToolResult) string {
	for _, c := range res.Content {
		if t, ok := c.(*mcp.TextContent); ok {
			return t.Text
		}
	}
	return ""
}

// jsonObject trims text Render may add around a JSON object.
func jsonObject(s string) string {
	start, end := strings.Index(s, "{"), strings.LastIndex(s, "}")
	if start < 0 || end < start {
		return s
	}
	return s[start : end+1]
}
