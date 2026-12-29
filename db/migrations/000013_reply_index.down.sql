BEGIN;
CREATE INDEX comments_thread ON comments(root_id,created_at,id) WHERE deleted_at IS NULL;
DROP INDEX comments_live_replies;
COMMIT;
