-- Read-only audit of persisted data. Excludes Kafka records still in flight.
\set ON_ERROR_STOP on
BEGIN ISOLATION LEVEL REPEATABLE READ READ ONLY;
WITH expected AS (
 SELECT video_id,date_trunc('minute',started_at,'UTC') AS minute,source,
        count(*) AS impressions,
        count(first_frame_ms) AS starts,
        count(*) FILTER (WHERE qualified) AS views,
        count(*) FILTER (WHERE completions>0) AS completed,
        count(*) FILTER (WHERE finished AND NOT qualified) AS skips,
        sum(replays) AS replays,sum(watched_ms) AS watched_ms
 FROM watch_sessions GROUP BY 1,2,3
)
SELECT count(*) AS mismatched_minutes
FROM expected e FULL JOIN watch_minutes m USING(video_id,minute,source)
WHERE (e.impressions,e.starts,e.views,e.completed,e.skips,e.replays,e.watched_ms)
 IS DISTINCT FROM (m.impressions,m.starts,m.views,m.completed,m.skips,m.replays,m.watched_ms);

WITH expected AS (
 SELECT video_id,count(*) AS views FROM watch_sessions WHERE qualified GROUP BY video_id
)
SELECT count(*) AS mismatched_videos FROM expected e FULL JOIN video_view_counts c USING(video_id)
WHERE coalesce(e.views,0)<>coalesce(c.views,0);

WITH expected AS (
 SELECT DISTINCT ON (viewer_id,video_id) viewer_id AS user_id,video_id,observed_at,session_id,seq,position_ms
 FROM watch_sessions WHERE first_frame_ms IS NOT NULL AND viewer_id IS NOT NULL
 ORDER BY viewer_id,video_id,observed_at DESC,session_id DESC,seq DESC
)
SELECT count(*) AS mismatched_history FROM expected e FULL JOIN watch_history h USING(user_id,video_id)
WHERE (e.observed_at,e.session_id,e.seq,e.position_ms) IS DISTINCT FROM (h.observed_at,h.session_id,h.seq,h.position_ms);
COMMIT;
