package middleware

import (
	"context"
	"log/slog"
	"time"

	"github.com/cloudwego/hertz/pkg/app"

	"frametide/internal/httpapi/response"
)

func AccessLog(logger *slog.Logger) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		start := time.Now()
		c.Next(ctx)
		status := c.Response.StatusCode()
		level := slog.LevelInfo
		if status >= 500 {
			level = slog.LevelError
		}
		method, route := requestMeta(c)
		logger.LogAttrs(ctx, level, "http request",
			slog.String("request_id", GetRequestID(ctx)),
			slog.String("method", method), slog.String("route", route),
			slog.Int("status", status), slog.Int("code", response.Code(c)), slog.Duration("duration", time.Since(start)))
	}
}
