package httpapi

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/google/uuid"

	"frametide/internal/apperr"
	"frametide/internal/httpapi/middleware"
	"frametide/internal/httpapi/response"
	"frametide/internal/social"
)

type socialHandler struct {
	svc      *social.Service
	profiles *social.Profiles
}

func RegisterSocial(h *server.Hertz, svc *social.Service, profiles *social.Profiles, auth app.HandlerFunc) {
	a := socialHandler{svc, profiles}
	optional := middleware.OptionalSession(auth)
	group := h.Group("/api/v1", middleware.Timeout(5*time.Second), func(ctx context.Context, c *app.RequestContext) {
		c.Header("Cache-Control", "private, no-store")
		c.Next(ctx)
	})
	group.GET("/users/:id/profile", optional, a.profile)
	group.GET("/users/:id/avatar/:key", a.avatar)
	group.GET("/users/:id/following", optional, a.list(false))
	group.GET("/users/:id/followers", optional, a.list(true))
	group.GET("/relationships", optional, a.batch)
	group.PUT("/users/:id/follow", auth, a.set(true))
	group.DELETE("/users/:id/follow", auth, a.set(false))
	group.PATCH("/me/profile", auth, a.edit)
	group.PUT("/me/avatar", auth, a.upload)
}

type person struct {
	ID         int64      `json:"id,string"`
	Username   string     `json:"username"`
	Nickname   string     `json:"nickname"`
	Bio        string     `json:"bio"`
	AvatarURL  string     `json:"avatar_url"`
	FollowedAt *time.Time `json:"followed_at,omitempty"`
	social.Relationship
}

func (a socialHandler) people(ctx context.Context, viewer int64, users []social.User) ([]person, error) {
	ids := make([]int64, len(users))
	for i, u := range users {
		ids[i] = u.ID
	}
	relations, err := a.svc.Relations(ctx, viewer, ids)
	if err != nil {
		return nil, err
	}
	out := make([]person, len(users))
	for i, u := range users {
		d := person{ID: u.ID, Username: u.Username, Nickname: u.Nickname, Bio: u.Bio, Relationship: relations[u.ID]}
		if u.AvatarID != "" {
			d.AvatarURL = "/api/v1/users/" + strconv.FormatInt(u.ID, 10) + "/avatar/" + u.AvatarID
		}
		if !u.FollowedAt.IsZero() {
			d.FollowedAt = &u.FollowedAt
		}
		out[i] = d
	}
	return out, nil
}
func (a socialHandler) user(ctx context.Context, id int64) (social.User, error) {
	users, err := a.svc.Store.Users(ctx, []int64{id})
	if err != nil {
		return social.User{}, err
	}
	if len(users) == 0 {
		return social.User{}, apperr.NotFound
	}
	return users[0], nil
}
func (a socialHandler) profile(ctx context.Context, c *app.RequestContext) {
	u, err := a.user(ctx, mediaID(c))
	if err != nil {
		response.Fail(c, err)
		return
	}
	items, err := a.people(ctx, middleware.UserID(c), []social.User{u})
	if err != nil {
		response.Fail(c, err)
		return
	}
	stats, err := a.svc.Stats.Get(ctx, u.ID)
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.Success(c, 200, map[string]any{"user": items[0], "stats": stats})
}
func (a socialHandler) batch(ctx context.Context, c *app.RequestContext) {
	raw := strings.Split(c.Query("ids"), ",")
	if len(raw) > 100 {
		response.Fail(c, apperr.InvalidPage)
		return
	}
	ids := make([]int64, len(raw))
	for i, s := range raw {
		id, err := strconv.ParseInt(s, 10, 64)
		if err != nil || id <= 0 {
			response.Fail(c, apperr.InvalidPage)
			return
		}
		ids[i] = id
	}
	users, err := a.svc.Store.Users(ctx, ids)
	if err != nil {
		response.Fail(c, err)
		return
	}
	items, err := a.people(ctx, middleware.UserID(c), users)
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.Success(c, 200, map[string]any{"items": items})
}
func (a socialHandler) list(incoming bool) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		var p pageParams
		if !pagination(c, &p) {
			response.Fail(c, apperr.InvalidPage)
			return
		}
		u, err := a.user(ctx, mediaID(c))
		if err != nil {
			response.Fail(c, err)
			return
		}
		rows, err := a.svc.Store.List(ctx, social.Page{UserID: u.ID, Before: p.Before, BeforeID: p.BeforeID, Limit: p.Limit, Followers: incoming})
		if err != nil {
			response.Fail(c, err)
			return
		}
		next := ""
		if len(rows) == p.Limit {
			rows = rows[:p.Limit-1]
			last := rows[len(rows)-1]
			next = encodeCursor(last.FollowedAt, last.ID)
		}
		items, err := a.people(ctx, middleware.UserID(c), rows)
		if err != nil {
			response.Fail(c, err)
			return
		}
		response.Success(c, 200, map[string]any{"items": items, "next_cursor": next, "has_more": next != ""})
	}
}
func (a socialHandler) set(follow bool) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		if err := a.svc.Set(ctx, middleware.UserID(c), mediaID(c), follow); err != nil {
			response.Fail(c, err)
			return
		}
		response.Success(c, 200, map[string]bool{"following": follow})
	}
}
func (a socialHandler) edit(ctx context.Context, c *app.RequestContext) {
	var in struct {
		Nickname *string `json:"nickname"`
		Bio      *string `json:"bio"`
	}
	if !bindJSON(c, &in) {
		return
	}
	if in.Nickname == nil || in.Bio == nil {
		response.Fail(c, apperr.InvalidProfile)
		return
	}
	if err := a.profiles.Edit(ctx, middleware.UserID(c), *in.Nickname, *in.Bio); err != nil {
		response.Fail(c, err)
		return
	}
	response.Success(c, 200, nil)
}
func (a socialHandler) upload(ctx context.Context, c *app.RequestContext) {
	if err := a.profiles.Upload(ctx, middleware.UserID(c), c.Request.Body()); err != nil {
		response.Fail(c, err)
		return
	}
	response.Success(c, 200, nil)
}
func (a socialHandler) avatar(ctx context.Context, c *app.RequestContext) {
	key, err := uuid.Parse(c.Param("key"))
	if err != nil {
		response.Fail(c, apperr.NotFound)
		return
	}
	data, err := a.profiles.Avatar(ctx, mediaID(c), key)
	if err != nil {
		response.Fail(c, err)
		return
	}
	c.Header("Cache-Control", "public, max-age=300")
	c.Header("X-Content-Type-Options", "nosniff")
	c.Data(200, "image/jpeg", data)
}
