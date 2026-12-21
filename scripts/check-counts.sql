-- Default: report persisted discrepancies only. Pass -v repair=1 in a maintenance window.
\set ON_ERROR_STOP on
\if :{?repair}
\else
\set repair 0
\endif
BEGIN ISOLATION LEVEL REPEATABLE READ;
\if :repair
LOCK TABLE follows, videos, video_favorites, video_likes, follower_counts,
 favorite_counts, user_counts, video_like_counts, comments, comment_likes, comment_counts, reply_counts IN SHARE ROW EXCLUSIVE MODE;
\endif

-- Mirrors counter.Shard and migration 000006.
CREATE TEMP TABLE expected_parts ON COMMIT DROP AS
WITH edges AS (
 SELECT 'followers' AS metric, followee_id AS target, follower_id AS actor FROM follows
 UNION ALL
 SELECT 'favorites', video_id, user_id FROM video_favorites
 UNION ALL
 SELECT 'comments',video_id,author_id FROM comments WHERE deleted_at IS NULL
 UNION ALL
 SELECT 'replies',root_id,author_id FROM comments WHERE root_id IS NOT NULL AND deleted_at IS NULL
)
SELECT metric,target, ((actor # (actor >> 12) # (actor >> 22) # (actor >> 34)
 # (actor >> 46) # (actor >> 56)) & 63)::smallint AS shard, count(*) AS n
FROM edges GROUP BY 1,2,3;

CREATE TEMP TABLE expected_users ON COMMIT DROP AS
SELECT u.id AS user_id,coalesce(f.n,0) AS following,coalesce(v.n,0) AS public_videos,
 coalesce(l.n,0) AS received_likes
FROM users u
LEFT JOIN (SELECT follower_id,count(*) n FROM follows GROUP BY follower_id) f ON f.follower_id=u.id
LEFT JOIN (SELECT author_id,count(*) n FROM videos WHERE status='published'
 AND visibility='public' AND moderation='normal' GROUP BY author_id) v ON v.author_id=u.id
LEFT JOIN (SELECT v.author_id,count(*) n FROM videos v JOIN video_likes l ON v.id=l.video_id
 WHERE v.status<>'deleted' GROUP BY v.author_id) l ON l.author_id=u.id;

CREATE TEMP TABLE expected_likes ON COMMIT DROP AS
SELECT v.id AS video_id,count(l.user_id) AS n
 FROM videos v LEFT JOIN video_likes l ON l.video_id=v.id GROUP BY v.id;

CREATE TEMP TABLE expected_comment_likes ON COMMIT DROP AS
SELECT c.id,count(l.user_id) AS n FROM comments c
 LEFT JOIN comment_likes l ON l.comment_id=c.id AND c.deleted_at IS NULL GROUP BY c.id;

WITH actual AS (
 SELECT 'followers' AS metric,target,shard,n FROM follower_counts
 UNION ALL SELECT 'favorites',target,shard,n FROM favorite_counts
 UNION ALL SELECT 'comments',target,shard,n FROM comment_counts
 UNION ALL SELECT 'replies',target,shard,n FROM reply_counts
), mismatches AS (
 SELECT metric FROM actual FULL JOIN expected_parts USING(metric,target,shard)
 WHERE coalesce(actual.n,0)<>coalesce(expected_parts.n,0)
 UNION ALL SELECT 'comment_likes' FROM expected_comment_likes e JOIN comments c ON e.id=c.id WHERE e.n<>c.likes
 UNION ALL SELECT 'users' FROM expected_users e LEFT JOIN user_counts u USING(user_id)
 WHERE (e.following,e.public_videos,e.received_likes) <>
       (coalesce(u.following,0),coalesce(u.public_videos,0),coalesce(u.received_likes,0))
 UNION ALL SELECT 'likes' FROM expected_likes e LEFT JOIN video_like_counts l USING(video_id)
 WHERE e.n<>coalesce(l.n,0)
)
SELECT metric,count(*) AS mismatched_rows FROM mismatches GROUP BY metric ORDER BY metric;

\if :repair
-- Rebuild only derived counters. Never modify source relationships or stream cursors.
DELETE FROM follower_counts;
DELETE FROM favorite_counts;
DELETE FROM comment_counts;
DELETE FROM reply_counts;
INSERT INTO comment_counts SELECT target,shard,n FROM expected_parts WHERE metric='comments';
INSERT INTO reply_counts SELECT target,shard,n FROM expected_parts WHERE metric='replies';
UPDATE comments c SET likes=e.n FROM expected_comment_likes e WHERE c.id=e.id AND c.likes<>e.n;
INSERT INTO follower_counts SELECT target,shard,n FROM expected_parts WHERE metric='followers';
INSERT INTO favorite_counts SELECT target,shard,n FROM expected_parts WHERE metric='favorites';
INSERT INTO user_counts(user_id,following,public_videos,received_likes)
 SELECT user_id,following,public_videos,received_likes FROM expected_users
 ON CONFLICT(user_id) DO UPDATE SET following=excluded.following,
 public_videos=excluded.public_videos,received_likes=excluded.received_likes;
INSERT INTO video_like_counts(video_id,n,version)
 SELECT video_id,n,1 FROM expected_likes
 ON CONFLICT(video_id) DO UPDATE SET n=excluded.n,version=video_like_counts.version+1
 WHERE video_like_counts.n<>excluded.n;
COMMIT;
\else
ROLLBACK;
\endif
