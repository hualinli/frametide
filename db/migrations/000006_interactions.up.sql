BEGIN;
LOCK TABLE follows, videos IN SHARE ROW EXCLUSIVE MODE;
CREATE TABLE follower_counts (
    target bigint NOT NULL REFERENCES users(id),
    shard smallint NOT NULL CHECK(shard BETWEEN 0 AND 63),
    n bigint NOT NULL CHECK(n>=0),
    PRIMARY KEY(target,shard)
) WITH (fillfactor=80);
-- Match counter.Shard, including the epoch and node bits of historical Snowflakes.
INSERT INTO follower_counts(target,shard,n)
SELECT followee_id, ((follower_id # (follower_id >> 12) # (follower_id >> 22)
    # (follower_id >> 34) # (follower_id >> 46) # (follower_id >> 56)) & 63), count(*)
FROM follows GROUP BY 1,2;
CREATE TABLE user_counts (
    user_id bigint PRIMARY KEY REFERENCES users(id),
    following bigint NOT NULL CHECK(following>=0),
    public_videos bigint NOT NULL CHECK(public_videos>=0),
    received_likes bigint NOT NULL CHECK(received_likes>=0)
);
INSERT INTO user_counts
SELECT u.id, (SELECT count(*) FROM follows WHERE follower_id=u.id),
       (SELECT count(*) FROM videos WHERE author_id=u.id AND status='published'
          AND visibility='public' AND moderation='normal'),0 FROM users u;

CREATE TABLE video_favorites (
    user_id bigint NOT NULL REFERENCES users(id),
    video_id bigint NOT NULL REFERENCES videos(id),
    created_at timestamptz NOT NULL,
    PRIMARY KEY(user_id,video_id)
);
CREATE INDEX favorite_history ON video_favorites(user_id,created_at DESC,video_id DESC);
CREATE TABLE favorite_counts (
    target bigint NOT NULL REFERENCES videos(id),
    shard smallint NOT NULL CHECK(shard BETWEEN 0 AND 63),
    n bigint NOT NULL CHECK(n>=0),
    PRIMARY KEY(target,shard)
) WITH (fillfactor=80);
CREATE TABLE favorite_folders (
    id bigint PRIMARY KEY,
    user_id bigint NOT NULL REFERENCES users(id),
    name text NOT NULL,
    created_at timestamptz NOT NULL,
    UNIQUE(user_id,id)
);
CREATE TABLE favorite_items (
    user_id bigint NOT NULL,
    folder_id bigint NOT NULL,
    video_id bigint NOT NULL,
    PRIMARY KEY(user_id,folder_id,video_id),
    FOREIGN KEY(user_id,folder_id) REFERENCES favorite_folders(user_id,id),
    FOREIGN KEY(user_id,video_id) REFERENCES video_favorites(user_id,video_id)
);
CREATE INDEX favorite_memberships ON favorite_items(user_id,video_id);
CREATE TABLE video_likes (
    user_id bigint NOT NULL REFERENCES users(id),
    video_id bigint NOT NULL REFERENCES videos(id),
    created_at timestamptz NOT NULL,
    PRIMARY KEY(user_id,video_id)
);
CREATE INDEX likes_history ON video_likes(user_id,created_at DESC,video_id DESC);
CREATE TABLE video_like_counts (
    video_id bigint PRIMARY KEY REFERENCES videos(id),
    n bigint NOT NULL CHECK(n>=0),
    version bigint NOT NULL CHECK(version>0)
);
CREATE TABLE like_progress (
    partition_id integer PRIMARY KEY,
    epoch bigint NOT NULL,
    fence bigint NOT NULL,
    committed text NOT NULL
);
INSERT INTO like_progress SELECT i,1,0,'0-0' FROM generate_series(0,15) i;
COMMIT;
