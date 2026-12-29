BEGIN;
CREATE INDEX comments_live_replies ON comments(root_id,created_at,id)
    WHERE root_id IS NOT NULL AND deleted_at IS NULL;
DROP INDEX comments_thread;
COMMIT;
