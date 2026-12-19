INSERT INTO users(id,username,password_hash,created_at)
SELECT i,'user_'||i,'-',now() FROM generate_series(1,1024)i;
INSERT INTO profiles(user_id,nickname,bio,updated_at)
SELECT i,'Author '||i,repeat('bio',20),now() FROM generate_series(1,1000)i;
INSERT INTO follows SELECT 1024,i,now() FROM generate_series(1,500)i;
INSERT INTO media_assets(id,owner_id,upload_request_id,kind,target_video_id,bucket,object_key,state,state_version,revision,declared_bytes,actual_bytes,width,height,duration_ms,created_at,updated_at,put_expires_at,confirm_deadline,attempts)
SELECT i,1+((i-1)%1000),gen_random_uuid(),CASE WHEN i<=20000 THEN 'source' ELSE 'generated_cover' END,1+(i-1)%20000,'frametide','lab/'||i,'ready',1,1,1000000,1000000,1280,720,16000,now(),now(),now(),now(),0 FROM generate_series(1,40000)i;
INSERT INTO videos(id,author_id,source_media_id,generated_cover_media_id,title,description,status,visibility,moderation,version,created_at,updated_at,published_at,first_public_at)
SELECT i,1+(i-1)%1000,i,i+20000,'video '||i,repeat('description ',40),'published','public','normal',1,now(),now(),now(),now()-i*interval '1 second' FROM generate_series(1,20000)i;
UPDATE videos SET visibility='private' WHERE id=19999;
UPDATE videos SET moderation='removed' WHERE id=19998;
INSERT INTO video_likes SELECT 1024,i,now() FROM generate_series(1,20000,4)i;
INSERT INTO video_like_counts SELECT i,i%500,1 FROM generate_series(1,20000)i;
INSERT INTO video_favorites SELECT 1024,i,now() FROM generate_series(1,20000,5)i;
INSERT INTO favorite_counts SELECT i,0,1 FROM generate_series(1,20000,5)i;
ANALYZE;
