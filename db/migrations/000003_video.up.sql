BEGIN;
ALTER TABLE videos ADD COLUMN first_public_at timestamptz,
    ADD COLUMN generated_cover_media_id bigint UNIQUE REFERENCES media_assets(id);
UPDATE videos SET first_public_at = published_at WHERE status='published' AND visibility='public';
DROP INDEX videos_latest;
CREATE INDEX videos_latest ON videos(first_public_at DESC,id DESC)
    WHERE status='published' AND visibility='public' AND moderation='normal';
CREATE INDEX videos_manage ON videos(author_id,updated_at DESC,id DESC) WHERE status <> 'deleted';
CREATE INDEX media_reserved ON media_assets(owner_id,state) WHERE kind='source';
COMMIT;
