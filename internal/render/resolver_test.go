package render_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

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

func TestResolverLooksUpEnvironment(t *testing.T) {
	f := &fakeCall{services: map[string]string{
		"srv-1": `{"id":"srv-1","name":"api","environmentId":"evm-prod","type":"web_service"}`,
	}}
	r := render.NewResolver(time.Minute)
	got := r.Resolve(context.Background(), "trigger_deploy", map[string]any{"serviceId": "srv-1"}, f.call)
	if len(got) != 1 || !got[0].Resolved || got[0].EnvironmentID != "evm-prod" || got[0].Name != "api" || got[0].Type != "service" {
		t.Fatalf("got %+v", got)
	}
}

func TestResolverCaches(t *testing.T) {
	f := &fakeCall{services: map[string]string{"srv-1": `{"id":"srv-1","environmentId":"evm-a"}`}}
	r := render.NewResolver(time.Minute)
	for range 3 {
		r.Resolve(context.Background(), "trigger_deploy", map[string]any{"serviceId": "srv-1"}, f.call)
	}
	if f.calls != 1 {
		t.Fatalf("want 1 lookup within the TTL, got %d", f.calls)
	}
}

func TestResolverFailuresAreUnresolvedAndNotCached(t *testing.T) {
	f := &fakeCall{services: map[string]string{}}
	r := render.NewResolver(time.Minute)
	for range 2 {
		got := r.Resolve(context.Background(), "trigger_deploy", map[string]any{"serviceId": "srv-gone"}, f.call)
		if len(got) != 1 || got[0].Resolved || got[0].Error != "service not found" {
			t.Fatalf("got %+v", got)
		}
	}
	if f.calls != 2 {
		t.Errorf("failures must not be cached: %d lookups", f.calls)
	}

	f.err = errors.New("connection refused")
	got := r.Resolve(context.Background(), "trigger_deploy", map[string]any{"serviceId": "srv-x"}, f.call)
	if got[0].Resolved || got[0].Error != "connection refused" {
		t.Errorf("transport error: %+v", got)
	}
}

func TestResolverRejectsMismatchedResponse(t *testing.T) {
	f := &fakeCall{services: map[string]string{"srv-1": `{"id":"srv-other","environmentId":"evm-a"}`}}
	got := render.NewResolver(time.Minute).Resolve(context.Background(), "x", map[string]any{"serviceId": "srv-1"}, f.call)
	if got[0].Resolved {
		t.Fatalf("a response for a different service must not resolve: %+v", got)
	}
}

func TestResolverIgnoresCallsWithoutService(t *testing.T) {
	f := &fakeCall{}
	got := render.NewResolver(time.Minute).Resolve(context.Background(), "list_services", map[string]any{}, f.call)
	if len(got) != 0 || f.calls != 0 {
		t.Fatalf("got %+v after %d calls", got, f.calls)
	}
}
