package media

// Deployments may tighten the format limits enforced by the domain and sandbox.
type Limits struct {
	MaxMB           int `json:"max_mb"`
	CoverMB         int `json:"cover_mb"`
	MinSeconds      int `json:"min_seconds"`
	MaxSeconds      int `json:"max_seconds"`
	LongEdge        int `json:"long_edge"`
	ShortEdge       int `json:"short_edge"`
	FPS             int `json:"fps"`
	Drafts          int `json:"drafts"`
	Active          int `json:"active"`
	FramePercent    int `json:"frame_percent"`
	PlaybackSeconds int `json:"playback_seconds"`
	CoverSeconds    int `json:"cover_seconds"`
}

func Defaults() Limits {
	return Limits{MaxMB: 500, CoverMB: 5, MinSeconds: 1, MaxSeconds: 300, LongEdge: 3840, ShortEdge: 2160, FPS: 60, Drafts: 20, Active: 5, FramePercent: 10, PlaybackSeconds: 60, CoverSeconds: 300}
}
