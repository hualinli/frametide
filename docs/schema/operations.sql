-- Storage primitives. The caller checks each write count and owns commit / rollback.
-- Lock existing video first, then affected assets in ascending ID order.
PREPARE lock_video(bigint) AS SELECT * FROM videos WHERE id=$1 FOR UPDATE;
PREPARE lock_assets(bigint[]) AS
SELECT * FROM media_assets WHERE id=ANY($1) ORDER BY id FOR UPDATE;

-- Data for the Go access decision. Never directly expose the returned key.
PREPARE playback_snapshot(bigint) AS
SELECT v.id,v.author_id,v.status,v.visibility,v.moderation,v.source_media_id,
       a.id AS asset_id,a.owner_id,a.target_video_id,a.kind,a.state,a.bucket,a.object_key
FROM videos v LEFT JOIN media_assets a ON a.id=v.source_media_id WHERE v.id=$1;

-- Select candidates only. Evaluate state, lease, deadline and backoff in Go after locking.
PREPARE due_assets(timestamptz,integer) AS
SELECT * FROM media_assets WHERE next_check_at <= $1
ORDER BY next_check_at,id LIMIT $2 FOR UPDATE SKIP LOCKED;
PREPARE confirmation_deadlines(text,timestamptz,integer) AS
SELECT * FROM media_assets WHERE state=$1 AND confirm_deadline <= $2
ORDER BY confirm_deadline,id LIMIT $3 FOR UPDATE SKIP LOCKED;

-- The Go model supplies a new snapshot, including explicit NULLs when clearing a lease.
-- Immutable identity, owner, target, kind and storage location are never updated.
PREPARE store_asset(bigint,bigint,bigint,text,bigint,timestamptz,timestamptz,
    timestamptz,uuid,timestamptz,integer,timestamptz,timestamptz,text,
    bigint,text,text,integer,integer,integer,text,text,timestamptz) AS
UPDATE media_assets SET revision=$3,state=$4,state_version=$5,updated_at=$6,
       put_expires_at=$7,next_check_at=$8,lease_token=$9,lease_until=$10,attempts=$11,
       delete_not_before=$12,deleted_at=$13,failure_code=$14,actual_bytes=$15,
       content_type=$16,etag=$17,width=$18,height=$19,duration_ms=$20,
       video_codec=$21,audio_codec=$22,verified_at=$23
WHERE id=$1 AND revision=$2;

-- Use the old revision even for a lease renewal. Do not change the task generation.
PREPARE store_lease(bigint,bigint,bigint,uuid,timestamptz,integer,timestamptz) AS
UPDATE media_assets SET revision=$3,lease_token=$4,lease_until=$5,attempts=$6,updated_at=$7
WHERE id=$1 AND revision=$2;

PREPARE store_binding(bigint,bigint,bigint,bigint,bigint,timestamptz) AS
UPDATE videos SET version=$3,source_media_id=$4,cover_media_id=$5,updated_at=$6
WHERE id=$1 AND version=$2;

-- Go retains the previous IDs from the locked snapshot and saves each asset separately.
PREPARE store_deletion(bigint,bigint,bigint,text,bigint,bigint,timestamptz,timestamptz) AS
UPDATE videos SET version=$3,status=$4,source_media_id=$5,cover_media_id=$6,
       deleted_at=$7,updated_at=$8
WHERE id=$1 AND version=$2;
