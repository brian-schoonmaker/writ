package gateway_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/brian-schoonmaker/writ/internal/fakeupstream"
	"github.com/brian-schoonmaker/writ/internal/gateway"
	"github.com/brian-schoonmaker/writ/internal/upstream"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

// inMemory is an Upstream backed by an in-process MCP server.
type inMemory struct{ srv *mcp.Server }

func (u inMemory) Name() string { return "mem" }

func (u inMemory) Connect(ctx context.Context) (*mcp.ClientSession, error) {
	st, ct := mcp.NewInMemoryTransports()
	if _, err := u.srv.Connect(ctx, st, nil); err != nil {
		return nil, err
	}
	return mcp.NewClient(&mcp.Implementation{Name: "writ-test"}, nil).Connect(ctx, ct, nil)
}

// startGateway starts a gateway in front of up and connects an agent to it.
func startGateway(t *testing.T, up upstream.Upstream) *mcp.ClientSession {
	t.Helper()
	return agentOf(t, gateway.New(up, quiet))
}

// agentOf syncs gw and connects an agent to it.
func agentOf(t *testing.T, gw *gateway.Gateway) *mcp.ClientSession {
	t.Helper()
	t.Cleanup(func() { _ = gw.Close() })
	ctx := context.Background()
	if err := gw.Sync(ctx); err != nil {
		t.Fatalf("sync: %v", err)
	}
	st, ct := mcp.NewInMemoryTransports()
	if _, err := gw.Server().Connect(ctx, st, nil); err != nil {
		t.Fatalf("gateway connect: %v", err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test-agent", Version: "1.2"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatalf("agent connect: %v", err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

func listTools(t *testing.T, cs *mcp.ClientSession) map[string]string {
	t.Helper()
	out := map[string]string{}
	for tool, err := range cs.Tools(context.Background(), nil) {
		if err != nil {
			t.Fatalf("list tools: %v", err)
		}
		b, _ := json.Marshal(tool)
		out[tool.Name] = string(b)
	}
	return out
}

func call(t *testing.T, cs *mcp.ClientSession, name string, args map[string]any) *mcp.CallToolResult {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: protocol error: %v", name, err)
	}
	return res
}

func text(res *mcp.CallToolResult) string {
	var b strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	return b.String()
}

func TestMirrorsUpstreamToolsExactly(t *testing.T) {
	up := inMemory{fakeupstream.NewServer(fakeupstream.NewStore())}

	direct, err := up.Connect(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = direct.Close() })
	want := listTools(t, direct)

	got := listTools(t, startGateway(t, up))
	if len(got) != len(want) {
		t.Fatalf("gateway lists %d tools, upstream %d", len(got), len(want))
	}
	for name, w := range want {
		if got[name] != w {
			t.Errorf("tool %s differs:\n gateway:  %s\n upstream: %s", name, got[name], w)
		}
	}
}

func TestForwardsCallsAndResults(t *testing.T) {
	cs := startGateway(t, inMemory{fakeupstream.NewServer(fakeupstream.NewStore())})

	created := call(t, cs, "create_item", map[string]any{"name": "gamma"})
	if created.IsError {
		t.Fatalf("create_item: %s", text(created))
	}
	var item fakeupstream.Item
	b, _ := json.Marshal(created.StructuredContent)
	_ = json.Unmarshal(b, &item)
	if item.Name != "gamma" {
		t.Fatalf("structured content not forwarded: %s", b)
	}

	got := call(t, cs, "get_item", map[string]any{"id": item.ID})
	if got.IsError || !strings.Contains(text(got), "gamma") {
		t.Fatalf("get_item through gateway: %s", text(got))
	}
}

func TestToolErrorsPassThrough(t *testing.T) {
	cs := startGateway(t, inMemory{fakeupstream.NewServer(fakeupstream.NewStore())})
	res := call(t, cs, "get_item", map[string]any{"id": "nope"})
	if !res.IsError || !strings.Contains(text(res), `item "nope" not found`) {
		t.Fatalf("want the upstream's tool error, got IsError=%v %q", res.IsError, text(res))
	}
}

func TestUnknownToolIsProtocolError(t *testing.T) {
	cs := startGateway(t, inMemory{fakeupstream.NewServer(fakeupstream.NewStore())})
	_, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "no_such_tool"})
	if err == nil {
		t.Fatal("want a protocol error for an unknown tool")
	}
}

// swappable lets a test "restart" an HTTP upstream: new handler, new sessions,
// fresh state, same URL.
type swappable struct{ h atomic.Value }

func (s *swappable) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.h.Load().(http.Handler).ServeHTTP(w, r)
}

func (s *swappable) restart() {
	srv := fakeupstream.NewServer(fakeupstream.NewStore())
	s.h.Store(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, nil))
}

func TestReconnectsAfterUpstreamRestart(t *testing.T) {
	sw := &swappable{}
	sw.restart()
	ts := httptest.NewServer(sw)
	t.Cleanup(ts.Close)

	cs := startGateway(t, &upstream.HTTP{ID: "fake", Endpoint: ts.URL})
	if res := call(t, cs, "create_item", map[string]any{"name": "gamma"}); res.IsError {
		t.Fatalf("create_item: %s", text(res))
	}

	sw.restart() // the gateway's upstream session is now unknown to the server

	res := call(t, cs, "list_items", nil)
	if res.IsError {
		t.Fatalf("want transparent reconnect, got tool error: %s", text(res))
	}
	if strings.Contains(text(res), "gamma") {
		t.Fatalf("expected fresh upstream state after restart, got %s", text(res))
	}
}

func TestUpstreamDownIsToolError(t *testing.T) {
	sw := &swappable{}
	sw.restart()
	ts := httptest.NewServer(sw)
	cs := startGateway(t, &upstream.HTTP{ID: "fake", Endpoint: ts.URL})

	ts.Close()

	res := call(t, cs, "list_items", nil)
	if !res.IsError || !strings.Contains(text(res), `writ: upstream "fake" is unavailable`) {
		t.Fatalf("want an unavailable tool error, got IsError=%v %q", res.IsError, text(res))
	}
}

// flaky fails the first n connects, then delegates.
type flaky struct {
	inMemory
	mu       sync.Mutex
	failures int
}

func (f *flaky) Connect(ctx context.Context) (*mcp.ClientSession, error) {
	f.mu.Lock()
	if f.failures > 0 {
		f.failures--
		f.mu.Unlock()
		return nil, errors.New("not yet")
	}
	f.mu.Unlock()
	return f.inMemory.Connect(ctx)
}

func TestWaitReadyRetriesUntilUpstreamIsUp(t *testing.T) {
	up := &flaky{inMemory: inMemory{fakeupstream.NewServer(fakeupstream.NewStore())}, failures: 2}
	gw := gateway.New(up, quiet)
	t.Cleanup(func() { _ = gw.Close() })

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := gw.WaitReady(ctx); err != nil {
		t.Fatalf("WaitReady: %v", err)
	}
}

func TestWaitReadyGivesUp(t *testing.T) {
	up := &flaky{inMemory: inMemory{fakeupstream.NewServer(fakeupstream.NewStore())}, failures: 1000}
	gw := gateway.New(up, quiet)

	ctx, cancel := context.WithTimeout(context.Background(), 600*time.Millisecond)
	defer cancel()
	if err := gw.WaitReady(ctx); err == nil {
		t.Fatal("want an error when the upstream never comes up")
	}
}
