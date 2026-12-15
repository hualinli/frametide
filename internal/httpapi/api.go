package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"mime"
	"net/http"
	"time"
	"unicode/utf8"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/app/server/binding"

	"frametide/internal/auth"
	"frametide/internal/httpapi/middleware"
	"frametide/internal/platform/monitor"
	"frametide/internal/user"
)

type handlers struct {
	users    *user.Service
	sessions *auth.Sessions
}

func New(addr string, users *user.Service, sessions *auth.Sessions, metrics *monitor.Metrics) *server.Hertz {
	bind := binding.NewBindConfig()
	bind.EnableDecoderDisallowUnknownFields = true
	h := server.New(
		server.WithHostPorts(addr), server.WithBindConfig(bind),
		server.WithMaxRequestBodySize(16<<10),
		server.WithReadTimeout(5*time.Second), server.WithWriteTimeout(10*time.Second),
		server.WithIdleTimeout(60*time.Second), server.WithExitWaitTime(8*time.Second),
	)
	logger := slog.Default()
	h.Use(
		middleware.RequestID(),
		middleware.AccessLog(logger),
		middleware.ObserveHTTP(metrics),
		middleware.Recovery(logger),
	)
	a := handlers{users, sessions}
	v1 := h.Group("/api/v1", middleware.Timeout(5*time.Second), func(ctx context.Context, c *app.RequestContext) {
		c.Header("Cache-Control", "no-store")
		c.Next(ctx)
	})
	v1.POST("/auth/register", a.register)
	v1.POST("/auth/login", a.login)
	v1.POST("/auth/logout", a.logout)
	me := v1.Group("/users/me", middleware.RequireSession(sessions, metrics))
	me.GET("", a.me)
	me.PATCH("/username", a.rename)
	return h
}

func abort(c *app.RequestContext, status int, code string) {
	c.AbortWithStatusJSON(status, map[string]string{"error": code})
}

func fail(c *app.RequestContext, err error) {
	switch {
	case errors.Is(err, user.ErrInvalidUsername):
		abort(c, 400, "invalid_username")
	case errors.Is(err, user.ErrInvalidPassword):
		abort(c, 400, "invalid_password")
	case errors.Is(err, user.ErrUsernameTaken):
		abort(c, 409, "username_taken")
	case errors.Is(err, user.ErrCredentials):
		abort(c, 401, "invalid_credentials")
	case errors.Is(err, auth.ErrInvalidSession), errors.Is(err, user.ErrNotFound):
		middleware.Unauthorized(c)
	case errors.Is(err, user.ErrBusy):
		c.Header("Retry-After", "1")
		abort(c, 429, "too_many_requests")
	default:
		abort(c, 503, "service_unavailable")
	}
}

type credentials struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

func bindJSON(c *app.RequestContext, dst any) bool {
	mediaType, _, err := mime.ParseMediaType(string(c.GetHeader("Content-Type")))
	if err != nil || mediaType != "application/json" {
		abort(c, http.StatusUnsupportedMediaType, "expected_json")
		return false
	}
	// BindJSON decodes one value. Reject trailing values and malformed UTF-8 too.
	body := c.Request.Body()
	if !utf8.Valid(body) || !json.Valid(body) || c.BindJSON(dst) != nil {
		abort(c, 400, "invalid_json")
		return false
	}
	return true
}

func (a handlers) register(ctx context.Context, c *app.RequestContext) {
	var in credentials
	if !bindJSON(c, &in) {
		return
	}
	u, err := a.users.Register(ctx, in.Username, in.Password)
	if err != nil {
		fail(c, err)
		return
	}
	c.JSON(201, map[string]any{"user": u})
}

func (a handlers) login(ctx context.Context, c *app.RequestContext) {
	var in credentials
	if !bindJSON(c, &in) {
		return
	}
	if in.Username == "" || in.Password == "" {
		abort(c, 400, "missing_credentials")
		return
	}
	u, err := a.users.Authenticate(ctx, in.Username, in.Password)
	if err != nil {
		fail(c, err)
		return
	}
	token, err := a.sessions.Create(ctx, u.ID)
	if err != nil {
		fail(c, err)
		return
	}
	c.JSON(200, map[string]any{"user": u, "token": token, "token_type": "Bearer"})
}

func (a handlers) me(ctx context.Context, c *app.RequestContext) {
	u, err := a.users.Get(ctx, middleware.UserID(c))
	if err != nil {
		fail(c, err)
		return
	}
	c.JSON(200, map[string]any{"user": u})
}

func (a handlers) rename(ctx context.Context, c *app.RequestContext) {
	var in struct {
		Username string `json:"username"`
	}
	if !bindJSON(c, &in) {
		return
	}
	u, err := a.users.Rename(ctx, middleware.UserID(c), in.Username)
	if err != nil {
		fail(c, err)
		return
	}
	c.JSON(200, map[string]any{"user": u})
}

// Revoke is idempotent, even if the previous response was lost.
func (a handlers) logout(ctx context.Context, c *app.RequestContext) {
	token := middleware.Bearer(c)
	if token == "" {
		fail(c, auth.ErrInvalidSession)
		return
	}
	if err := a.sessions.Revoke(ctx, token); err != nil {
		fail(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}
