package tracing

import (
	"go.opentelemetry.io/otel/trace"
	"testing"
)

func TestPropagation(t *testing.T) {
	ctx := t.Context()
	h := "00-0123456789abcdef0123456789abcdef-0123456789abcdef-01"
	if Header(Parent(ctx, h)) != h || trace.SpanContextFromContext(Parent(ctx, "bad")).IsValid() {
		t.Fatal("trace context")
	}
	t.Setenv("FT_TRACE_ENDPOINT", "http://127.0.0.1:4318/v1/traces")
	t.Setenv("FT_TRACE_RATIO", "NaN")
	if _, e := Setup("test"); e == nil {
		t.Fatal("invalid ratio")
	}
}
