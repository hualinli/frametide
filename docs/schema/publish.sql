-- Two independent storage calls. Go owns the transaction and decides if there is an event.
-- Bind id, expected version, new version, new status, visibility, published_at, updated_at.
PREPARE store_publication(bigint, bigint, bigint, text, text, timestamptz, timestamptz) AS
UPDATE videos SET version=$3, status=$4, visibility=$5, published_at=$6, updated_at=$7
WHERE id=$1 AND version=$2;

-- Invoke only after checking RowsAffected == 1 and the Go decision to distribute.
PREPARE append_event(bigint, text, bigint, bigint, integer, jsonb, timestamptz) AS
INSERT INTO outbox_events(id,event_type,aggregate_id,aggregate_version,schema_version,payload,created_at)
VALUES ($1,$2,$3,$4,$5,$6,$7);
