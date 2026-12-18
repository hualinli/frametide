package social

import (
	"context"
	"errors"
	"testing"
)

type offline struct{}

func (offline) Lookup(context.Context, int64, []int64) ([]int64, error) {
	return nil, errors.New("offline")
}
func (offline) Invalidate(context.Context, int64) {}

type fallback struct{ Store }

func (fallback) Targets(_ context.Context, _ int64, ids []int64, reverse bool) ([]int64, error) {
	if reverse {
		return ids[:1], nil
	}
	return ids, nil
}
func TestFallback(t *testing.T) {
	for _, cache := range []Cache{nil, offline{}} {
		svc := Service{Store: fallback{}, Cache: cache}
		result, err := svc.Relations(t.Context(), 1, []int64{2, 3})
		if err != nil || !result[2].Following || !result[2].FollowedBy || !result[3].Following || result[3].FollowedBy {
			t.Fatal(result, err)
		}
	}
}
