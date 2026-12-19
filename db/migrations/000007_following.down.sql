BEGIN;
DROP INDEX videos_author_timeline;
DROP TABLE feed_pull_authors,outbox_events;
COMMIT;
