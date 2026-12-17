BEGIN;
ALTER TABLE videos ADD COLUMN cover_due_at timestamptz;
UPDATE videos SET cover_due_at=created_at WHERE status='draft' AND generated_cover_media_id IS NULL;
CREATE INDEX videos_cover_jobs ON videos(cover_due_at,id) WHERE cover_due_at IS NOT NULL;
COMMIT;
