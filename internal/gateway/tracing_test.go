package gateway_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/brian-schoonmaker/writ/internal/approval"
	"github.com/brian-schoonmaker/writ/internal/audit"
	"github.com/brian-schoonmaker/writ/internal/fakeupstream"
	"github.com/brian-schoonmaker/writ/internal/gateway"
	"github.com/brian-schoonmaker/writ/internal/telemetry"
	"github.com/brian-schoonmaker/writ/internal/upstream"
)

// One tools/call is one trace: the call, the policy decision, the approval,
// and the upstream call, with the traceparent sent upstream and the trace
// ID on the audit event.
func TestCallIsOneTrace(t *testing.T) {
	rec := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec))
	prevTP, prevProp := otel.GetTracerProvider(), otel.GetTextMapPropagator()
	otel.SetTracerProvider(tp)
	otel.SetTextMapPropagator(propagation.TraceContext{})
	t.Cleanup(func() { otel.SetTracerProvider(prevTP); otel.SetTextMapPropagator(prevProp) })

	// An HTTP upstream that remembers the traceparent of each tools/call.
	var mu sync.Mutex
	var upstreamParents []string
	srv := fakeupstream.NewServer(fakeupstream.NewStore())
	h := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, nil)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if p := r.Header.Get("Traceparent"); p != "" {
			mu.Lock()
			upstreamParents = append(upstreamParents, p)
			mu.Unlock()
		}
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(ts.Close)

	ctx := context.Background()
	db := openAudit(t)
	store := approval.NewStore()
	gw := gateway.New(&upstream.HTTP{ID: "fake", Endpoint: ts.URL}, quiet)
	gw.EnableAudit(db)
	gw.Server().AddReceivingMiddleware(telemetry.Middleware("fake"))
	gw.EnablePolicy(approvalEngine{timeout: 10 * time.Second})
	gw.EnableApprovals(store, time.Minute, time.Hour)
	t.Cleanup(func() { _ = gw.Close() })
	if err := gw.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	st, ct := mcp.NewInMemoryTransports()
	if _, err := gw.Server().Connect(ctx, st, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "agent"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })

	mu.Lock()
	upstreamParents = nil // ignore initialize and tools/list
	mu.Unlock()
	resolveWhenPending(t, store, true, "ok")
	if res := call(t, cs, "delete_item", map[string]any{"id": "item-1"}); res.IsError {
		t.Fatalf("delete_item: %s", text(res))
	}

	spans := map[string]sdktrace.ReadOnlySpan{}
	for _, s := range rec.Ended() {
		spans[s.Name()] = s
	}
	root, ok := spans["tools/call delete_item"]
	if !ok {
		t.Fatalf("no root span; got %v", names(rec.Ended()))
	}
	for _, name := range []string{"writ.policy", "writ.approval", "upstream tools/call delete_item"} {
		s, ok := spans[name]
		if !ok {
			t.Fatalf("no %q span; got %v", name, names(rec.Ended()))
		}
		if s.SpanContext().TraceID() != root.SpanContext().TraceID() || s.Parent().SpanID() != root.SpanContext().SpanID() {
			t.Errorf("%q is not a child of the call span", name)
		}
	}
	attrs := map[string]string{}
	for _, s := range []sdktrace.ReadOnlySpan{root, spans["writ.policy"], spans["writ.approval"]} {
		for _, a := range s.Attributes() {
			attrs[string(a.Key)] = a.Value.String()
		}
	}
	for k, want := range map[string]string{"writ.decision": "approve", "writ.approval.status": "approved", "writ.outcome": "ok", "writ.class": "destructive"} {
		if attrs[k] != want {
			t.Errorf("attribute %s = %q, want %q", k, attrs[k], want)
		}
	}

	traceID := root.SpanContext().TraceID().String()
	mu.Lock()
	defer mu.Unlock()
	if len(upstreamParents) == 0 || !strings.Contains(upstreamParents[0], traceID) {
		t.Errorf("upstream traceparent %v doesn't carry trace %s", upstreamParents, traceID)
	}
	evs, _ := db.List(ctx, audit.Query{Tool: "delete_item"})
	if len(evs) != 1 || evs[0].TraceID != traceID {
		t.Errorf("audit event trace ID: %+v, want %s", evs, traceID)
	}
}

func names(spans []sdktrace.ReadOnlySpan) []string {
	var out []string
	for _, s := range spans {
		out = append(out, s.Name())
	}
	return out
}
