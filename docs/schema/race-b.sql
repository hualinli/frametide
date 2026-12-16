SET application_name='duplicate_publish';
BEGIN;
EXECUTE store_publication(11,1,2,'published','public','2026-01-01 00:06Z','2026-01-01 00:06Z');
\echo duplicate :ROW_COUNT
ROLLBACK;
