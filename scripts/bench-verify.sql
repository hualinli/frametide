-- Read only. Run after the consumers have drained and the generator has stopped.
\set ON_ERROR_STOP on
WITH totals AS (
 SELECT (SELECT count(*) FROM watch_sessions WHERE qualified) AS qualified,
        (SELECT sum(views) FROM video_view_counts) AS video_views,
        (SELECT sum(views) FROM watch_minutes) AS minute_views
)
SELECT *,qualified=video_views AND qualified=minute_views AS matches FROM totals;
SELECT count(*) AS broken_history FROM watch_history h
 LEFT JOIN watch_sessions s USING(session_id)
 WHERE s.session_id IS NULL OR h.user_id IS DISTINCT FROM s.viewer_id OR h.video_id<>s.video_id OR h.seq>s.seq;
SELECT count(*) AS broken_bindings FROM videos v
 LEFT JOIN media_assets s ON s.id=v.source_media_id
 LEFT JOIN media_assets c ON c.id=COALESCE(v.cover_media_id,v.generated_cover_media_id)
 WHERE v.status='published' AND (s.id IS NULL OR c.id IS NULL OR s.owner_id<>v.author_id OR c.owner_id<>v.author_id
 OR s.target_video_id<>v.id OR c.target_video_id<>v.id OR s.state<>'ready' OR c.state<>'ready');
SELECT (SELECT count(*) FROM outbox_events) AS outbox,
 (SELECT count(*) FROM kafka_dead_letters) AS kafka_dead,
 (SELECT count(*) FROM outbox_dead_letters) AS outbox_dead;
SELECT followee_id-94000000000000000 AS author_rank,count(*) AS fans FROM follows
 WHERE followee_id IN (94000000000000000,94000000000000080) GROUP BY 1 ORDER BY 1;
