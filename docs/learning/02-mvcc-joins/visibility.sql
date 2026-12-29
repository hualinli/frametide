-- In a new throwaway PostgreSQL 18 database only. Temporary tables hide any permanent names.
\set ON_ERROR_STOP on
CREATE TEMP TABLE follows(
 follower_id bigint NOT NULL, followee_id bigint NOT NULL, created_at timestamptz NOT NULL,
 PRIMARY KEY(follower_id,followee_id),CHECK(follower_id<>followee_id));
CREATE INDEX follows_outgoing ON follows(follower_id,created_at DESC,followee_id DESC);
CREATE INDEX follows_incoming ON follows(followee_id,created_at DESC,follower_id DESC);
INSERT INTO follows SELECT u,100000+k,timestamptz '2026-12-01 00:00 UTC'
FROM generate_series(1,1000) u CROSS JOIN generate_series(1,150) k ORDER BY u,k;
VACUUM (ANALYZE) follows;
-- Measure the same 150 keys at each step. Do not force an index.
PREPARE followed AS SELECT followee_id FROM follows WHERE follower_id=501 ORDER BY followee_id;
\echo clean
EXPLAIN (ANALYZE,BUFFERS,TIMING OFF) EXECUTE followed;
BEGIN;
DELETE FROM follows WHERE follower_id=501 AND followee_id=100075;
\echo deleting_transaction
EXPLAIN (ANALYZE,BUFFERS,TIMING OFF) EXECUTE followed;
ROLLBACK;
\echo rolled_back
EXPLAIN (ANALYZE,BUFFERS,TIMING OFF) EXECUTE followed;
VACUUM (ANALYZE) follows;
\echo vacuumed
EXPLAIN (ANALYZE,BUFFERS,TIMING OFF) EXECUTE followed;
