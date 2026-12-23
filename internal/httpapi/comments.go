package httpapi

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"strconv"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/google/uuid"

	"frametide/internal/apperr"
	"frametide/internal/comment"
	"frametide/internal/httpapi/middleware"
	"frametide/internal/httpapi/response"
)

type discussion struct {
	service comment.Service
	view    comment.Discussion
}

func RegisterComments(h *server.Hertz, service comment.Service, view comment.Discussion, auth app.HandlerFunc) {
	d := discussion{service, view}
	g := h.Group("/api/v1/videos/:id/comments", middleware.Timeout(5*time.Second), func(ctx context.Context, c *app.RequestContext) {
		c.Header("Cache-Control", "private, no-store")
		c.Next(ctx)
	})
	optional := middleware.OptionalSession(auth)
	g.GET("", optional, d.list)
	g.GET("/:comment/replies", optional, d.list)
	g.POST("", auth, d.create)
	g.DELETE("/:comment", auth, d.remove)
	g.PUT("/:comment/like", auth, d.like(true))
	g.DELETE("/:comment/like", auth, d.like(false))
}
func number(raw string) int64 {
	v, e := strconv.ParseInt(raw, 10, 64)
	if e != nil || v < 1 {
		return 0
	}
	return v
}
func decimal(v int64) string { return strconv.FormatInt(v, 10) }

type commentCursor struct {
	Video, Root, Micros, ID, Likes int64
	Hot                            bool
}

func (p commentCursor) encode() string {
	b, _ := json.Marshal(p)
	return base64.RawURLEncoding.EncodeToString(b)
}
func (p *commentCursor) decode(s string, q comment.Page) bool {
	if len(s) > 256 {
		return false
	}
	data, err := base64.RawURLEncoding.DecodeString(s)
	return err == nil && json.Unmarshal(data, p) == nil && p.Video == q.Video && p.Root == q.Root && p.Hot == q.Hot && p.Micros > 0 && p.Micros <= 253402300799999999 && p.ID > 0 && p.Likes >= 0
}
func commentDTO(r comment.Item) map[string]any {
	d := map[string]any{"id": decimal(r.ID), "deleted": !r.DeletedAt.IsZero(), "created_at": r.CreatedAt, "reply_count": r.Replies}
	if !r.DeletedAt.IsZero() {
		return d
	}
	avatar := ""
	if r.AvatarID != "" {
		avatar = "/api/v1/users/" + decimal(r.AuthorID) + "/avatar/" + r.AvatarID
	}
	d["author"] = map[string]any{"id": decimal(r.AuthorID), "username": r.Username, "nickname": r.Nickname, "avatar_url": avatar}
	d["body"], d["like_count"], d["liked"] = r.Body, r.Likes, r.Liked
	d["can_delete"], d["is_creator"] = r.CanDelete, r.IsCreator
	if r.RootID != 0 {
		d["root_id"], d["parent_id"] = decimal(r.RootID), decimal(r.ParentID)
		if r.ParentAuthor != 0 {
			d["reply_to"] = map[string]string{"id": decimal(r.ParentAuthor), "name": r.ParentName}
		}
	}
	return d
}
func (d discussion) list(ctx context.Context, c *app.RequestContext) {
	q := comment.Page{Video: mediaID(c), Viewer: middleware.UserID(c), Limit: 20}
	if p := c.Param("comment"); p != "" {
		q.Root = number(p)
		if q.Root == 0 {
			response.Fail(c, apperr.NotFound)
			return
		}
	}
	if raw := c.Query("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n <= 0 || n > 50 {
			response.Fail(c, apperr.InvalidPage)
			return
		}
		q.Limit = n
	}
	order := c.Query("sort")
	if order != "" && (q.Root > 0 || order != "latest" && order != "hot") {
		response.Fail(c, apperr.InvalidPage)
		return
	}
	q.Hot = order == "hot"
	if raw := c.Query("cursor"); raw != "" {
		var cur commentCursor
		if !cur.decode(raw, q) {
			response.Fail(c, apperr.InvalidPage)
			return
		}
		q.Time, q.ID, q.Likes = time.UnixMicro(cur.Micros).UTC(), cur.ID, cur.Likes
	}
	q.Limit++
	data, e := d.view.List(ctx, q)
	if e != nil {
		response.Fail(c, e)
		return
	}
	next := ""
	rows := data.Items
	if len(rows) == q.Limit {
		rows = rows[:q.Limit-1]
		last := rows[len(rows)-1]
		next = commentCursor{q.Video, q.Root, last.CreatedAt.UnixMicro(), last.ID, last.Likes, q.Hot}.encode()
	}
	items := make([]map[string]any, len(rows))
	for i, r := range rows {
		items[i] = commentDTO(r)
	}
	response.Success(c, 200, map[string]any{"items": items, "total": data.Total, "has_more": next != "", "next_cursor": next})
}
func (d discussion) create(ctx context.Context, c *app.RequestContext) {
	var in struct {
		Body   string  `json:"body"`
		Parent *string `json:"parent_id"`
	}
	if !bindJSON(c, &in) {
		return
	}
	var parent int64
	if in.Parent != nil {
		parent = number(*in.Parent)
		if parent == 0 {
			response.Fail(c, apperr.InvalidComment)
			return
		}
	}
	key, e := uuid.Parse(string(c.GetHeader("Idempotency-Key")))
	if e != nil {
		response.Fail(c, apperr.InvalidComment)
		return
	}
	id, e := d.service.Create(ctx, middleware.UserID(c), mediaID(c), parent, key, in.Body)
	if e != nil {
		response.Fail(c, e)
		return
	}
	response.Success(c, 200, map[string]string{"id": decimal(id)})
}
func (d discussion) remove(ctx context.Context, c *app.RequestContext) {
	if err := d.service.Remove(ctx, middleware.UserID(c), mediaID(c), number(c.Param("comment"))); err != nil {
		response.Fail(c, err)
		return
	}
	response.Success(c, 200, nil)
}
func (d discussion) like(on bool) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		op, err := uuid.Parse(string(c.GetHeader("Idempotency-Key")))
		if err != nil || op == uuid.Nil {
			response.Fail(c, apperr.InvalidOperation)
			return
		}
		result, e := d.view.Like(ctx, middleware.UserID(c), mediaID(c), number(c.Param("comment")), on, op)
		if e != nil {
			response.Fail(c, e)
			return
		}
		response.Success(c, 200, result)
	}
}
