SELECT status,version,source_media_id FROM videos WHERE id=11;
SELECT count(*) FROM outbox_events WHERE aggregate_id=11;
EXECUTE playback_snapshot(11) \g /dev/null
\echo snapshot :ROW_COUNT
BEGIN;
EXECUTE store_deletion(11,2,3,'deleted',NULL,NULL,'2026-01-01 00:07Z','2026-01-01 00:07Z');
\echo detached :ROW_COUNT
EXECUTE store_asset(101,4,5,'recycling',4,'2026-01-01 00:07Z','2026-01-01 00:30Z',
    '2026-01-01 00:31Z',NULL,NULL,0,'2026-01-01 00:31Z',NULL,NULL,1000,
    'video/mp4','tag',640,480,10000,'h264',NULL,'2026-01-01 00:02:30Z');
\echo marked :ROW_COUNT
COMMIT;
SELECT state,state_version,revision FROM media_assets WHERE id=101;
SELECT status,version,source_media_id FROM videos WHERE id=11;
