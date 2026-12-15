package middleware

import (
	"context"
	"strconv"
	"time"

	"github.com/cloudwego/hertz/pkg/app"

	"frametide/internal/platform/monitor"
)

// ObserveHTTP wraps recovery so that a recovered panic counts as a 500.
func ObserveHTTP(m *monitor.Metrics) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		start := time.Now()
		m.InFlight.Inc()
		defer m.InFlight.Dec()
		c.Next(ctx)
		elapsed := time.Since(start)
		method, route := requestMeta(c)
		status := strconv.Itoa(c.Response.StatusCode())
		m.Requests.WithLabelValues(method, route, status).Inc()
		m.HTTPDuration.WithLabelValues(method, route).Observe(elapsed.Seconds())
	}
}
