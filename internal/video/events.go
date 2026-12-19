package video

import (
	"encoding/json"
	"frametide/internal/outbox"
)

const FirstPublished = "video.first_published"

type Publication struct {
	AuthorID int64 `json:"author_id,string"`
	VideoID  int64 `json:"video_id,string"`
	Micros   int64 `json:"first_public_us"`
}

func (v Video) publication(id int64) (outbox.Event, error) {
	payload, err := json.Marshal(Publication{AuthorID: v.AuthorID, VideoID: v.ID, Micros: v.FirstPublicAt.UnixMicro()})
	return outbox.Event{ID: id, AggregateID: v.ID, EventType: FirstPublished, SchemaVersion: 1, Payload: payload, CreatedAt: v.FirstPublicAt}, err
}
