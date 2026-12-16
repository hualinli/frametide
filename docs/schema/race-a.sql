BEGIN;
EXECUTE store_publication(11,1,2,'published','public','2026-01-01 00:05Z','2026-01-01 00:05Z');
\echo published :ROW_COUNT
EXECUTE append_event(901,'video.published',11,2,1,'{"video_id":"11"}','2026-01-01 00:05Z');
\! touch locked; for i in $(seq 1 200); do test -e release && break; sleep .05; done
COMMIT;
