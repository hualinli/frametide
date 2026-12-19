package httpapi

import (
	"context"
	"strconv"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"

	"frametide/internal/apperr"
	"frametide/internal/feed"
	"frametide/internal/httpapi/middleware"
	"frametide/internal/httpapi/response"
)

func RegisterFeed(h *server.Hertz, agg feed.Aggregator, auth app.HandlerFunc) {
	group := h.Group("/api/v1/feed", middleware.Timeout(5*time.Second))
	group.GET("/latest", middleware.OptionalSession(auth), feedPage(agg, false))
	group.GET("/following", auth, feedPage(agg, true))
}
func feedPage(a feed.Aggregator, following bool) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		c.Header("Cache-Control", "private, no-store")
		var p pageParams
		if !pagination(c, &p) {
			response.Fail(c, apperr.InvalidPage)
			return
		}
		rows, next, err := a.Page(ctx, middleware.UserID(c), following, feed.Position{At: p.Before, ID: p.BeforeID}, p.Limit-1)
		if err != nil {
			response.Fail(c, apperr.Unavailable)
			return
		}
		cursor := ""
		if next.ID > 0 {
			cursor = encodeCursor(next.At, next.ID)
		}
		items := make([]map[string]any, len(rows))
		for i, r := range rows {
			v := r.Video
			d := describeVideo(v)
			author := map[string]any{"id": strconv.FormatInt(v.AuthorID, 10), "username": v.Username}
			if p := r.Author; p != nil {
				author["nickname"] = p.Nickname
				author["avatar_url"] = ""
				if p.AvatarID != "" {
					author["avatar_url"] = "/api/v1/users/" + strconv.FormatInt(p.ID, 10) + "/avatar/" + p.AvatarID
				}
			}
			d["author"] = author
			d["relationship"] = r.Relationship
			d["interaction"] = r.Interaction
			if v.Playback != nil {
				d["playback"] = v.Playback
			}
			items[i] = d
		}
		response.Success(c, 200, map[string]any{"items": items, "next_cursor": cursor, "has_more": cursor != ""})
	}
}
