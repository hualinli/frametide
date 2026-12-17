package video

import (
	"testing"
	"time"

	"frametide/internal/media"
)

func TestDraftThroughDeletion(t *testing.T) {
	now := time.Date(2026, 12, 16, 0, 0, 0, 0, time.UTC)
	a := media.Asset{Upload: media.Upload{ID: 101, OwnerID: 1, Kind: media.Source, TargetVideoID: 11}, State: media.Ready}
	v, err := NewDraft(a, now)
	if err != nil || v.CanPlay(0, a) || !v.CanPlay(1, a) {
		t.Fatal("draft access")
	}
	b := a
	b.ID = 102
	b.ExpectedVideoVersion = 1
	for _, mutate := range []func(*media.Asset){
		func(m *media.Asset) { m.OwnerID = 2 },
		func(m *media.Asset) { m.TargetVideoID = 22 },
		func(m *media.Asset) { m.Kind = media.Cover },
		func(m *media.Asset) { m.State = media.Verifying },
		func(m *media.Asset) { m.ExpectedVideoVersion = 2 },
	} {
		bad, original := b, v
		mutate(&bad)
		if _, err := v.Replace(1, media.Source, bad, now); err == nil || v != original {
			t.Fatal("invalid binding accepted")
		}
	}
	if old, err := v.Replace(1, media.Source, b, now); err != nil || old != 101 || v.Version != 2 {
		t.Fatal("draft replacement")
	}
	if _, err := v.Publish(2, 2, Public, b, now); err == nil {
		t.Fatal("wrong author")
	}
	if _, err := v.Publish(1, 2, Public, a, now); err == nil {
		t.Fatal("stale source")
	}
	if _, err := v.Publish(1, 2, Public, b, now); err == nil {
		t.Fatal("incomplete draft")
	}
	v.Title = "demo"
	v.GeneratedID = 104
	priv := v
	if dispatch, err := priv.Publish(1, 2, Private, b, now); err != nil || dispatch || priv.CanPlay(0, b) {
		t.Fatal("private release")
	}
	first := now.Add(time.Hour)
	if priv.SetVisibility(1, 3, Public, first) != nil || priv.FirstPublicAt != first || priv.PublishedAt != now {
		t.Fatal("private first release")
	}
	if dispatch, err := v.Publish(1, 2, Public, b, now); err != nil || !dispatch || !v.CanPlay(0, b) {
		t.Fatal("public release")
	}
	if dispatch, err := v.Publish(1, 3, Public, b, now); err == nil || dispatch {
		t.Fatal("duplicate release")
	}
	a.ExpectedVideoVersion = 3
	if _, err := v.Replace(1, media.Source, a, now); err == nil {
		t.Fatal("post-publication replacement")
	}
	cover := a
	cover.Kind, cover.ID = media.Cover, 103
	if _, err := v.Replace(1, media.Cover, cover, now); err != nil {
		t.Fatal(err)
	}
	if v.SetVisibility(1, 4, Private, now) != nil || v.CanPlay(0, b) || !v.CanPlay(1, b) {
		t.Fatal("private access")
	}
	if v.SetVisibility(1, 5, Public, now.Add(time.Hour)) != nil || v.PublishedAt != now || v.FirstPublicAt != now {
		t.Fatal("changed publication time")
	}
	v.Moderation = Removed
	if v.CanPlay(1, b) || v.CanPlay(0, b) {
		t.Fatal("removed content")
	}
	ids, err := v.Delete(1, 6, now.Add(2*time.Hour))
	if err != nil || len(ids) != 3 || ids[0] != 102 || ids[1] != 103 || v.SourceID != 0 || v.CoverID != 0 {
		t.Fatal("detach")
	}
	if ids, err = v.Delete(1, 6, now); err != nil || len(ids) != 0 {
		t.Fatal("delete repeated")
	}
	if _, err := v.Publish(1, 7, Public, b, now); err == nil {
		t.Fatal("resurrected")
	}
}
