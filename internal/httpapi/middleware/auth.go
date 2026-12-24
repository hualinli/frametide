package middleware

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"

	"frametide/internal/apperr"
	"frametide/internal/auth"
	"frametide/internal/httpapi/response"
	"frametide/internal/platform/monitor"
)

type SessionResolver interface {
	Resolve(context.Context, string) (int64, error)
}

const identityKey = "auth.user_id"

func UserID(c *app.RequestContext) int64 { return c.GetInt64(identityKey) }

func Bearer(c *app.RequestContext) string {
	scheme, token, ok := strings.Cut(string(c.GetHeader("Authorization")), " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return ""
	}
	return token
}

// RequireSession checks identity once per protected request. Business authorization stays in the handler.
func RequireSession(sessions SessionResolver, m *monitor.Metrics) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		start := time.Now()
		id, err := sessions.Resolve(ctx, Bearer(c))
		elapsed := time.Since(start).Seconds()
		switch {
		case errors.Is(err, auth.ErrInvalidSession):
			m.SessionDuration.WithLabelValues("invalid").Observe(elapsed)
			response.Fail(c, auth.ErrInvalidSession)
		case err != nil:
			m.SessionDuration.WithLabelValues("error").Observe(elapsed)
			response.Fail(c, apperr.Unavailable)
		default:
			m.SessionDuration.WithLabelValues("ok").Observe(elapsed)
			c.Set(identityKey, id)
			if !allowActor(ctx, c, id) {
				return
			}
			c.Next(ctx)
		}
	}
}

// OptionalSession only treats a missing Authorization header as anonymous.
func OptionalSession(require app.HandlerFunc) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		if len(c.GetHeader("Authorization")) == 0 {
			c.Next(ctx)
			return
		}
		require(ctx, c)
	}
}
