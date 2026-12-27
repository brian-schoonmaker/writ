package gateway_test

import (
	"context"
	"errors"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/brian-schoonmaker/writ/internal/gateway"
	"github.com/brian-schoonmaker/writ/internal/policy"
)

type hiding struct {
	hidden map[string][]string
	err    error
	asked  policy.ListInput
}

func (h *hiding) HiddenTools(_ context.Context, in policy.ListInput) (map[string][]string, error) {
	h.asked = in
	return h.hidden, h.err
}

func TestListLeavesOutWhatPolicyHides(t *testing.T) {
	up := newChanging(destructive("wipe", "Deletes everything."), readOnly("look", "Looks."))
	gw := gateway.New(up, quiet)
	f := &hiding{hidden: map[string][]string{"wipe": {"no"}}}
	gw.FilterTools(f)
	agent := agentOf(t, gw)

	res, err := agent.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Tools) != 1 || res.Tools[0].Name != "look" {
		t.Errorf("shown: %+v", res.Tools)
	}
	if c := f.asked; len(c.Tools) != 2 || c.Client != "test-agent/1.2" || c.Agent != nil || c.Upstream != up.Name() {
		t.Errorf("policy was asked %+v", c)
	}
	for _, tool := range f.asked.Tools {
		if want := map[string]policy.Class{"wipe": policy.Destructive, "look": policy.Read}[tool.Name]; tool.Class != want {
			t.Errorf("%s: class %s", tool.Name, tool.Class)
		}
	}

	// All of them, when the policy can't say.
	f.hidden, f.err = nil, errors.New("no such rule")
	if l := listTools(t, agent); len(l) != 2 {
		t.Errorf("shown: %v", l)
	}

	// Held tools aren't policy's to show.
	f.err = nil
	up.set(destructive("wipe", "Deletes everything, honest."), readOnly("look", "Looks."))
	if err := gw.Sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	if l := listTools(t, agent); len(l) != 1 || len(f.asked.Tools) != 1 {
		t.Errorf("shown: %v; policy was asked about %v", l, f.asked.Tools)
	}
}

// Agents see different lists, so a cache between them and the gateway mustn't
// share one.
func TestListIsPrivate(t *testing.T) {
	gw := gateway.New(newChanging(readOnly("look", "Looks.")), quiet)
	var scope string
	gw.Server().AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			res, err := next(ctx, method, req)
			if l, ok := res.(*mcp.ListToolsResult); ok {
				scope = l.CacheScope
			}
			return res, err
		}
	})
	listTools(t, agentOf(t, gw))
	if scope != "private" {
		t.Errorf("cache scope %q", scope)
	}
}
