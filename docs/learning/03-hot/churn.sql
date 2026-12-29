-- Only run via lab.sh, after versions.sql in the disposable cluster.
ALTER TABLE comments SET (autovacuum_enabled=false);
CREATE INDEX comments_hot ON comments(video_id,likes DESC,created_at DESC,id DESC) WHERE root_id IS NULL;
CREATE TEMP TABLE counts(label text,ff int,round int,updates bigint,hot bigint,cross_page bigint,wal_bytes bigint);
CREATE TEMP TABLE sizes(phase text,heap_bytes bigint,index_bytes bigint,dead bigint,heap_free real,hot_bytes bigint,leaf_density real,unused_pages bigint);
CREATE FUNCTION pg_temp.snapshot(label text) RETURNS void LANGUAGE SQL AS $$
 INSERT INTO sizes SELECT label,pg_relation_size('comments'),pg_indexes_size('comments'),t.dead_tuple_count,t.free_percent,
 pg_relation_size('comments_hot'),s.avg_leaf_density,s.deleted_pages
 FROM pgstattuple('comments') t,pgstatindex('comments_hot') s;
$$;
-- Each UPDATE runs in a separate transaction.
SELECT stmt FROM generate_series(1,3) r CROSS JOIN (VALUES(true,100),(true,80),(false,100),(false,80)) v(idx,ff)
CROSS JOIN LATERAL unnest(ARRAY[format('TRUNCATE comments,comment_likes,reply_counts;
 ALTER TABLE comments SET (fillfactor=%s);
 %s
 INSERT INTO comments(id,video_id,author_id,request_id,body,likes,created_at)
 SELECT i,1,1,md5(i::text)::uuid,repeat(''x'',80),0,timestamptz ''2026-12-01 00:00 UTC'' FROM generate_series(1,10000)i;',ff,
 CASE WHEN idx AND r=1 AND ff=100 THEN '' WHEN idx THEN 'CREATE INDEX IF NOT EXISTS comments_hot ON comments(video_id,likes DESC,created_at DESC,id DESC) WHERE root_id IS NULL;' ELSE 'DROP INDEX IF EXISTS comments_hot;' END),
 'VACUUM (ANALYZE) comments',
 'SELECT pg_stat_force_next_flush()',
 'SELECT pg_stat_reset_single_table_counters(''comments''::regclass)',
 'CREATE TEMP TABLE start_wal AS SELECT pg_current_wal_insert_lsn() AS lsn'
] || array_fill('UPDATE comments SET likes=likes+1 WHERE id%10=0'::text,ARRAY[20]) || ARRAY[
 'SELECT pg_stat_force_next_flush()',
 format('INSERT INTO counts SELECT %L,%s,%s,n_tup_upd,n_tup_hot_upd,n_tup_newpage_upd,pg_wal_lsn_diff(pg_current_wal_insert_lsn(),lsn)::bigint FROM pg_stat_user_tables,start_wal WHERE relname=''comments''',CASE WHEN idx THEN 'indexed' ELSE 'without' END,ff,r),
 'DROP TABLE start_wal'
]) WITH ORDINALITY AS commands(stmt,k)
ORDER BY r,idx DESC,ff DESC,k
\gexec
SELECT 'counts';TABLE counts;
TRUNCATE comments,comment_likes,reply_counts;
ALTER TABLE comments SET (fillfactor=100);
CREATE INDEX comments_hot ON comments(video_id,likes DESC,created_at DESC,id DESC) WHERE root_id IS NULL;
INSERT INTO comments(id,video_id,author_id,request_id,body,likes,created_at)
 SELECT i,1,1,md5(i::text)::uuid,repeat('x',80),0,timestamptz '2026-12-01 00:00 UTC' FROM generate_series(1,10000)i;
VACUUM (ANALYZE) comments;
SELECT pg_temp.snapshot('base');
SELECT dblink_connect('reader','dbname=postgres user=postgres');
SELECT dblink_exec('reader','BEGIN ISOLATION LEVEL REPEATABLE READ');
SELECT * FROM dblink('reader','SELECT sum(likes) FROM comments') t(n numeric);
SELECT 'UPDATE comments SET likes=likes+1 WHERE id%10=0' FROM generate_series(1,30)
\gexec
VACUUM (INDEX_CLEANUP ON) comments;
SELECT pg_temp.snapshot('pinned_vacuum');
SELECT * FROM dblink('reader','SELECT sum(likes) FROM comments') t(n numeric);
SELECT 'current',sum(likes) FROM comments;
SELECT dblink_exec('reader','COMMIT');
SELECT dblink_disconnect('reader');
SELECT pg_temp.snapshot('released');
VACUUM (INDEX_CLEANUP ON,TRUNCATE OFF) comments;
SELECT pg_temp.snapshot('vacuum');
REINDEX TABLE comments;
SELECT pg_temp.snapshot('reindex');
SELECT 'sizes';TABLE sizes;
