package middleware

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/middlewares/server/recovery"
)

func Recovery(logger *slog.Logger) app.HandlerFunc {
	return recovery.Recovery(recovery.WithRecoveryHandler(func(ctx context.Context, c *app.RequestContext, value any, stack []byte) {
		id := GetRequestID(ctx)
		method, route := requestMeta(c)
		// A panic value may contain credentials or database arguments.
		logger.ErrorContext(ctx, "http panic", "request_id", id, "method", method, "route", route,
			"panic_type", fmt.Sprintf("%T", value), "stack", string(stack))

		// Discard any body, cookies and headers from the interrupted handler.
		c.Response.Reset()
		c.Header(requestIDHeader, id)
		c.Header("Cache-Control", "no-store")
		c.AbortWithStatusJSON(http.StatusInternalServerError, map[string]string{"error": "internal_error"})
	}))
}
