-- Test inputs only. All field values are materialized here, as supplied by Go.
INSERT INTO users(id,username,password_hash,created_at)
VALUES (1,'alice','fixture','2026-01-01Z'),(2,'bob','fixture','2026-01-01Z');

INSERT INTO media_assets(id,owner_id,upload_request_id,kind,target_video_id,expected_video_version,
    bucket,object_key,state,state_version,revision,declared_bytes,created_at,updated_at,
    put_expires_at,confirm_deadline,attempts)
VALUES
(101,1,'00000000-0000-4000-8000-000000000101','source',11,NULL,'test','object-a','pending',1,1,1000,
 '2026-01-01 00:00Z','2026-01-01 00:00Z','2026-01-01 00:30Z','2026-01-02 00:00Z',0),
(102,1,'00000000-0000-4000-8000-000000000102','source',11,1,'test','object-b','pending',1,1,1000,
 '2026-01-01 00:00Z','2026-01-01 00:00Z','2026-01-01 00:30Z','2026-01-02 00:00Z',0);

EXECUTE store_asset(101,1,2,'verifying',2,'2026-01-01 00:01Z','2026-01-01 00:30Z',
    '2026-01-01 00:06Z',NULL,NULL,0,NULL,NULL,NULL,1000,NULL,'tag',NULL,NULL,NULL,NULL,NULL,NULL);
EXECUTE store_lease(101,2,3,'00000000-0000-4000-8000-000000000001','2026-01-01 00:03Z',1,'2026-01-01 00:02Z');
-- A stale revision cannot replace a newer lease.
EXECUTE store_lease(101,2,3,'00000000-0000-4000-8000-000000000002','2026-01-01 00:04Z',1,'2026-01-01 00:02Z');
\echo stale-lease :ROW_COUNT
BEGIN;
EXECUTE store_asset(101,3,4,'ready',3,'2026-01-01 00:02:30Z','2026-01-01 00:30Z',
    NULL,NULL,NULL,0,NULL,NULL,NULL,1000,'video/mp4','tag',640,480,10000,'h264',NULL,'2026-01-01 00:02:30Z');
INSERT INTO videos(id,author_id,source_media_id,title,description,status,visibility,moderation,version,created_at,updated_at)
VALUES (11,1,101,'','','draft','private','normal',1,'2026-01-01 00:02:30Z','2026-01-01 00:02:30Z');
COMMIT;

-- Explicit abort models a Go service returning an error before appending the event.
BEGIN;
EXECUTE store_publication(11,1,2,'published','public','2026-01-01 00:04Z','2026-01-01 00:04Z');
ROLLBACK;
SELECT status,version FROM videos WHERE id=11;
