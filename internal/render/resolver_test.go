package render_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/brian-schoonmaker/writ/internal/policy"
	"github.com/brian-schoonmaker/writ/internal/render"
)

// fakeCall answers get_service from a fixed table and counts calls.
type fakeCall struct {
	services map[string]string // id -> get_service JSON text
	calls    int
	err      error
}

func (f *fakeCall) call(_ context.Context, tool string, args map[string]any) (*mcp.CallToolResult, error) {
	f.calls++
	if f.err != nil {
		return nil, f.err
	}
	if tool != "get_service" {
		return nil, errors.New("unexpected tool " + tool)
	}
	text, ok := f.services[args["serviceId"].(string)]
	if !ok {
		return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: "service not found"}}}, nil
	}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text}}}, nil
}

// lookup is a call to one of Render's tools, classified as the gateway does.
func lookup(t *testing.T, tool string, args map[string]any, f *fakeCall) policy.Lookup {
	t.Helper()
	c, err := render.LoadCatalog()
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range c.Tools {
		if e.Name == tool {
			return policy.Lookup{Tool: policy.ToolInput{Name: tool, Class: render.Profile().Classify(e.Tool())}, Args: args, Call: f.call}
		}
	}
	t.Fatalf("no tool %q in the catalog", tool)
	return policy.Lookup{}
}

func TestResolverLooksUpEnvironment(t *testing.T) {
	f := &fakeCall{services: map[string]string{
		"srv-1": `{"id":"srv-1","name":"api","environmentId":"evm-prod","type":"web_service"}`,
	}}
	r := render.NewResolver(time.Minute)
	got := r.Resolve(context.Background(), lookup(t, "trigger_deploy", map[string]any{"serviceId": "srv-1"}, f))
	if len(got) != 1 || !got[0].Resolved || got[0].EnvironmentID != "evm-prod" || got[0].Name != "api" || got[0].Type != "service" {
		t.Fatalf("got %+v", got)
	}
}

func TestResolverCaches(t *testing.T) {
	f := &fakeCall{services: map[string]string{"srv-1": `{"id":"srv-1","environmentId":"evm-a"}`}}
	r := render.NewResolver(time.Minute)
	for range 3 {
		r.Resolve(context.Background(), lookup(t, "trigger_deploy", map[string]any{"serviceId": "srv-1"}, f))
	}
	if f.calls != 1 {
		t.Fatalf("want 1 lookup within the TTL, got %d", f.calls)
	}
}

func TestResolverFreshSkipsTheCache(t *testing.T) {
	f := &fakeCall{services: map[string]string{"srv-1": `{"id":"srv-1","environmentId":"evm-staging"}`}}
	r := render.NewResolver(time.Minute)
	l := lookup(t, "trigger_deploy", map[string]any{"serviceId": "srv-1"}, f)
	r.Resolve(context.Background(), l)

	f.services["srv-1"] = `{"id":"srv-1","environmentId":"evm-production"}`
	l.Fresh = true
	if got := r.Resolve(context.Background(), l); got[0].EnvironmentID != "evm-production" {
		t.Fatalf("a fresh lookup must see the move to production: %+v", got)
	}
}

func TestResolverFailuresAreUnresolvedAndNotCached(t *testing.T) {
	f := &fakeCall{services: map[string]string{}}
	r := render.NewResolver(time.Minute)
	for range 2 {
		got := r.Resolve(context.Background(), lookup(t, "trigger_deploy", map[string]any{"serviceId": "srv-gone"}, f))
		if len(got) != 1 || got[0].Resolved || got[0].Error != "get_service returned an error" {
			t.Fatalf("got %+v", got)
		}
	}
	if f.calls != 2 {
		t.Errorf("failures must not be cached: %d lookups", f.calls)
	}

	f.err = errors.New("Post \"https://mcp.example/?key=s3cret\": EOF")
	got := r.Resolve(context.Background(), lookup(t, "trigger_deploy", map[string]any{"serviceId": "srv-x"}, f))
	if got[0].Resolved || got[0].Error != "get_service failed: the request failed" {
		t.Errorf("transport error: %+v", got)
	}
}

func TestResolverRejectsMismatchedResponse(t *testing.T) {
	f := &fakeCall{services: map[string]string{"srv-1": `{"id":"srv-other","environmentId":"evm-a"}`}}
	got := render.NewResolver(time.Minute).Resolve(context.Background(), lookup(t, "trigger_deploy", map[string]any{"serviceId": "srv-1"}, f))
	if got[0].Resolved {
		t.Fatalf("a response for a different service must not resolve: %+v", got)
	}
}

func TestResolverIgnoresCallsWithoutService(t *testing.T) {
	f := &fakeCall{}
	got := render.NewResolver(time.Minute).Resolve(context.Background(), lookup(t, "list_services", map[string]any{}, f))
	if len(got) != 0 || f.calls != 0 {
		t.Fatalf("got %+v after %d calls", got, f.calls)
	}
}

// Every destructive tool must give policy something to judge. With no
// target, "protected environments" silently wouldn't apply.
func TestDestructiveCallsAlwaysHaveATarget(t *testing.T) {
	c, err := render.LoadCatalog()
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeCall{}
	for _, e := range c.Tools {
		if render.Profile().Classify(e.Tool()) != policy.Destructive {
			continue
		}
		for _, args := range []map[string]any{
			{}, {"serviceId": ""}, {"serviceId": 7}, {"serviceid": "srv-1"}, {"blueprintId": "exs-1"},
		} {
			got := render.NewResolver(time.Minute).Resolve(context.Background(), lookup(t, e.Name, args, f))
			if len(got) != 1 || got[0].Resolved || got[0].Error == "" {
				t.Errorf("%s %v: want one unresolved target, got %+v", e.Name, args, got)
			}
		}
	}
}

// An argument the tool doesn't take says nothing about what the call changes.
func TestServiceOnlyCountsForToolsThatTakeOne(t *testing.T) {
	c, err := render.LoadCatalog()
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeCall{services: map[string]string{"srv-1": `{"id":"srv-1","environmentId":"evm-staging"}`}}
	var others []string
	for _, e := range c.Tools {
		if render.Profile().Classify(e.Tool()) != policy.Destructive || slices.Contains(e.Required(), "serviceId") {
			continue
		}
		others = append(others, e.Name)
		for _, args := range []map[string]any{{"serviceId": "srv-1"}, {"serviceId": "srv-1", "blueprintId": "exs-1"}} {
			got := render.NewResolver(time.Minute).Resolve(t.Context(), lookup(t, e.Name, args, f))
			if len(got) != 1 || got[0].Resolved || got[0].Error == "" {
				t.Errorf("%s %v: want one unresolved target, got %+v", e.Name, args, got)
			}
		}
	}
	if !slices.Contains(others, "approve_blueprint") || !slices.Contains(others, "cancel_flow_run") {
		t.Errorf("only checked %v", others)
	}

	// Nor for a tool the catalog doesn't have.
	l := policy.Lookup{Tool: policy.ToolInput{Name: "brand_new", Class: policy.Destructive}, Args: map[string]any{"serviceId": "srv-1"}, Call: f.call}
	if got := render.NewResolver(time.Minute).Resolve(t.Context(), l); len(got) != 1 || got[0].Resolved {
		t.Errorf("unknown tool: %+v", got)
	}
	if f.calls != 0 {
		t.Errorf("%d lookups", f.calls)
	}
}
