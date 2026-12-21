package httpapi

import (
	"context"
	"encoding/base64"
	"strconv"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"

	"frametide/internal/apperr"
	"frametide/internal/httpapi/middleware"
	"frametide/internal/httpapi/response"
	"frametide/internal/video"
)

type videoHandler struct{ svc *video.Service }

func RegisterVideos(h *server.Hertz, svc *video.Service, auth app.HandlerFunc) {
	a := videoHandler{svc}
	group := h.Group("/api/v1", middleware.Timeout(8*time.Second), func(ctx context.Context, c *app.RequestContext) {
		c.Header("Cache-Control", "private, no-store")
		c.Next(ctx)
	})
	group.GET("/media/limits", func(_ context.Context, c *app.RequestContext) { response.Success(c, 200, svc.Limits()) })
	optional := middleware.OptionalSession(auth)
	group.GET("/videos", a.list(false))
	group.GET("/users/:id/videos", a.list(false))
	group.GET("/me/videos", auth, a.list(true))
	group.GET("/videos/:id", optional, a.detail)
	group.POST("/videos/:id/playback", optional, a.play)
	group.POST("/playback/grants", optional, a.grants)
	write := group.Group("/videos/:id", auth)
	write.PATCH("", a.command("edit"))
	write.POST("/publish", a.command("publish"))
	write.PATCH("/visibility", a.command("visibility"))
	write.DELETE("", a.command("delete"))
	write.PUT("/cover", a.cover)
	write.DELETE("/cover", a.command("restore"))
}

func describeVideo(r video.Item) map[string]any {
	d := map[string]any{"comment_count": r.CommentCount, "view_count": r.Views, "id": strconv.FormatInt(r.ID, 10), "author": userDTO{ID: r.AuthorID, Username: r.Username}, "status": r.Status, "version": r.Version, "visibility": r.Visibility, "moderation": r.Moderation, "title": r.Title, "description": r.Description, "cover_url": r.CoverURL, "custom_cover": r.CoverID != 0, "generated_cover": r.GeneratedID != 0, "width": r.Source.Width, "height": r.Source.Height, "duration_ms": r.Source.DurationMS, "bitrate_bps": r.Source.Bitrate(), "updated_at": r.UpdatedAt}
	if !r.PublishedAt.IsZero() {
		d["published_at"] = r.PublishedAt
	}
	if !r.FirstPublicAt.IsZero() {
		d["first_public_at"] = r.FirstPublicAt
	}
	return d
}
func (a videoHandler) detail(ctx context.Context, c *app.RequestContext) {
	id := mediaID(c)
	if id == 0 {
		response.Fail(c, apperr.NotFound)
		return
	}
	rows, err := a.svc.List(ctx, middleware.UserID(c), video.Filter{ID: id, Limit: 1})
	if err != nil {
		response.Fail(c, err)
		return
	}
	if len(rows) == 0 {
		response.Fail(c, apperr.NotFound)
		return
	}
	response.Success(c, 200, describeVideo(rows[0]))
}
func (a videoHandler) play(ctx context.Context, c *app.RequestContext) {
	expires := time.Now().UTC().Truncate(time.Second).Add(time.Duration(a.svc.Limits().PlaybackSeconds) * time.Second)
	url, err := a.svc.Playback(ctx, middleware.UserID(c), mediaID(c))
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.Success(c, 200, map[string]any{"url": url, "expires_at": expires})
}

func cursor(r video.Item, mine bool) string {
	t := r.FirstPublicAt
	if mine {
		t = r.UpdatedAt
	}
	return encodeCursor(t, r.ID)
}
func encodeCursor(t time.Time, id int64) string {
	return base64.RawURLEncoding.EncodeToString([]byte(strconv.FormatInt(t.UnixMicro(), 10) + "." + strconv.FormatInt(id, 10)))
}

type pageParams struct {
	Limit    int
	BeforeID int64
	Before   time.Time
}

