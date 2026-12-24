package interaction

import (
	"context"
	"errors"
	"sort"
	"strconv"
	"strings"
	"time"

	"frametide/internal/apperr"
	"frametide/internal/counter"
	"github.com/google/uuid"
)

const Partitions = 16
const Epoch = 1
const Batch = 500

func Partition(actor int64) int { return counter.Shard(actor) % Partitions }

type Kind uint8

const (
	VideoLikes Kind = iota
	CommentLikes
)

func (k Kind) String() string {
	if k == CommentLikes {
		return "comment"
	}
	return "video"
}
func (k Kind) Route(actor, target int64) int {
	if k == CommentLikes {
		return Partition(target)
	}
	return Partition(actor)
}

type Event struct {
	ID, Prev      string
	Actor, Target int64
	On            bool
	At            time.Time
}
type Progress struct {
	PartitionID  int
	Epoch, Fence int64
	Committed    string
}

var ErrGap = errors.New("stream discontinuity")
var ErrFenced = errors.New("stale partition worker")
var ErrRetry = errors.New("concurrent like change")

func streamID(id string) (uint64, uint64, bool) {
	a, b, found := strings.Cut(id, "-")
	m, e := strconv.ParseUint(a, 10, 64)
	n, f := strconv.ParseUint(b, 10, 64)
	return m, n, found && e == nil && f == nil
}
func (k Kind) Validate(p Progress, rows []Event) error {
	prev := p.Committed
	ms, seq, ok := streamID(prev)
	if p.Epoch != Epoch || !ok {
		return ErrGap
	}
	for _, r := range rows {
		m, s, valid := streamID(r.ID)
		if !valid || r.Prev != prev || m < ms || m == ms && s <= seq || r.Actor <= 0 || r.Target <= 0 || r.At.IsZero() || k.Route(r.Actor, r.Target) != p.PartitionID {
			return ErrGap
		}
		prev, ms, seq = r.ID, m, s
	}
	return nil
}

type Relations interface {
	Liked(context.Context, int64, []int64) (map[int64]bool, error)
}
type History interface {
	Public(context.Context, int64) (bool, error)
	Relations
	Likes(context.Context, int64, Page) ([]Entry, error)
}

// Observation bounds the lifetime of a read across an optional SQL lookup.
// Only the state adapter interprets its clock and revision format.
type Observation struct {
	Version    string
	DeadlineMS int64
}
type WriteState interface {
	Current(context.Context, int64, []int64, Observation) (bool, error)
	States(context.Context, int64, []int64) (map[int64]bool, Observation, error)
	Mutate(context.Context, int64, int64, bool, bool, Observation, uuid.UUID) (bool, error)
}
type Online interface {
	WriteState
	Pending(context.Context, int64) (map[int64]Event, error)
}
type Likes struct {
	DB     History
	Online Online
}

// Engine shares the revision-checked read and write paths across targets.
// The caller checks visibility before Set.
type Engine struct {
	DB     Relations
	Online WriteState
}

func (s Likes) engine() Engine { return Engine{s.DB, s.Online} }
func (s Likes) States(ctx context.Context, actor int64, ids []int64) (map[int64]bool, error) {
	return s.engine().States(ctx, actor, ids)
}

// A state absent from both the overlay and the bounded ZSet is unknown.
func (s Engine) resolve(ctx context.Context, actor int64, ids []int64) (map[int64]bool, Observation, error) {
	states, gen, err := s.Online.States(ctx, actor, ids)
	if err != nil {
		return nil, Observation{}, apperr.LikeBusy
	}
	var missing []int64
	for _, v := range ids {
		if _, known := states[v]; !known {
			missing = append(missing, v)
		}
	}
	if len(missing) > 0 {
		cold, e := s.DB.Liked(ctx, actor, missing)
		if e != nil {
			return nil, Observation{}, e
		}
		for _, id := range missing {
			states[id] = cold[id]
		}
	}
	return states, gen, nil
}
func (s Engine) States(ctx context.Context, actor int64, ids []int64) (map[int64]bool, error) {
	if actor == 0 || len(ids) == 0 {
		return map[int64]bool{}, nil
	}
	for range 4 {
		values, gen, err := s.resolve(ctx, actor, ids)
		if err != nil {
			return nil, err
		}
		current, err := s.Online.Current(ctx, actor, ids, gen)
		if err != nil {
			return nil, apperr.LikeBusy
		}
		if current {
			return values, nil
		}
	}
	return nil, apperr.LikeBusy
}

type Result struct {
	Liked   bool `json:"liked"`
	Changed bool `json:"changed"`
}

func (s Likes) Set(ctx context.Context, actor, id int64, on bool, op uuid.UUID) (Result, error) {
	if actor <= 0 || id <= 0 || op == uuid.Nil {
		return Result{}, apperr.InvalidOperation
	}
	if on {
		yes, err := s.DB.Public(ctx, id)
		if err != nil {
			return Result{}, err
		}
		if !yes {
			return Result{}, apperr.NotFound
		}
	}
	return s.engine().Set(ctx, actor, id, on, op)
}
func (s Engine) Set(ctx context.Context, actor, id int64, on bool, op uuid.UUID) (Result, error) {
	if actor <= 0 || id <= 0 || op == uuid.Nil {
		return Result{}, apperr.InvalidOperation
	}
	for range 6 {
		current, gen, err := s.resolve(ctx, actor, []int64{id})
		if err != nil {
			return Result{}, err
		}
		changed, err := s.Online.Mutate(ctx, actor, id, on, current[id], gen, op)
		if errors.Is(err, ErrRetry) {
			continue
		}
		if err != nil {
			return Result{}, err
		}
		return Result{Liked: on && changed || !changed && current[id], Changed: changed}, nil
	}
	return Result{}, apperr.LikeBusy
}
func before(e Entry, p Page) bool {
	return p.ID == 0 || e.CreatedAt.Before(p.Before) || e.CreatedAt.Equal(p.Before) && e.VideoID < p.ID
}
func (s Likes) List(ctx context.Context, actor int64, p Page) ([]Entry, error) {
	// Snapshot the overlay first. Fetch enough extra SQL rows for all possible removals.
	pending, err := s.Online.Pending(ctx, actor)
	if err != nil {
		return nil, apperr.LikeBusy
	}
	q := p
	q.Limit += len(pending)
	stored, err := s.DB.Likes(ctx, actor, q)
	if err != nil {
		return nil, err
	}
	rows := make([]Entry, 0, len(stored)+len(pending))
	for _, r := range stored {
		if _, exists := pending[r.VideoID]; !exists {
			rows = append(rows, r)
		}
	}
	for id, v := range pending {
		e := Entry{id, v.At}
		if v.On && before(e, p) {
			rows = append(rows, e)
		}
	}
	sort.Slice(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		return a.CreatedAt.After(b.CreatedAt) || a.CreatedAt.Equal(b.CreatedAt) && a.VideoID > b.VideoID
	})
	return rows[:min(len(rows), p.Limit)], nil
}
