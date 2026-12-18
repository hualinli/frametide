// Package video owns authorship, publication and viewing rules.
package video

import (
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"frametide/internal/media"
)

type Status string
type Visibility string
type Moderation string

const (
	Draft     Status     = "draft"
	Published Status     = "published"
	Deleted   Status     = "deleted"
	Public    Visibility = "public"
	Private   Visibility = "private"
	Normal    Moderation = "normal"
	Removed   Moderation = "removed"
)

var (
	ErrConflict  = errors.New("stale video or invalid state")
	ErrForbidden = errors.New("not the author")
	ErrBinding   = errors.New("invalid media binding")
)

type Video struct {
	ID, AuthorID, SourceID, CoverID, GeneratedID, Version       int64
	Title, Description                                          string
	Status                                                      Status
	Visibility                                                  Visibility
	Moderation                                                  Moderation
	CreatedAt, UpdatedAt, PublishedAt, FirstPublicAt, DeletedAt time.Time
}

func (v Video) matches(a media.Asset, k media.Kind) bool {
	return a.ID > 0 && a.State == media.Ready && a.Kind == k && a.OwnerID == v.AuthorID && a.TargetVideoID == v.ID
}

func NewDraft(a media.Asset, now time.Time) (Video, error) {
	v := Video{ID: a.TargetVideoID, AuthorID: a.OwnerID, SourceID: a.ID, Version: 1, Status: Draft,
		Visibility: Private, Moderation: Normal, CreatedAt: now, UpdatedAt: now}
	if v.ID <= 0 || v.AuthorID <= 0 || !v.matches(a, media.Source) || a.ExpectedVideoVersion != 0 {
		return Video{}, ErrBinding
	}
	return v, nil
}

func (v Video) canEdit(author, expected int64) error {
	if author <= 0 || v.AuthorID != author {
		return ErrForbidden
	}
	if v.Version != expected || (v.Status != Draft && v.Status != Published) {
		return ErrConflict
	}
	return nil
}

func (v *Video) touch(now time.Time) {
	v.Version++
	v.UpdatedAt = now
}

// Replace returns the detached asset ID (zero if there was no cover).
func (v *Video) Replace(author int64, k media.Kind, a media.Asset, now time.Time) (int64, error) {
	if err := v.canEdit(author, a.ExpectedVideoVersion); err != nil {
		return 0, err
	}
	if !v.matches(a, k) || a.ID == v.SourceID || a.ID == v.CoverID {
		return 0, ErrBinding
	}
	var old int64
	switch k {
	case media.Source:
		if v.Status != Draft || v.GeneratedID != 0 {
			return 0, ErrConflict
		}
		old, v.SourceID = v.SourceID, a.ID
	case media.Generated:
		if v.GeneratedID != 0 {
			return 0, ErrConflict
		}
		v.GeneratedID = a.ID
	case media.Cover:
		old, v.CoverID = v.CoverID, a.ID
	default:
		return 0, ErrBinding
	}
	v.touch(now)
	return old, nil
}

// Publish returns whether the caller must append a public distribution event.
func (v *Video) Publish(author, expected int64, visibility Visibility, source media.Asset, now time.Time) (bool, error) {
	if err := v.canEdit(author, expected); err != nil {
		return false, err
	}
	if v.ActiveCover() == 0 || strings.TrimSpace(v.Title) == "" || v.Status != Draft || v.Moderation != Normal || (visibility != Public && visibility != Private) {
		return false, ErrConflict
	}
	if v.SourceID != source.ID || !v.matches(source, media.Source) {
		return false, ErrBinding
	}
	v.Status, v.Visibility, v.PublishedAt = Published, visibility, now
	v.touch(now)
	if visibility == Public {
		v.FirstPublicAt = now
		return true, nil
	}
	return false, nil
}

func (v *Video) SetVisibility(author, expected int64, scope Visibility, now time.Time) error {
	if err := v.canEdit(author, expected); err != nil {
		return err
	}
	if v.Moderation != Normal || v.Status != Published || (scope != Public && scope != Private) {
		return ErrConflict
	}
	if scope != v.Visibility {
		if scope == Public && v.FirstPublicAt.IsZero() {
			v.FirstPublicAt = now
		}
		v.Visibility = scope
		v.touch(now)
	}
	return nil
}

func (v Video) CanPlay(viewer int64, source media.Asset) bool {
	if v.Moderation != Normal || v.SourceID != source.ID || !v.matches(source, media.Source) {
		return false
	}
	switch v.Status {
	case Draft:
		return viewer > 0 && viewer == v.AuthorID
	case Published:
		return v.Visibility == Public || (v.Visibility == Private && viewer > 0 && viewer == v.AuthorID)
	default:
		return false
	}
}

func (v *Video) Delete(author, expected int64, now time.Time) ([]int64, error) {
	if author <= 0 || v.AuthorID != author {
		return nil, ErrForbidden
	}
	if v.Status == Deleted {
		return nil, nil
	}
	if err := v.canEdit(author, expected); err != nil {
		return nil, err
	}
	ids := []int64{v.SourceID}
	if v.CoverID != 0 {
		ids = append(ids, v.CoverID)
	}
	if v.GeneratedID != 0 {
		ids = append(ids, v.GeneratedID)
	}
	v.SourceID, v.CoverID, v.GeneratedID = 0, 0, 0
	v.Status, v.DeletedAt = Deleted, now
	v.touch(now)
	return ids, nil
}

func (v Video) ActiveCover() int64 {
	if v.CoverID != 0 {
		return v.CoverID
	}
	return v.GeneratedID
}

func (v *Video) Edit(owner, version int64, title, description string, now time.Time) error {
	if err := v.canEdit(owner, version); err != nil {
		return err
	}
	if err := v.setText(title, description, v.Status == Published); err != nil {
		return err
	}
	v.touch(now)
	return nil
}
func (v *Video) setText(title, description string, required bool) error {
	title = strings.TrimSpace(title)
	if (title == "" && required) || utf8.RuneCountInString(title) > 100 || utf8.RuneCountInString(description) > 2000 || strings.ContainsRune(title+description, 0) {
		return ErrBinding
	}
	v.Title, v.Description = title, description

	return nil
}

func (v Video) PublicContribution() int64 {
	if v.Status == Published && v.Visibility == Public && v.Moderation == Normal {
		return 1
	}
	return 0
}
