// Package feed owns candidate ordering, fanout policy and the pull fallback.
package feed

import (
	"context"
	"encoding/json"
	"frametide/internal/delivery"
	"time"

	"frametide/internal/outbox"
	"frametide/internal/video"
)

type Config struct {
	Small, Promote, FanBatch, Capacity, Window int
	TTL, BuildTTL                              time.Duration
}

func Defaults() Config {
	return Config{Small: 100, Promote: 10000, FanBatch: 500, Capacity: 120, Window: 40, TTL: time.Hour, BuildTTL: time.Minute}
}

type Position struct {
	At time.Time
	ID int64
}

func (p Position) Before(q Position) bool {
	return p.At.Before(q.At) || p.At.Equal(q.At) && p.ID < q.ID
}

type Fan struct {
	ID        int64
	CreatedAt time.Time
}
type Audience interface {
	Size(ctx context.Context, author int64) (count int64, pull bool, err error)
	Promote(context.Context, int64, time.Time) error
	Fans(context.Context, int64, Fan, int) ([]Fan, error)
}
type Pusher interface {
	Push(context.Context, []Fan, Position) error
}
type Distributor struct {
	DB     Audience
	Boxes  Pusher
	Config Config
}

var ErrInvalid = delivery.Invalid("invalid_video_publication")

func (d Distributor) Distribute(ctx context.Context, raw []byte) error {
	var e outbox.Event
	if json.Unmarshal(raw, &e) != nil || e.ID <= 0 || e.EventType != video.FirstPublished || e.SchemaVersion != 1 {
		return ErrInvalid
	}
	var v video.Publication
	if json.Unmarshal(e.Payload, &v) != nil || v.AuthorID <= 0 || v.VideoID <= 0 || e.AggregateID != v.VideoID || v.Micros <= 0 || v.Micros != e.CreatedAt.UnixMicro() {
		return ErrInvalid
	}
	count, pull, err := d.DB.Size(ctx, v.AuthorID)
	if err != nil || pull {
		return err
	}
	if count >= int64(d.Config.Promote) {
		return d.DB.Promote(ctx, v.AuthorID, time.Now().UTC())
	}
	var cursor Fan
	pos := Position{At: time.UnixMicro(v.Micros).UTC(), ID: v.VideoID}
	for {
		fans, err := d.DB.Fans(ctx, v.AuthorID, cursor, d.Config.FanBatch)
		if err != nil {
			return err
		}
		if len(fans) == 0 {
			return nil
		}
		if err = d.Boxes.Push(ctx, fans, pos); err != nil {
			return err
		}
		if len(fans) < d.Config.FanBatch {
			return nil
		}
		cursor = fans[len(fans)-1]
	}
}
