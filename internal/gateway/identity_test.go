package gateway_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/brian-schoonmaker/writ/internal/audit"
	"github.com/brian-schoonmaker/writ/internal/fakeupstream"
	"github.com/brian-schoonmaker/writ/internal/gateway"
	"github.com/brian-schoonmaker/writ/internal/identity"
	"github.com/brian-schoonmaker/writ/internal/upstream"
)

// Over real HTTP, a verified token's identity reaches policy and the audit
// log; an anonymous caller has no agent.
func TestIdentityReachesPolicyAndAudit(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	iss, err := identity.Open(filepath.Join(dir, "signing.key"), filepath.Join(dir, "tokens.db"), "writ:mem")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = iss.Close() })

	db := openAudit(t)
	engine := &recordingEngine{}
	gw := gateway.New(inMemory{fakeupstream.NewServer(fakeupstream.NewStore())}, quiet)
	gw.EnableAudit(db)
	gw.EnablePolicy(engine)
	t.Cleanup(func() { _ = gw.Close() })
	if err := gw.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(iss.Middleware(mcp.NewStreamableHTTPHandler(
		func(*http.Request) *mcp.Server { return gw.Server() }, nil)))
	t.Cleanup(ts.Close)

	tok, rec, err := iss.Issue(ctx, identity.Grant{Agent: "deploy-bot", OnBehalfOf: "alice", Task: "t1", Scopes: []string{"mem:write"}})
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("WRIT_TEST_AGENT_TOKEN", tok)
	agent, err := (&upstream.HTTP{ID: "agent", Endpoint: ts.URL, Credentials: upstream.EnvToken{Var: "WRIT_TEST_AGENT_TOKEN"}}).Connect(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = agent.Close() })
	call(t, agent, "create_item", map[string]any{"name": "x"})

	a := engine.last.Agent
	if a == nil || a.ID != "deploy-bot" || a.OnBehalfOf != "alice" || a.Task != "t1" || a.TokenID != rec.ID || a.Scopes[0] != "mem:write" {
		t.Fatalf("policy input agent: %+v", a)
	}
	if engine.last.Session == "" {
		t.Error("HTTP sessions should have an ID")
	}

	anon, err := (&upstream.HTTP{ID: "anon", Endpoint: ts.URL}).Connect(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = anon.Close() })
	call(t, anon, "list_items", nil)
	if engine.last.Agent != nil {
		t.Errorf("anonymous call has agent %+v", engine.last.Agent)
	}

	events, _ := db.List(ctx, audit.Query{})
	if len(events) != 2 || events[0].Agent != "deploy-bot" || events[0].OnBehalfOf != "alice" || events[0].TokenID != rec.ID || events[1].Agent != "" {
		t.Fatalf("audit: %+v", events)
	}
}
