BEGIN;
CREATE TABLE comments (
    id bigint PRIMARY KEY,
    video_id bigint NOT NULL REFERENCES videos(id),
    author_id bigint NOT NULL REFERENCES users(id),
    request_id uuid NOT NULL,
    root_id bigint REFERENCES comments(id),
    parent_id bigint REFERENCES comments(id),
    body text NOT NULL,
    likes bigint NOT NULL CHECK (likes >= 0),
    created_at timestamptz NOT NULL,
    deleted_at timestamptz,
    UNIQUE(author_id,request_id),
    CHECK ((root_id IS NULL) = (parent_id IS NULL))
);
CREATE INDEX comments_latest ON comments(video_id,created_at DESC,id DESC) WHERE root_id IS NULL;
CREATE INDEX comments_hot ON comments(video_id,likes DESC,created_at DESC,id DESC) WHERE root_id IS NULL;
CREATE INDEX comments_thread ON comments(root_id,created_at,id) WHERE deleted_at IS NULL;
CREATE TABLE comment_likes (
    comment_id bigint NOT NULL REFERENCES comments(id),
    user_id bigint NOT NULL REFERENCES users(id),
    created_at timestamptz NOT NULL,
    PRIMARY KEY(comment_id,user_id)
);
CREATE TABLE comment_counts (
    target bigint NOT NULL REFERENCES videos(id),
    shard smallint NOT NULL CHECK(shard BETWEEN 0 AND 63),
    n bigint NOT NULL CHECK(n>=0),
    PRIMARY KEY(target,shard)
) WITH (fillfactor=80);
CREATE TABLE reply_counts (
    target bigint NOT NULL REFERENCES comments(id),
    shard smallint NOT NULL CHECK(shard BETWEEN 0 AND 63),
    n bigint NOT NULL CHECK(n>=0),
    PRIMARY KEY(target,shard)
) WITH (fillfactor=80);
COMMIT;
