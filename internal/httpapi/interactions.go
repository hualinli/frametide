package httpapi

import (
	"context"
	"strconv"
	"strings"
	"time"

	"frametide/internal/apperr"
	"frametide/internal/httpapi/middleware"
	"frametide/internal/httpapi/response"
	"frametide/internal/interaction"
	"frametide/internal/video"
	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/google/uuid"
)

type interactionHandler struct {
	svc    interaction.Service
	videos *video.Service
}

func RegisterInteractions(h *server.Hertz, svc interaction.Service, videos *video.Service, auth app.HandlerFunc) {
	a := interactionHandler{svc, videos}
	group := h.Group("/api/v1", middleware.Timeout(5*time.Second), func(ctx context.Context, c *app.RequestContext) {
		c.Header("Cache-Control", "private, no-store")
		c.Next(ctx)
	})
	group.GET("/interactions", middleware.OptionalSession(auth), a.batch)
	private := group.Group("", auth)
	private.GET("/me/likes", a.library(true))
	private.GET("/me/favorites", a.library(false))
	private.GET("/me/folders", a.folders)
	private.POST("/me/folders", a.folder)
	private.PATCH("/me/folders/:id", a.folder)
	private.DELETE("/me/folders/:id", a.folder)
	private.PUT("/videos/:id/like", a.like(true))
	private.DELETE("/videos/:id/like", a.like(false))
	private.PUT("/videos/:id/favorite", a.favorite(true))
	private.DELETE("/videos/:id/favorite", a.favorite(false))
}
func (a interactionHandler) batch(ctx context.Context, c *app.RequestContext) {
	raw := strings.Split(c.Query("ids"), ",")
	if len(raw) > 100 {
		response.Fail(c, apperr.InvalidPage)
		return
	}
	ids := make([]int64, len(raw))
	for i, r := range raw {
		id, err := strconv.ParseInt(r, 10, 64)
		if err != nil || id <= 0 {
			response.Fail(c, apperr.InvalidPage)
			return
		}
		ids[i] = id
	}
	items, err := a.svc.Batch(ctx, middleware.UserID(c), ids)
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.Success(c, 200, map[string]any{"items": items})
}
func (a interactionHandler) like(on bool) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		op, err := uuid.Parse(string(c.GetHeader("Idempotency-Key")))
		if err != nil {
			response.Fail(c, apperr.InvalidOperation)
			return
		}
		result, err := a.svc.Likes.Set(ctx, middleware.UserID(c), mediaID(c), on, op)
		if err != nil {
			response.Fail(c, err)
			return
		}
		response.Success(c, 200, result)
	}
}
func (a interactionHandler) favorite(on bool) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		if mediaID(c) == 0 {
			response.Fail(c, apperr.NotFound)
			return
		}
		var selected []int64
		if on && len(c.Request.Body()) > 0 {
			var in struct {
				IDs []string `json:"folder_ids"`
			}
			if !bindJSON(c, &in) {
				return
			}
			if in.IDs != nil {
				selected = make([]int64, len(in.IDs))
				for i, raw := range in.IDs {
					id, err := strconv.ParseInt(raw, 10, 64)
					if err != nil || id <= 0 {
						response.Fail(c, apperr.InvalidFolder)
						return
					}
					selected[i] = id
				}
			}
		}
		if err := a.svc.Favorites.Set(ctx, middleware.UserID(c), mediaID(c), on, selected); err != nil {
			response.Fail(c, err)
			return
		}
		response.Success(c, 200, map[string]bool{"favorited": on})
	}
}
func (a interactionHandler) folders(ctx context.Context, c *app.RequestContext) {
	items, err := a.svc.Favorites.DB.Folders(ctx, middleware.UserID(c))
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.Success(c, 200, map[string]any{"items": items})
}
func (a interactionHandler) folder(ctx context.Context, c *app.RequestContext) {
	id := mediaID(c)
	if string(c.Method()) != "POST" && id == 0 {
		response.Fail(c, apperr.NotFound)
		return
	}
	remove := string(c.Method()) == "DELETE"
	var in struct {
		Name string `json:"name"`
	}
	if !remove && !bindJSON(c, &in) {
		return
	}
	result, err := a.svc.Favorites.Folder(ctx, middleware.UserID(c), id, in.Name, remove)
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.Success(c, 200, map[string]string{"id": strconv.FormatInt(result, 10)})
}
func (a interactionHandler) library(likes bool) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		var page pageParams
		if !pagination(c, &page) {
			response.Fail(c, apperr.InvalidPage)
			return
		}
		p := interaction.Page{Limit: page.Limit, Before: page.Before, ID: page.BeforeID}
		actor := middleware.UserID(c)
		var rows []interaction.Entry
		var err error
		if likes {
			rows, err = a.svc.Likes.List(ctx, actor, p)
		} else {
			var folder int64
			switch raw := c.Query("folder"); raw {
			case "":
			case "none":
				folder = -1
			default:
				folder, err = strconv.ParseInt(raw, 10, 64)
				if err != nil || folder < 1 {
					response.Fail(c, apperr.InvalidFolder)
					return
				}
			}
			rows, err = a.svc.Favorites.DB.Favorites(ctx, actor, folder, p)
		}
		if err != nil {
			response.Fail(c, err)
			return
		}
		next := ""
		if len(rows) == page.Limit {
			rows = rows[:len(rows)-1]
			last := rows[len(rows)-1]
			next = encodeCursor(last.CreatedAt, last.VideoID)
		}
		byID := map[int64]video.Item{}
		if len(rows) > 0 {
			ids := make([]int64, len(rows))
			for i, r := range rows {
				ids[i] = r.VideoID
			}
			visible, e := a.videos.List(ctx, actor, video.Filter{IDs: ids, Limit: len(ids)})
			if e != nil {
				response.Fail(c, e)
				return
			}
			for _, v := range visible {
				byID[v.ID] = v
			}
		}
		items := make([]map[string]any, len(rows))
		for i, r := range rows {
			if v, ok := byID[r.VideoID]; ok {
				items[i] = describeVideo(v)
			} else {
				items[i] = map[string]any{"id": strconv.FormatInt(r.VideoID, 10), "unavailable": true}
			}
			items[i]["added_at"] = r.CreatedAt
		}
		response.Success(c, 200, map[string]any{"items": items, "has_more": next != "", "next_cursor": next})
	}
}
