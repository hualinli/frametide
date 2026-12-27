package middleware

import (
	"context"
	"frametide/internal/platform/tracing"
	"github.com/cloudwego/hertz/pkg/app"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
)

func Trace(ctx context.Context, c *app.RequestContext) {
	method, path := requestMeta(c)
	ctx, s := tracing.Start(ctx, method+" "+path)
	defer s.End()
	if s.IsRecording() {
		c.Header("X-Trace-ID", s.SpanContext().TraceID().String())
	}
	c.Next(ctx)
	status := c.Response.StatusCode()
	if s.IsRecording() {
		s.SetAttributes(attribute.Int("http.response.status_code", status))
		if status >= 500 {
			s.SetStatus(codes.Error, "server error")
		}
	}
}
