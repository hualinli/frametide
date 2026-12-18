BEGIN;
CREATE TABLE follows (
    follower_id bigint NOT NULL REFERENCES users(id),
    followee_id bigint NOT NULL REFERENCES users(id),
    created_at timestamptz NOT NULL,
    PRIMARY KEY (follower_id,followee_id),
    CHECK (follower_id <> followee_id)
);
CREATE INDEX follows_outgoing ON follows(follower_id,created_at DESC,followee_id DESC);
CREATE INDEX follows_incoming ON follows(followee_id,created_at DESC,follower_id DESC);
CREATE TABLE profiles (
    user_id bigint PRIMARY KEY REFERENCES users(id),
    nickname text NOT NULL,
    bio text NOT NULL,
    avatar_id uuid,
    avatar_jpeg bytea,
    updated_at timestamptz NOT NULL,
    CHECK ((avatar_id IS NULL) = (avatar_jpeg IS NULL))
);
COMMIT;
