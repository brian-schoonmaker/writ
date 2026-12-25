package gateway_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/brian-schoonmaker/writ/internal/audit"
	"github.com/brian-schoonmaker/writ/internal/fakeupstream"
	"github.com/brian-schoonmaker/writ/internal/gateway"
	"github.com/brian-schoonmaker/writ/internal/upstream"
)

// auditedGateway returns an agent session to a gateway in front of up that
// records to l.
func auditedGateway(t *testing.T, up upstream.Upstream, l audit.Log) *mcp.ClientSession {
	t.Helper()
	ctx := context.Background()
	gw := gateway.New(up, quiet)
	gw.EnableAudit(l)
	t.Cleanup(func() { _ = gw.Close() })
	if err := gw.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	st, ct := mcp.NewInMemoryTransports()
	if _, err := gw.Server().Connect(ctx, st, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test-agent", Version: "1.2"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

func openAudit(t *testing.T) *audit.SQLite {
	t.Helper()
	db, err := audit.Open(filepath.Join(t.TempDir(), "audit.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func TestAuditRecordsEveryCall(t *testing.T) {
	db := openAudit(t)
	cs := auditedGateway(t, inMemory{fakeupstream.NewServer(fakeupstream.NewStore())}, db)
	ctx := context.Background()

	_, _ = cs.CallTool(ctx, &mcp.CallToolParams{Name: "create_item", Arguments: map[string]any{"name": "gamma"}})
	_, _ = cs.CallTool(ctx, &mcp.CallToolParams{Name: "get_item", Arguments: map[string]any{"id": "nope"}})
	_, _ = cs.CallTool(ctx, &mcp.CallToolParams{Name: "drop_tables", Arguments: map[string]any{"password": "pw"}})

	events, err := db.List(ctx, audit.Query{})
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 3 {
		t.Fatalf("want 3 events, got %d: %+v", len(events), events)
	}
	want := []struct {
		tool    string
		outcome audit.Outcome
	}{
		{"create_item", audit.OK},
		{"get_item", audit.ToolError},
		{"drop_tables", audit.ProtocolError}, // unknown tools are recorded too
	}
	for i, w := range want {
		ev := events[i]
		if ev.Tool != w.tool || ev.Outcome != w.outcome {
			t.Errorf("event %d: tool=%s outcome=%s, want %s %s", i, ev.Tool, ev.Outcome, w.tool, w.outcome)
		}
		if ev.Upstream != "mem" || ev.Client != "test-agent/1.2" {
			t.Errorf("event %d: upstream=%q client=%q", i, ev.Upstream, ev.Client)
		}
	}
	if got := events[1].Error; got != "the tool returned an error (21 bytes, not recorded)" {
		t.Errorf("tool error: %q", got)
	}
	if got := events[2].Error; got != "JSON-RPC error -32602" {
		t.Errorf("protocol error: %q", got)
	}
	if strings.Contains(string(events[2].Args), "pw") {
		t.Errorf("password stored: %s", events[2].Args)
	}
}

func TestAuditRecordsUnavailableUpstream(t *testing.T) {
	db := openAudit(t)
	sw := &swappable{}
	sw.restart()
	ts := httptest.NewServer(sw)
	cs := auditedGateway(t, &upstream.HTTP{ID: "fake", Endpoint: ts.URL}, db)
	ts.Close()

	_, _ = cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "list_items"})

	events, _ := db.List(context.Background(), audit.Query{})
	if len(events) != 1 || events[0].Outcome != audit.Unavailable || events[0].Error == "" {
		t.Fatalf("want one unavailable event with an error, got %+v", events)
	}
}

// What an upstream says in an error can be sensitive, and so can its URL. The
// agent gets the first, as it would a result, and the audit log neither.
func TestUpstreamErrorsAreNotRecorded(t *testing.T) {
	const secret = "postgres://admin:hunter2@db"
	srv := mcp.NewServer(&mcp.Implementation{Name: "leaky"}, nil)
	srv.AddTool(&mcp.Tool{Name: "tool_error", InputSchema: map[string]any{"type": "object"}}, func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: secret}}}, nil
	})
	srv.AddTool(&mcp.Tool{Name: "protocol_error", InputSchema: map[string]any{"type": "object"}}, func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return nil, &jsonrpc.Error{Code: -32050, Message: secret}
	})
	var broken atomic.Bool // drops connections mid-request
	h := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, nil)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if broken.Load() {
			panic(http.ErrAbortHandler)
		}
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(ts.Close)
	db := openAudit(t)
	cs := auditedGateway(t, &upstream.HTTP{ID: "leaky", Endpoint: ts.URL + "/?key=url-secret"}, db)

	try := func(tool string) string {
		res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: tool})
		if err != nil {
			return err.Error()
		}
		return text(res)
	}
	for _, tool := range []string{"tool_error", "protocol_error"} {
		if got := try(tool); !strings.Contains(got, secret) {
			t.Errorf("%s: the agent got %q", tool, got)
		}
	}
	broken.Store(true)
	if got := try("tool_error"); strings.Contains(got, "url-secret") || !strings.Contains(got, `upstream "leaky"`) {
		t.Errorf("dropped connection: the agent got %q", got)
	}
	ts.Close()
	if got := try("tool_error"); strings.Contains(got, "url-secret") || !strings.Contains(got, `upstream "leaky"`) {
		t.Errorf("upstream down: the agent got %q", got)
	}

	events, err := db.List(context.Background(), audit.Query{})
	if err != nil || len(events) != 4 {
		t.Fatalf("%d events, %v", len(events), err)
	}
	for _, ev := range events {
		t.Logf("%s: %s: %s", ev.Tool, ev.Outcome, ev.Error)
		if ev.Error == "" || strings.Contains(ev.Error, "hunter2") || strings.Contains(ev.Error, "url-secret") {
			t.Errorf("%s (%s) recorded %q", ev.Tool, ev.Outcome, ev.Error)
		}
	}
}

// failingLog can't record anything.
type failingLog struct{ audit.Log }

func (failingLog) Begin(context.Context, *audit.Event) error { return errors.New("disk full") }

func TestAuditFailureBlocksTheCall(t *testing.T) {
	store := fakeupstream.NewStore()
	cs := auditedGateway(t, inMemory{fakeupstream.NewServer(store)}, failingLog{})

	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "create_item", Arguments: map[string]any{"name": "gamma"}})
	if err != nil {
		t.Fatal(err)
	}
	if !res.IsError || !strings.Contains(text(res), "audit log is unavailable") {
		t.Fatalf("want a refusal, got IsError=%v %q", res.IsError, text(res))
	}

	// The upstream must not have seen the call.
	direct := startGateway(t, inMemory{fakeupstream.NewServer(store)})
	list := call(t, direct, "list_items", nil)
	if strings.Contains(text(list), "gamma") {
		t.Fatal("call reached the upstream despite the audit failure")
	}
}
