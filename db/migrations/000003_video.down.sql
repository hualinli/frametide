BEGIN;
DROP INDEX media_reserved;
DROP INDEX videos_manage;
DROP INDEX videos_latest;
CREATE INDEX videos_latest ON videos(published_at DESC,id DESC)
    WHERE status='published' AND visibility='public' AND moderation='normal';
ALTER TABLE videos DROP COLUMN first_public_at, DROP COLUMN generated_cover_media_id;
COMMIT;
