\set ON_ERROR_STOP on
BEGIN ISOLATION LEVEL REPEATABLE READ READ ONLY;
SET LOCAL statement_timeout='15s';
\set viewer 94000000000000010
-- Take the 40 most recent non-promoted candidates for the inbox branch.
SELECT string_agg(id::text,',') AS candidates FROM (
 SELECT v.id FROM follows f JOIN videos v ON v.author_id=f.followee_id
 WHERE f.follower_id=:viewer AND f.followee_id<>f.follower_id AND v.status='published'
 AND v.first_public_at IS NOT NULL
 AND NOT EXISTS (SELECT 1 FROM feed_pull_authors h WHERE h.author_id=v.author_id)
 ORDER BY v.first_public_at DESC,v.id DESC LIMIT 40
) candidates
\gset
EXPLAIN (ANALYZE, BUFFERS, TIMING OFF)
SELECT x.first_public_at AS at,x.id
FROM follows f JOIN feed_pull_authors h ON h.author_id=f.followee_id
CROSS JOIN LATERAL (
 SELECT first_public_at,id FROM videos
 WHERE author_id=f.followee_id AND status='published' AND first_public_at IS NOT NULL
 AND visibility='public' AND moderation='normal'
 ORDER BY first_public_at DESC,id DESC LIMIT 21
) x
WHERE f.follower_id=:viewer AND f.followee_id<>f.follower_id
UNION
SELECT v.first_public_at AS at,v.id FROM videos v
JOIN follows f ON f.followee_id=v.author_id
WHERE f.follower_id=:viewer AND f.followee_id<>f.follower_id AND v.id IN (:candidates)
AND v.status='published' AND v.visibility='public' AND v.moderation='normal'
AND v.first_public_at IS NOT NULL
ORDER BY at DESC,id DESC LIMIT 21;

SELECT string_agg(id::text,',') AS ids FROM (
 SELECT id FROM videos WHERE status='published' AND visibility='public'
 AND moderation='normal' AND first_public_at IS NOT NULL
 ORDER BY first_public_at DESC,id DESC LIMIT 20
) page
\gset
EXPLAIN (ANALYZE, BUFFERS, TIMING OFF)
SELECT v.id AS video_id,f.user_id IS NOT NULL AS saved,i.folder_id,c.total AS count
FROM videos v
LEFT JOIN (SELECT target,sum(n) AS total FROM favorite_counts WHERE target IN (:ids) GROUP BY target)c ON c.target=v.id
LEFT JOIN video_favorites f ON f.video_id=v.id AND f.user_id=:viewer
LEFT JOIN favorite_items i ON i.user_id=f.user_id AND i.video_id=f.video_id
WHERE v.id IN (:ids);
SELECT count(*) AS favorites_with_folder FROM favorite_items;
SELECT count(*) AS pull_authors FROM feed_pull_authors;
SELECT count(*) AS followed FROM follows WHERE follower_id=:viewer;
ROLLBACK;
