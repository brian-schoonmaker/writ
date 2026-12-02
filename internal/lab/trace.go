package lab

import (
	"context"
	"sort"
	"sync"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
)

// Span is one finished span of a call's trace, as the lab shows it.
type Span struct {
	TraceID    string            `json:"traceId"`
	SpanID     string            `json:"spanId"`
	ParentID   string            `json:"parentId,omitempty"`
	Name       string            `json:"name"`
	Kind       string            `json:"kind"`
	Start      time.Time         `json:"start"`
	DurationMS float64           `json:"durationMs"`
	Status     string            `json:"status,omitempty"` // "error" or ""
	Message    string            `json:"message,omitempty"`
	Attributes map[string]string `json:"attributes,omitempty"`
}

// SpanRecorder keeps the spans of recent traces in memory, so the lab can
// show each call's path (resolve, policy, approval, upstream) and timings
// without an external trace backend. It's an OpenTelemetry span processor.
type SpanRecorder struct {
	mu      sync.Mutex
	max     int
	byTrace map[string][]Span
	order   []string // trace IDs, oldest first
}

// NewSpanRecorder keeps up to maxTraces traces.
func NewSpanRecorder(maxTraces int) *SpanRecorder {
	return &SpanRecorder{max: maxTraces, byTrace: map[string][]Span{}}
}

// Install makes r record every span in this process (it replaces the global
// tracer provider). Call it once, at startup.
func (r *SpanRecorder) Install() {
	otel.SetTextMapPropagator(propagation.TraceContext{})
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(r)))
}

// Trace returns a trace's spans, by start time (nil if unknown).
func (r *SpanRecorder) Trace(traceID string) []Span {
	r.mu.Lock()
	defer r.mu.Unlock()
	spans := append([]Span(nil), r.byTrace[traceID]...)
	sort.Slice(spans, func(i, j int) bool { return spans[i].Start.Before(spans[j].Start) })
	return spans
}

// OnStart implements sdktrace.SpanProcessor.
func (r *SpanRecorder) OnStart(context.Context, sdktrace.ReadWriteSpan) {}

// OnEnd implements sdktrace.SpanProcessor.
func (r *SpanRecorder) OnEnd(s sdktrace.ReadOnlySpan) {
	sp := Span{
		TraceID:    s.SpanContext().TraceID().String(),
		SpanID:     s.SpanContext().SpanID().String(),
		Name:       s.Name(),
		Kind:       s.SpanKind().String(),
		Start:      s.StartTime(),
		DurationMS: float64(s.EndTime().Sub(s.StartTime()).Microseconds()) / 1000,
		Message:    s.Status().Description,
	}
	if s.Parent().IsValid() {
		sp.ParentID = s.Parent().SpanID().String()
	}
	if s.Status().Code.String() == "Error" {
		sp.Status = "error"
	}
	if attrs := s.Attributes(); len(attrs) > 0 {
		sp.Attributes = make(map[string]string, len(attrs))
		for _, a := range attrs {
			sp.Attributes[string(a.Key)] = a.Value.String()
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.byTrace[sp.TraceID]; !ok {
		r.order = append(r.order, sp.TraceID)
		for len(r.order) > r.max {
			delete(r.byTrace, r.order[0])
			r.order = r.order[1:]
		}
	}
	r.byTrace[sp.TraceID] = append(r.byTrace[sp.TraceID], sp)
}

// Shutdown implements sdktrace.SpanProcessor.
func (r *SpanRecorder) Shutdown(context.Context) error { return nil }

// ForceFlush implements sdktrace.SpanProcessor.
func (r *SpanRecorder) ForceFlush(context.Context) error { return nil }
