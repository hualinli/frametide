SET application_name='late_source';
BEGIN;
EXECUTE store_binding(11,1,2,102,NULL,'2026-01-01 00:06Z');
\echo replacement :ROW_COUNT
ROLLBACK;
