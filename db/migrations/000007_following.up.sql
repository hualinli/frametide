BEGIN;
CREATE TABLE outbox_events (
    id bigint PRIMARY KEY,
    event_type text NOT NULL,
    aggregate_id bigint NOT NULL,
    schema_version integer NOT NULL,
    payload jsonb NOT NULL,
    created_at timestamptz NOT NULL
);
CREATE TABLE feed_pull_authors (
    author_id bigint PRIMARY KEY REFERENCES users(id),
    promoted_at timestamptz NOT NULL
);
-- Include previously public hidden works for cache reconstruction. Always
-- check current visibility at read time.
CREATE INDEX videos_author_timeline
    ON videos(author_id,first_public_at DESC,id DESC)
    WHERE first_public_at IS NOT NULL AND status='published';
COMMIT;
