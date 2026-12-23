BEGIN;
ALTER TABLE like_progress ADD COLUMN target_type text;
UPDATE like_progress SET target_type='video';
ALTER TABLE like_progress ALTER COLUMN target_type SET NOT NULL,
 DROP CONSTRAINT like_progress_pkey, ADD PRIMARY KEY(target_type,partition_id);
INSERT INTO like_progress(target_type,partition_id,epoch,fence,committed)
 SELECT 'comment',i,1,0,'0-0' FROM generate_series(0,15) i;
COMMIT;
