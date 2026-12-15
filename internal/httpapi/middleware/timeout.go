package middleware

import (
	"context"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
)

// Timeout propagates a deadline to downstream handlers and their database calls.
func Timeout(limit time.Duration) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		ctx, cancel := context.WithTimeout(ctx, limit)
		defer cancel()
		c.Next(ctx)
	}
}
