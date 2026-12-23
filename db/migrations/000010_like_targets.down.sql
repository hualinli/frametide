BEGIN;
DELETE FROM like_progress WHERE target_type='comment';
ALTER TABLE like_progress DROP CONSTRAINT like_progress_pkey,
 DROP COLUMN target_type, ADD PRIMARY KEY(partition_id);
COMMIT;
