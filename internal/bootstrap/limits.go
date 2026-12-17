package bootstrap

import (
	"fmt"
	"strconv"

	"frametide/internal/media"
)

func loadLimits() (media.Limits, error) {
	l := media.Defaults()
	for _, setting := range []struct {
		name string
		dst  *int
		max  int
	}{
		{"FT_VIDEO_MB", &l.MaxMB, 500}, {"FT_COVER_MB", &l.CoverMB, 5},
		{"FT_MIN_SECONDS", &l.MinSeconds, 300}, {"FT_MAX_SECONDS", &l.MaxSeconds, 300},
		{"FT_LONG_EDGE", &l.LongEdge, 3840}, {"FT_SHORT_EDGE", &l.ShortEdge, 2160}, {"FT_MAX_FPS", &l.FPS, 60},
		{"FT_DRAFT_LIMIT", &l.Drafts, 10000}, {"FT_UPLOAD_LIMIT", &l.Active, 1000},
		{"FT_FRAME_PERCENT", &l.FramePercent, 99}, {"FT_PLAYBACK_SECONDS", &l.PlaybackSeconds, 3600}, {"FT_COVER_SECONDS", &l.CoverSeconds, 3600},
	} {
		n, err := strconv.Atoi(env(setting.name, strconv.Itoa(*setting.dst)))
		if err != nil || n < 1 || n > setting.max {
			return l, fmt.Errorf("invalid %s: expected 1..%d", setting.name, setting.max)
		}
		*setting.dst = n
	}
	if l.MinSeconds > l.MaxSeconds || l.ShortEdge > l.LongEdge {
		return l, fmt.Errorf("inconsistent media limits")
	}
	return l, nil
}
