package main

import (
	"testing"

	"github.com/brian-schoonmaker/writ/internal/e2e"
)

func TestServeLimitsAgents(t *testing.T) {
	t.Parallel()
	args := []string{"-upstream-name", "fake", "-upstream-url", fakeUpstream(t), "-policy-config", servePolicy(t).config}
	g := serveGateway(t, nil, append(args, "-agent-calls-per-minute", "1")...)
	agent := e2e.Connect(t, g.mcp, g.issue(t, "-agent", "looper", "-scope", "fake:read"))
	agent.MustCall(t, "list_items", "")
	agent.MustFail(t, "list_items", "", "too many calls: the limit is 1 a minute for looper")
	e2e.Contains(t, g.log.String(), "over the call limit", "caller=looper")
	e2e.Contains(t, g.ok(t, "audit", "tail", "-url", g.admin), "too many calls")

	if out := writ(t, t.TempDir(), nil, append([]string{"serve", "-agent-waiting-approvals", "-1"}, args...)...); out.code == 0 {
		t.Errorf("a negative limit: %+v", out)
	} else {
		e2e.Contains(t, out.stderr, "limits can't be negative")
	}
}
