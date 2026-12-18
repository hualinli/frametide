package social

import (
	"bytes"
	"context"
	"image"
	"image/jpeg"
	"image/png"
	"strings"
	"testing"
	"time"

	"frametide/internal/apperr"
	"github.com/google/uuid"
)

type profileStub struct {
	ProfileStore
	nickname string
	data     []byte
}

func (p *profileStub) SaveText(_ context.Context, _ int64, nick, _ string, _ time.Time) error {
	p.nickname = nick
	return nil
}
func (p *profileStub) SaveAvatar(_ context.Context, _ int64, _ uuid.UUID, data []byte, _ time.Time) error {
	p.data = data
	return nil
}
func TestProfile(t *testing.T) {
	db := &profileStub{}
	p := NewProfiles(db)
	ctx := t.Context()
	if err := p.Edit(ctx, 1, "  帧潮 ", ""); err != nil || db.nickname != "帧潮" {
		t.Fatal(err)
	}
	if p.Edit(ctx, 1, strings.Repeat("潮", 33), "") != apperr.InvalidProfile || p.Edit(ctx, 1, "", strings.Repeat("海", 201)) != apperr.InvalidProfile {
		t.Fatal("accepted invalid text")
	}
	if p.Upload(ctx, 1, []byte("bad")) != apperr.InvalidAvatar {
		t.Fatal("accepted invalid image")
	}
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewRGBA(image.Rect(0, 0, 320, 640))); err != nil {
		t.Fatal(err)
	}
	if err := p.Upload(ctx, 1, b.Bytes()); err != nil {
		t.Fatal(err)
	}
	info, err := jpeg.DecodeConfig(bytes.NewReader(db.data))
	if err != nil || info.Width != 128 || info.Height != 256 {
		t.Fatal(info, err)
	}
}
