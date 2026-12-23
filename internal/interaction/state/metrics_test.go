package state

import (
	"context"
	"testing"

	"github.com/prometheus/client_golang/prometheus"

	"frametide/internal/interaction"
)

func TestIndependentLikeMetrics(t *testing.T) {
	reg := prometheus.NewRegistry()
	for _, kind := range []interaction.Kind{interaction.VideoLikes, interaction.CommentLikes} {
		s := State{Kind: kind}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		s.Observe(ctx, nil, reg)
		s.writes.WithLabelValues("0", "changed").Inc()
	}
	metrics, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	for _, prefix := range []string{"frametide_like_", "frametide_comment_like_"} {
		found := false
		for _, m := range metrics {
			if m.GetName() == prefix+"mutations_total" {
				found = true
			}
		}
		if !found {
			t.Fatal(prefix)
		}
	}
}
