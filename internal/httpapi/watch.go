package httpapi

import (
	"context"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/prometheus/client_golang/prometheus"

	"frametide/internal/apperr"
	"frametide/internal/httpapi/middleware"
	"frametide/internal/httpapi/response"
	"frametide/internal/video"
	"frametide/internal/watch"
)

func RegisterWatch(h *server.Hertz, svc watch.Service, videos *video.Service, auth app.HandlerFunc, registry prometheus.Registerer) {
	events := prometheus.NewCounterVec(prometheus.CounterOpts{Name: "frametide_watch_samples_total", Help: "Playback observations by admission outcome, including retries."}, []string{"outcome"})
	registry.MustRegister(events)
	group := h.Group("/api/v1", middleware.Timeout(5*time.Second), func(ctx context.Context, c *app.RequestContext) {
		c.Header("Cache-Control", "private, no-store")
		c.Next(ctx)
	})
	group.POST("/playback/events", middleware.OptionalSession(auth), func(ctx context.Context, c *app.RequestContext) {
		var in struct {
			Samples []watch.Sample `json:"samples"`
		}
		if !bindJSON(c, &in) {
			return
		}
		accepted, err := svc.Report(ctx, middleware.UserID(c), in.Samples)
		if err != nil {
			events.WithLabelValues("failed").Add(float64(len(in.Samples)))
			response.Fail(c, err)
			return
		}
		events.WithLabelValues("accepted").Add(float64(accepted))
		events.WithLabelValues("filtered").Add(float64(len(in.Samples) - accepted))
		response.Success(c, 202, map[string]int{"accepted": accepted})
	})
	group.GET("/me/history", auth, func(ctx context.Context, c *app.RequestContext) {
		var page pageParams
		if !pagination(c, &page) {
			response.Fail(c, apperr.InvalidPage)
			return
		}
		viewer := middleware.UserID(c)
		rows, err := svc.DB.History(ctx, viewer, page.Before, page.BeforeID, page.Limit)
		if err != nil {
			response.Fail(c, err)
			return
		}
		next := ""
		if len(rows) == page.Limit {
			rows = rows[:len(rows)-1]
			last := rows[len(rows)-1]
			next = encodeCursor(last.ObservedAt, last.VideoID)
		}
		items := make([]map[string]any, 0, len(rows))
		if len(rows) > 0 {
			ids := make([]int64, len(rows))
			for i, r := range rows {
				ids[i] = r.VideoID
			}
			visible, e := videos.List(ctx, viewer, video.Filter{IDs: ids, Limit: len(ids)})
			if e != nil {
				response.Fail(c, e)
				return
			}
			byID := map[int64]video.Item{}
			for _, v := range visible {
				byID[v.ID] = v
			}
			for _, r := range rows {
				if v, ok := byID[r.VideoID]; ok {
					item := describeVideo(v)
					item["position_ms"] = r.PositionMS
					item["added_at"] = r.ObservedAt
					items = append(items, item)
				}
			}
		}
		response.Success(c, 200, map[string]any{"items": items, "has_more": next != "", "next_cursor": next})
	})
	group.GET("/videos/:id/analytics", auth, func(ctx context.Context, c *app.RequestContext) {
		since := time.Now().UTC().Truncate(time.Minute).Add(-59 * time.Minute)
		rows, e := svc.DB.Analytics(ctx, middleware.UserID(c), mediaID(c), since)
		if e != nil {
			response.Fail(c, e)
			return
		}
		response.Success(c, 200, map[string]any{"since": since, "items": rows})
	})
}