func pagination(c *app.RequestContext, q *pageParams) bool {
	limit := 20
	if raw := c.Query("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 50 {
			return false
		}
		limit = n
	}
	q.Limit = limit + 1
	if raw := c.Query("cursor"); raw != "" {
		if len(raw) > 64 {
			return false
		}
		b, e := base64.RawURLEncoding.DecodeString(raw)
		left, right, _ := strings.Cut(string(b), ".")
		us, e1 := strconv.ParseInt(left, 10, 64)
		id, e2 := strconv.ParseInt(right, 10, 64)
		if e != nil || e1 != nil || e2 != nil || us <= 0 || us > 253402300799999999 || id <= 0 {
			return false
		}
		q.Before, q.BeforeID = time.UnixMicro(us).UTC(), id
	}
	return true
}
func (a videoHandler) list(mine bool) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		viewer := middleware.UserID(c)
		q := video.Filter{Mine: mine}
		if mine {
			q.AuthorID = viewer
		} else if c.Param("id") != "" {
			q.AuthorID = mediaID(c)
			if q.AuthorID == 0 {
				response.Fail(c, apperr.NotFound)
				return
			}
		}
		var page pageParams
		if !pagination(c, &page) {
			response.Fail(c, apperr.VideoInvalid)
			return
		}
		q.Limit, q.Before, q.BeforeID = page.Limit, page.Before, page.BeforeID
		rows, err := a.svc.List(ctx, viewer, q)
		if err != nil {
			response.Fail(c, err)
			return
		}
		next := ""
		if len(rows) == q.Limit {
			rows = rows[:len(rows)-1]
			next = cursor(rows[len(rows)-1], mine)
		}
		items := make([]map[string]any, len(rows))
		for i, r := range rows {
			items[i] = describeVideo(r)
		}
		response.Success(c, 200, map[string]any{"items": items, "has_more": next != "", "next_cursor": next})
	}
}

func (a videoHandler) cover(ctx context.Context, c *app.RequestContext) {
	version, e := strconv.ParseInt(c.Query("version"), 10, 64)
	if e != nil || version < 1 {
		response.Fail(c, apperr.VideoInvalid)
		return
	}
	if err := a.svc.Cover(ctx, middleware.UserID(c), mediaID(c), version, c.Request.Body()); err != nil {
		response.Fail(c, err)
		return
	}
	response.Success(c, 200, nil)
}
func (a videoHandler) command(op string) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		var in struct {
			Version     int64            `json:"version"`
			Title       *string          `json:"title"`
			Description *string          `json:"description"`
			Scope       video.Visibility `json:"visibility"`
		}
		if !bindJSON(c, &in) {
			return
		}
		owner, id, v := middleware.UserID(c), mediaID(c), in.Version
		if v < 1 || id == 0 || ((op == "publish" || op == "edit") && (in.Title == nil || in.Description == nil)) || ((op == "publish" || op == "visibility") && in.Scope != video.Public && in.Scope != video.Private) {
			response.Fail(c, apperr.VideoInvalid)
			return
		}
		var err error
		switch op {
		case "edit":
			err = a.svc.Edit(ctx, owner, id, v, *in.Title, *in.Description)
		case "publish":
			err = a.svc.Publish(ctx, owner, id, v, *in.Title, *in.Description, in.Scope)
		case "visibility":
			err = a.svc.Visibility(ctx, owner, id, v, in.Scope)
		case "delete":
			err = a.svc.Delete(ctx, owner, id, v)
		case "restore":
			err = a.svc.Restore(ctx, owner, id, v)
		default:
			err = apperr.Internal
		}
		if err != nil {
			response.Fail(c, err)
			return
		}
		response.Success(c, 200, nil)
	}
}

func (a videoHandler) grants(ctx context.Context, c *app.RequestContext) {
	var in struct {
		IDs []string `json:"video_ids"`
	}
	if !bindJSON(c, &in) {
		return
	}
	ids := make([]int64, len(in.IDs))
	for i, raw := range in.IDs {
		id, e := strconv.ParseInt(raw, 10, 64)
		if e != nil || id <= 0 {
			response.Fail(c, apperr.InvalidPage)
			return
		}
		ids[i] = id
	}
	items, err := a.svc.Grants(ctx, middleware.UserID(c), ids)
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.Success(c, 200, map[string]any{"items": items})
}
