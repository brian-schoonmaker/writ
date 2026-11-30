package telemetry_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"go.opentelemetry.io/otel"

	"github.com/brian-schoonmaker/writ/internal/telemetry"
)

func TestOffWithoutEndpoint(t *testing.T) {
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")
	t.Setenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT", "")
	shutdown, enabled, err := telemetry.Setup(context.Background(), "writ-test", "")
	if err != nil || enabled {
		t.Fatalf("enabled=%v err=%v, want tracing off", enabled, err)
	}
	_ = shutdown(context.Background())
}

func TestExportsOverOTLPHTTP(t *testing.T) {
	var got atomic.Int32
	collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/traces" && r.Method == http.MethodPost {
			got.Add(1)
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer collector.Close()

	prev := otel.GetTracerProvider()
	defer otel.SetTracerProvider(prev)
	shutdown, enabled, err := telemetry.Setup(context.Background(), "writ-test", collector.URL)
	if err != nil || !enabled {
		t.Fatalf("enabled=%v err=%v", enabled, err)
	}
	ctx, span := telemetry.Tracer().Start(context.Background(), "tools/call list_items")
	if telemetry.TraceID(ctx) == "" {
		t.Error("no trace ID inside a span")
	}
	span.End()
	if err := shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got.Load() == 0 {
		t.Fatal("collector received no spans")
	}
}
