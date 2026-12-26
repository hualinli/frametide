BEGIN;
DROP TABLE kafka_dead_letters,outbox_dead_letters;
DROP INDEX outbox_dispatch;
ALTER TABLE outbox_events DROP COLUMN attempts,DROP COLUMN next_attempt_at,DROP COLUMN last_error;
COMMIT;
