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

	"frametide/internal/apperr"
	"frametide/internal/auth"
	"frametide/internal/httpapi/middleware"
	"frametide/internal/httpapi/response"
	"frametide/internal/platform/monitor"
	"frametide/internal/user"
)

type handlers struct {
	users    *user.Service
	sessions *auth.Sessions
	guard    *middleware.Guard
}

func New(addr string, users *user.Service, sessions *auth.Sessions, metrics *monitor.Metrics, guard *middleware.Guard) *server.Hertz {
	bind := binding.NewBindConfig()
	bind.EnableDecoderDisallowUnknownFields = true
	h := server.New(
		server.WithHostPorts(addr), server.WithBindConfig(bind),
		server.WithMaxRequestBodySize(5_000_000), server.WithHandleMethodNotAllowed(true),
		server.WithReadTimeout(5*time.Second), server.WithWriteTimeout(10*time.Second),
		server.WithIdleTimeout(60*time.Second), server.WithExitWaitTime(8*time.Second),
	)
	logger := slog.Default()
	h.Use(
		middleware.RequestID(),
		middleware.AccessLog(logger),
		middleware.ObserveHTTP(metrics),
		middleware.Trace, middleware.Recovery(logger),
	)
	if guard != nil {
		h.Use(guard.Enter)
	}
	h.NoRoute(func(_ context.Context, c *app.RequestContext) { response.Fail(c, apperr.NotFound) })
	h.NoMethod(func(_ context.Context, c *app.RequestContext) { response.Fail(c, apperr.MethodNotAllowed) })
	a := handlers{users, sessions, guard}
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

func fail(c *app.RequestContext, err error) {
	if errors.Is(err, user.ErrNotFound) {
		err = auth.ErrInvalidSession
	}
	response.Fail(c, err)
}

type userDTO struct {
	ID       int64  `json:"id,string"`
	Username string `json:"username"`
}

type userData struct {
	User userDTO `json:"user"`
}

type loginData struct {
	User      userDTO `json:"user"`
	Token     string  `json:"token"`
	TokenType string  `json:"token_type"`
}

func identity(u user.User) userDTO { return userDTO{ID: u.ID, Username: u.Username} }

type credentials struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

func bindJSON(c *app.RequestContext, dst any) bool {
	mediaType, _, err := mime.ParseMediaType(string(c.GetHeader("Content-Type")))
	if err != nil || mediaType != "application/json" {
		response.Fail(c, apperr.ExpectedJSON)
		return false
	}
	// BindJSON decodes one value. Reject trailing values and malformed UTF-8 too.
	body := c.Request.Body()
	if len(body) > 16<<10 || !utf8.Valid(body) || !json.Valid(body) || c.BindJSON(dst) != nil {
		response.Fail(c, apperr.InvalidJSON)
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
	response.Success(c, http.StatusCreated, userData{User: identity(u)})
}

func (a handlers) login(ctx context.Context, c *app.RequestContext) {
	var in credentials
	if !bindJSON(c, &in) {
		return
	}
	if a.guard != nil && !a.guard.Account(ctx, c, in.Username) {
		return
	}
	u, err := a.users.Authenticate(ctx, in.Username, in.Password)
	if err != nil {
		fail(c, err)
		return
	}
	token, err := a.sessions.Create(ctx, u.ID)
	if err != nil {
		response.Fail(c, apperr.Unavailable)
		return
	}
	response.Success(c, http.StatusOK, loginData{User: identity(u), Token: token, TokenType: "Bearer"})
}

func (a handlers) me(ctx context.Context, c *app.RequestContext) {
	u, err := a.users.Get(ctx, middleware.UserID(c))
	if err != nil {
		fail(c, err)
		return
	}
	response.Success(c, http.StatusOK, userData{User: identity(u)})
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
	response.Success(c, http.StatusOK, userData{User: identity(u)})
}

// Revoke is idempotent, even if the previous response was lost.
func (a handlers) logout(ctx context.Context, c *app.RequestContext) {
	token := middleware.Bearer(c)
	if token == "" {
		fail(c, auth.ErrInvalidSession)
		return
	}
	if err := a.sessions.Revoke(ctx, token); err != nil {
		response.Fail(c, apperr.Unavailable)
		return
	}
	response.Success(c, http.StatusOK, nil)
}
