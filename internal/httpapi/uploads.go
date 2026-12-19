package httpapi

import (
	"context"
	"encoding/json"
	"strconv"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/protocol/sse"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"frametide/internal/apperr"
	"frametide/internal/httpapi/middleware"
	"frametide/internal/httpapi/response"
	"frametide/internal/media"
	"frametide/internal/platform/mediajobs"
	"frametide/internal/upload"
)

type uploadHandler struct {
	service *upload.Service
	jobs    *mediajobs.Jobs
}

type assetDTO struct {
	ID        int64       `json:"id,string"`
	VideoID   int64       `json:"video_id,string,omitempty"`
	State     media.State `json:"state"`
	Version   int64       `json:"version"`
	Size      int64       `json:"size"`
	CreatedAt time.Time   `json:"created_at"`
	Width     int         `json:"width,omitempty"`
	Height    int         `json:"height,omitempty"`
	Bitrate   int64       `json:"bitrate_bps,omitempty"`
	Duration  int         `json:"duration_ms,omitempty"`
	Failure   string      `json:"failure,omitempty"`
}

func describeAsset(a media.Asset) assetDTO {
	d := assetDTO{ID: a.ID, State: a.State, Version: a.StateVersion, Size: a.DeclaredBytes, CreatedAt: a.CreatedAt, Failure: a.FailureCode}
	if a.State == media.Ready {
		d.VideoID = a.TargetVideoID
		d.Width = a.Width
		d.Height = a.Height
		d.Duration = a.DurationMS
		d.Bitrate = a.Bitrate()
	}
	return d
}

func RegisterUploads(h *server.Hertz, svc *upload.Service, jobs *mediajobs.Jobs, authorize app.HandlerFunc) {
	a := uploadHandler{svc, jobs}
	group := h.Group("/api/v1/media", func(ctx context.Context, c *app.RequestContext) {
		c.Header("Cache-Control", "no-store")
		c.Next(ctx)
	})
	ordinary := group.Group("", middleware.Timeout(5*time.Second), authorize)
	ordinary.POST("/uploads", a.apply)
	ordinary.GET("/uploads", a.list)
	ordinary.GET("/:id", a.status)
	ordinary.POST("/:id/confirm", a.confirm)
	ordinary.GET("/:id/preview", a.preview)
	ordinary.DELETE("/:id", a.cancel)
	// Reconnect with authentication and a fresh snapshot before the server write deadline.
	group.GET("/:id/events", middleware.Timeout(8*time.Second), authorize, a.events)
}

func (a uploadHandler) apply(ctx context.Context, c *app.RequestContext) {
	var in struct {
		RequestID string `json:"request_id"`
		Size      int64  `json:"size"`
	}
	if !bindJSON(c, &in) {
		return
	}
	request, err := uuid.Parse(in.RequestID)
	if err != nil {
		response.Fail(c, apperr.InvalidUpload)
		return
	}
	grant, err := a.service.Apply(ctx, middleware.UserID(c), request, in.Size)
	if err != nil {
		response.Fail(c, err)
		return
	}
	data := map[string]any{"asset": describeAsset(grant.Asset)}
	if grant.URL != "" {
		data["upload_url"] = grant.URL
		data["headers"] = map[string]string{"If-None-Match": "*", "Content-Type": "video/mp4"}
		data["expires_at"] = grant.Asset.PutExpiresAt
	}
	response.Success(c, 200, data)
}

func mediaID(c *app.RequestContext) int64 {
	n, e := strconv.ParseInt(c.Param("id"), 10, 64)
	if e != nil || n <= 0 {
		return 0
	}
	return n
}

func (a uploadHandler) list(ctx context.Context, c *app.RequestContext) {
	var before int64
	if raw := c.Query("before"); raw != "" {
		id, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || id <= 0 {
			response.Fail(c, apperr.InvalidUpload)
			return
		}
		before = id
	}
	const limit = 20
	rows, err := a.service.List(ctx, middleware.UserID(c), before, limit+1)
	if err != nil {
		response.Fail(c, err)
		return
	}
	out := make([]assetDTO, 0, limit)
	for _, r := range rows[:min(len(rows), limit)] {
		out = append(out, describeAsset(r))
	}
	response.Success(c, 200, map[string]any{"items": out, "has_more": len(rows) > limit})
}

func (a uploadHandler) status(ctx context.Context, c *app.RequestContext) {
	asset, err := a.service.Get(ctx, middleware.UserID(c), mediaID(c))
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.Success(c, 200, describeAsset(asset))
}

func (a uploadHandler) confirm(ctx context.Context, c *app.RequestContext) {
	asset, err := a.service.Confirm(ctx, middleware.UserID(c), mediaID(c))
	if err != nil {
		response.Fail(c, err)
		return
	}
	code := 200
	if asset.State == media.Verifying {
		code = 202
	}
	response.Success(c, code, describeAsset(asset))
}

func (a uploadHandler) cancel(ctx context.Context, c *app.RequestContext) {
	if err := a.service.Cancel(ctx, middleware.UserID(c), mediaID(c)); err != nil {
		response.Fail(c, err)
		return
	}
	response.Success(c, 200, nil)
}

func (a uploadHandler) preview(ctx context.Context, c *app.RequestContext) {
	link, err := a.service.Preview(ctx, middleware.UserID(c), mediaID(c))
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.Success(c, 200, map[string]string{"url": link})
}

func (a uploadHandler) events(ctx context.Context, c *app.RequestContext) {
	owner, id := middleware.UserID(c), mediaID(c)
	current, err := a.service.Get(ctx, owner, id)
	if err != nil {
		response.Fail(c, err)
		return
	}
	terminal := func() bool { return current.State != media.Pending && current.State != media.Verifying }
	var wake <-chan *redis.Message
	if !terminal() {
		changes, closeSub, e := a.jobs.Watch(ctx, id)
		if e != nil {
			response.Fail(c, apperr.Unavailable)
			return
		}
		defer closeSub()
		// Subscribe first, then re-read to close the initial query/subscribe gap.
		current, err = a.service.Get(ctx, owner, id)
		if err != nil {
			response.Fail(c, err)
			return
		}
		wake = changes
	}
	c.Header("X-Accel-Buffering", "no")
	w := sse.NewWriter(c)
	defer w.Close()
	for {
		payload, _ := json.Marshal(describeAsset(current))
		if w.WriteEvent(strconv.FormatInt(current.StateVersion, 10), "media", payload) != nil || terminal() {
			return
		}
		select {
		case <-ctx.Done():
			return
		case _, ok := <-wake:
			if !ok {
				return
			}
			current, err = a.service.Get(ctx, owner, id)
			if err != nil {
				return
			}
		}
	}
}
