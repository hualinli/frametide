-- Run on a disposable PostgreSQL database after migration 000005.
-- Like the production table, the temporary copy has both directional indexes.
-- Foreign key checks on setup are omitted. All queries below are read-only.
\set ON_ERROR_STOP on
CREATE TEMP TABLE follow_sample (LIKE public.follows INCLUDING INDEXES);
INSERT INTO follow_sample (follower_id,followee_id,created_at)
SELECT n, -size, timestamptz '2026-01-01' + n * interval '1 second'
FROM (VALUES (100),(10000),(100000),(1000000)) AS audience(size)
CROSS JOIN LATERAL generate_series(1,size) AS fan(n);
VACUUM ANALYZE follow_sample;
-- Warm once, then measure seven executions including executor overhead.
DO $$
DECLARE
  audience int;
  plan json;
  samples float8[];
  scan text;
  heaps bigint;
  median float8;
BEGIN
  FOREACH audience IN ARRAY ARRAY[100,10000,100000,1000000] LOOP
    samples := '{}';
    FOR i IN 0..7 LOOP
      EXECUTE format('EXPLAIN (ANALYZE,BUFFERS,TIMING OFF,FORMAT JSON)
        SELECT count(*) FROM pg_temp.follow_sample WHERE followee_id=%s',-audience)
        INTO plan;
      IF i > 0 THEN
        samples := array_append(samples,(plan->0->>'Execution Time')::float8);
      END IF;
    END LOOP;
    SELECT percentile_disc(0.5) WITHIN GROUP (ORDER BY x) INTO median FROM unnest(samples) x;
    scan := jsonb_path_query_first(plan::jsonb,'$.**."Node Type" ? (@ like_regex "Scan$")');
    heaps := jsonb_path_query_first(plan::jsonb,'$.**."Heap Fetches"');
    RAISE NOTICE 'followers=% median_ms=% last_scan=% heap_fetches=%',audience,median,scan,heaps;
  END LOOP;
END $$;
