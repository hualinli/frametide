BEGIN;
ALTER TABLE outbox_events ADD COLUMN attempts integer, ADD COLUMN next_attempt_at timestamptz, ADD COLUMN last_error text;
UPDATE outbox_events SET attempts=0, next_attempt_at=created_at;
ALTER TABLE outbox_events ALTER COLUMN attempts SET NOT NULL, ALTER COLUMN next_attempt_at SET NOT NULL;
CREATE INDEX outbox_dispatch ON outbox_events(event_type,next_attempt_at,id);
CREATE TABLE outbox_dead_letters (
 id bigint PRIMARY KEY, event_type text NOT NULL, aggregate_id bigint NOT NULL,
 schema_version integer NOT NULL, payload jsonb NOT NULL, created_at timestamptz NOT NULL,
 attempts integer NOT NULL, last_error text NOT NULL, failed_at timestamptz NOT NULL,
 status text NOT NULL, updated_at timestamptz NOT NULL, replay_count integer NOT NULL
);
CREATE INDEX outbox_dead_pending ON outbox_dead_letters(status,failed_at);
CREATE TABLE kafka_dead_letters (
 id uuid PRIMARY KEY, consumer_group text NOT NULL, topic text NOT NULL,
 partition_id integer NOT NULL, message_offset bigint NOT NULL,
 message_key bytea, payload bytea, headers jsonb NOT NULL,
 attempts integer NOT NULL, last_error text NOT NULL, failed_at timestamptz NOT NULL,
 status text NOT NULL, updated_at timestamptz NOT NULL, replay_count integer NOT NULL,
 UNIQUE(consumer_group,topic,partition_id,message_offset)
);
CREATE INDEX kafka_dead_pending ON kafka_dead_letters(status,failed_at);
COMMIT;
