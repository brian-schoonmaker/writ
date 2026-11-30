// Package telemetry traces tool calls with OpenTelemetry.
//
// Each tools/call becomes one trace: the call itself (a server span, joined
// to the agent's trace when it sends a W3C traceparent header), and inside
// it the policy decision, any wait for human approval, and the call to the
// upstream (which receives the traceparent too). The trace ID is stored on
// the call's audit event and the audit event's ID on the span, so either
// leads to the other.
//
// Tracing is off unless an OTLP endpoint is configured; when off, spans are
// no-ops. Spans carry names, outcomes, and decisions, never arguments or
// credentials: arguments stay in the (redacted) audit log.
package telemetry

import (
	"context"
	"errors"
	"net/http"
	"os"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	semconv "go.opentelemetry.io/otel/semconv/v1.40.0"
	"go.opentelemetry.io/otel/trace"
)

const scope = "github.com/brian-schoonmaker/writ"

// Tracer starts Writ's spans. It follows the global provider, so it works
// whether or not Setup ran.
func Tracer() trace.Tracer { return otel.Tracer(scope) }

// Setup exports traces over OTLP/HTTP to endpoint (e.g. http://localhost:4318),
// or to $OTEL_EXPORTER_OTLP_ENDPOINT when endpoint is empty. With neither,
// tracing stays off and enabled is false. Call shutdown before exiting to
// flush spans.
func Setup(ctx context.Context, service, endpoint string) (shutdown func(context.Context) error, enabled bool, err error) {
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(propagation.TraceContext{}, propagation.Baggage{}))
	noop := func(context.Context) error { return nil }
	if endpoint == "" && os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT") == "" && os.Getenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT") == "" {
		return noop, false, nil
	}
	var opts []otlptracehttp.Option
	if endpoint != "" {
		opts = append(opts, otlptracehttp.WithEndpointURL(strings.TrimRight(endpoint, "/")+"/v1/traces"))
	}
	exp, err := otlptracehttp.New(ctx, opts...)
	if err != nil {
		return noop, false, err
	}
	res, err := resource.Merge(resource.Default(), resource.NewSchemaless(semconv.ServiceName(service)))
	if err != nil && !errors.Is(err, resource.ErrPartialResource) {
		return noop, false, err
	}
	tp := sdktrace.NewTracerProvider(sdktrace.WithBatcher(exp), sdktrace.WithResource(res))
	otel.SetTracerProvider(tp)
	return tp.Shutdown, true, nil
}

// Transport traces outgoing requests and sends the traceparent header.
func Transport(next http.RoundTripper) http.RoundTripper {
	if next == nil {
		next = http.DefaultTransport
	}
	return otelhttp.NewTransport(next, otelhttp.WithSpanNameFormatter(func(_ string, r *http.Request) string {
		return "HTTP " + r.Method + " " + r.URL.Host
	}))
}

// Middleware starts a span for every tools/call. Install it outside the
// audit middleware (after Gateway.EnableAudit) so the audit event records
// the trace ID and the span gets the event's ID, agent, and outcome.
func Middleware(upstream string) mcp.Middleware {
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			call, ok := req.(*mcp.CallToolRequest)
			if method != "tools/call" || !ok || call.Params == nil {
				return next(ctx, method, req)
			}
			if call.Extra != nil && call.Extra.Header != nil {
				ctx = otel.GetTextMapPropagator().Extract(ctx, propagation.HeaderCarrier(call.Extra.Header))
			}
			ctx, span := Tracer().Start(ctx, "tools/call "+call.Params.Name,
				trace.WithSpanKind(trace.SpanKindServer),
				trace.WithAttributes(
					attribute.String("mcp.method.name", method),
					attribute.String("gen_ai.tool.name", call.Params.Name),
					attribute.String("writ.upstream", upstream),
				))
			defer span.End()

			res, err := next(ctx, method, req)

			switch r, _ := res.(*mcp.CallToolResult); {
			case err != nil:
				span.RecordError(err)
				span.SetStatus(codes.Error, err.Error())
			case r != nil && r.IsError:
				span.SetStatus(codes.Error, "tool error")
			}
			return res, err
		}
	}
}

// TraceID is the current trace's ID, or "" when the call isn't traced.
func TraceID(ctx context.Context) string {
	if sc := trace.SpanContextFromContext(ctx); sc.IsValid() {
		return sc.TraceID().String()
	}
	return ""
}
