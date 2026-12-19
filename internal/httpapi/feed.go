package httpapi

import (
	"context"
	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"
	"time"

	"frametide/internal/apperr"
	"frametide/internal/feed"
	"frametide/internal/httpapi/middleware"
	"frametide/internal/httpapi/response"
	"frametide/internal/video"
)

func RegisterFeed(h *server.Hertz, reader *feed.Reader, videos *video.Service, auth app.HandlerFunc) {
	h.GET("/api/v1/feed/following", middleware.Timeout(5*time.Second), auth, func(ctx context.Context, c *app.RequestContext) {
		c.Header("Cache-Control", "private, no-store")
		var p pageParams
		if !pagination(c, &p) {
			response.Fail(c, apperr.InvalidPage)
			return
		}
		user := middleware.UserID(c)
		rows, err := reader.Page(ctx, user, feed.Position{At: p.Before, ID: p.BeforeID}, p.Limit)
		if err != nil {
			response.Fail(c, apperr.Unavailable)
			return
		}
		next := ""
		if len(rows) == p.Limit {
			rows = rows[:len(rows)-1]
			last := rows[len(rows)-1]
			next = encodeCursor(last.At, last.ID)
		}
		items := make([]map[string]any, 0, len(rows))
		if len(rows) > 0 {
			ids := make([]int64, len(rows))
			for i, r := range rows {
				ids[i] = r.ID
			}
			visible, err := videos.List(ctx, user, video.Filter{IDs: ids, Following: user, Limit: len(ids)})
			if err != nil {
				response.Fail(c, err)
				return
			}
			for _, v := range visible {
				items = append(items, describeVideo(v))
			}
		}
		response.Success(c, 200, map[string]any{"items": items, "next_cursor": next, "has_more": next != ""})
	})
}
