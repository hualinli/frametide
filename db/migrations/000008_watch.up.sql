BEGIN;
CREATE TABLE watch_sessions (
    session_id uuid PRIMARY KEY,
    viewer_id bigint REFERENCES users(id),
    video_id bigint NOT NULL REFERENCES videos(id),
    source text NOT NULL,
    started_at timestamptz NOT NULL,
    observed_at timestamptz NOT NULL,
    seq bigint NOT NULL,
    position_ms bigint NOT NULL,
    watched_ms bigint NOT NULL,
    first_frame_ms bigint,
    completions bigint NOT NULL,
    replays bigint NOT NULL,
    finished boolean NOT NULL,
    qualified boolean NOT NULL
);
CREATE INDEX watch_sessions_age ON watch_sessions(started_at);
CREATE TABLE watch_history (
    user_id bigint NOT NULL REFERENCES users(id),
    video_id bigint NOT NULL REFERENCES videos(id),
    session_id uuid NOT NULL,
    observed_at timestamptz NOT NULL,
    position_ms bigint NOT NULL,
    seq bigint NOT NULL,
    PRIMARY KEY(user_id,video_id)
);
CREATE INDEX watch_history_page ON watch_history(user_id,observed_at DESC,video_id DESC);
CREATE TABLE watch_minutes (
    minute timestamptz NOT NULL,
    video_id bigint NOT NULL REFERENCES videos(id),
    source text NOT NULL,
    impressions bigint NOT NULL,
    starts bigint NOT NULL,
    views bigint NOT NULL,
    completed bigint NOT NULL,
    skips bigint NOT NULL,
    replays bigint NOT NULL,
    watched_ms bigint NOT NULL,
    PRIMARY KEY(video_id,minute,source)
);
CREATE TABLE video_view_counts (
    video_id bigint PRIMARY KEY REFERENCES videos(id),
    views bigint NOT NULL CHECK(views>=0)
);
COMMIT;
