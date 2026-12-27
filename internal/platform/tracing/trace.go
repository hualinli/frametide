// Package tracing exports sampled spans only when a collector is configured.
// Never attach SQL, request bodies, tokens or raw URLs to spans.
package tracing

import (
	"context"
	"fmt"
	"math"
	"os"
	"strconv"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/resource"
	sdk "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
)

func Setup(service string) (func(), error) {
	endpoint := os.Getenv("FT_TRACE_ENDPOINT")
	if endpoint == "" {
		return func() {}, nil
	}
	ratio := .01
	if raw := os.Getenv("FT_TRACE_RATIO"); raw != "" {
		r, err := strconv.ParseFloat(raw, 64)
		if err != nil || r < 0 || r > 1 || math.IsNaN(r) {
			return nil, fmt.Errorf("invalid trace ratio")
		}
		ratio = r
	}
	exp, err := otlptracehttp.New(context.Background(), otlptracehttp.WithEndpointURL(endpoint), otlptracehttp.WithTimeout(2*time.Second))
	if err != nil {
		return nil, err
	}
	provider := sdk.NewTracerProvider(sdk.WithBatcher(exp), sdk.WithSampler(sdk.ParentBased(sdk.TraceIDRatioBased(ratio))), sdk.WithResource(resource.NewSchemaless(attribute.String("service.name", "frametide-"+service))))
	otel.SetTracerProvider(provider)
	return func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = provider.Shutdown(ctx)
	}, nil
}
func Header(ctx context.Context) string {
	if !trace.SpanContextFromContext(ctx).IsSampled() {
		return ""
	}
	h := propagation.MapCarrier{}
	propagation.TraceContext{}.Inject(ctx, h)
	return h.Get("traceparent")
}
func Parent(ctx context.Context, h string) context.Context {
	if h == "" {
		return ctx
	}
	return propagation.TraceContext{}.Extract(ctx, propagation.MapCarrier{"traceparent": h})
}
func Start(ctx context.Context, name string) (context.Context, trace.Span) {
	return otel.Tracer("frametide").Start(ctx, name)
}
