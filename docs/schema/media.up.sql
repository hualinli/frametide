-- Proposed storage only. Supply all values (including timestamps and versions) from Go.
BEGIN;
CREATE TABLE media_assets (
    id                     bigint PRIMARY KEY,
    owner_id               bigint NOT NULL REFERENCES users(id),
    upload_request_id      uuid NOT NULL,
    kind                   text NOT NULL,
    target_video_id        bigint NOT NULL,
    expected_video_version bigint,
    bucket                 text NOT NULL,
    object_key             text NOT NULL,
    state                  text NOT NULL,
    state_version          bigint NOT NULL,
    revision               bigint NOT NULL,
    declared_bytes         bigint NOT NULL,
    actual_bytes           bigint,
    content_type           text,
    etag                   text,
    width                  integer,
    height                 integer,
    duration_ms            integer,
    video_codec            text,
    audio_codec            text,
    failure_code           text,
    created_at             timestamptz NOT NULL,
    updated_at             timestamptz NOT NULL,
    put_expires_at         timestamptz NOT NULL,
    confirm_deadline       timestamptz NOT NULL,
    verified_at            timestamptz,
    delete_not_before      timestamptz,
    deleted_at             timestamptz,
    next_check_at          timestamptz,
    lease_token            uuid,
    lease_until            timestamptz,
    attempts               integer NOT NULL,
    UNIQUE (owner_id, upload_request_id),
    UNIQUE (bucket, object_key),
    CHECK (state_version > 0 AND revision > 0 AND attempts >= 0),
    CHECK (declared_bytes > 0 AND actual_bytes >= 0)
);
CREATE INDEX media_target ON media_assets(target_video_id);
CREATE INDEX media_owner_uploads ON media_assets(owner_id, created_at DESC, id DESC);
CREATE INDEX media_confirm_expiry ON media_assets(state, confirm_deadline, id);
CREATE INDEX media_due ON media_assets(next_check_at, id) WHERE next_check_at IS NOT NULL;

CREATE TABLE videos (
    id                bigint PRIMARY KEY,
    author_id         bigint NOT NULL REFERENCES users(id),
    source_media_id   bigint UNIQUE REFERENCES media_assets(id),
    cover_media_id    bigint UNIQUE REFERENCES media_assets(id),
    title             text NOT NULL,
    description       text NOT NULL,
    status            text NOT NULL,
    visibility        text NOT NULL,
    moderation        text NOT NULL,
    version           bigint NOT NULL CHECK (version > 0),
    created_at        timestamptz NOT NULL,
    updated_at        timestamptz NOT NULL,
    published_at      timestamptz,
    deleted_at        timestamptz
);
CREATE INDEX videos_drafts ON videos(author_id, updated_at DESC, id DESC) WHERE status = 'draft';
CREATE INDEX videos_by_author ON videos(author_id, published_at DESC, id DESC) WHERE status = 'published';
CREATE INDEX videos_latest ON videos(published_at DESC, id DESC)
    WHERE status = 'published' AND visibility = 'public' AND moderation = 'normal';

CREATE TABLE outbox_events (
    id                bigint PRIMARY KEY,
    event_type        text NOT NULL,
    aggregate_id      bigint NOT NULL,
    aggregate_version bigint NOT NULL,
    schema_version    integer NOT NULL,
    payload           jsonb NOT NULL,
    created_at        timestamptz NOT NULL,
    UNIQUE (event_type, aggregate_id, aggregate_version)
);
COMMIT;
