-- Deferred features. No FK from a view event to the playback request path.
BEGIN;
CREATE TABLE topics (
    id         bigint PRIMARY KEY CHECK (id > 0),
    name       text NOT NULL,
    name_key   text NOT NULL UNIQUE,
    created_at timestamptz NOT NULL
);
CREATE TABLE video_topics (
    video_id bigint NOT NULL REFERENCES videos(id),
    topic_id bigint NOT NULL REFERENCES topics(id),
    PRIMARY KEY(video_id, topic_id)
);
CREATE INDEX video_topics_lookup ON video_topics(topic_id, video_id);

-- Create on demand. Absence of a stats row means zero.
CREATE TABLE video_stats (
    video_id       bigint PRIMARY KEY REFERENCES videos(id),
    play_count     bigint NOT NULL CHECK (play_count >= 0),
    like_count     bigint NOT NULL CHECK (like_count >= 0),
    comment_count  bigint NOT NULL CHECK (comment_count >= 0),
    favorite_count bigint NOT NULL CHECK (favorite_count >= 0),
    repost_count   bigint NOT NULL CHECK (repost_count >= 0),
    updated_at     timestamptz NOT NULL
);

-- Signed-in users only, one current resume point per user and published video.
CREATE TABLE watch_progress (
    user_id     bigint NOT NULL REFERENCES users(id),
    video_id    bigint NOT NULL REFERENCES videos(id),
    position_ms integer NOT NULL CHECK (position_ms >= 0),
    completed   boolean NOT NULL,
    watched_at  timestamptz NOT NULL,
    PRIMARY KEY(user_id, video_id)
);
CREATE INDEX watch_recent ON watch_progress(user_id, watched_at DESC, video_id DESC);
CREATE INDEX watch_video ON watch_progress(video_id);
COMMIT;
