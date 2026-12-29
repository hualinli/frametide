SELECT version();
INSERT INTO comments(id,video_id,author_id,request_id,root_id,parent_id,body,likes,created_at)
VALUES(1,1,1,gen_random_uuid(),NULL,NULL,'root',10,now()),(2,1,2,gen_random_uuid(),1,1,'reply',10,now());
VACUUM (ANALYZE) comments;
CREATE VIEW tuple_view AS
SELECT lp,lp_flags,lp_off,t_xmin,t_xmax,t_ctid,
  (heap_tuple_infomask_flags(t_infomask,t_infomask2)).raw_flags
FROM heap_page_items(get_raw_page('comments',0)) ORDER BY lp;
CREATE VIEW index_view AS
SELECT c.relname, string_agg(coalesce(i.tids::text,i.ctid::text), ' ' ORDER BY i.itemoffset)
FROM pg_index x JOIN pg_class c ON c.oid=x.indexrelid
CROSS JOIN LATERAL bt_page_items(c.relname::text,1) i
WHERE x.indrelid='comments'::regclass GROUP BY c.relname ORDER BY 1;
CREATE VIEW metrics AS SELECT n_tup_upd,n_tup_hot_upd,n_tup_newpage_upd
FROM pg_stat_user_tables WHERE relname='comments';
SELECT 'before'; TABLE index_view;
SELECT dblink_connect('reader','dbname=postgres user=postgres');
SELECT dblink_exec('reader','BEGIN ISOLATION LEVEL REPEATABLE READ');
SELECT * FROM dblink('reader','select id,likes,ctid::text from comments order by id') t(id bigint,likes bigint,tid text);
SELECT 'root increment';
BEGIN;
SELECT id FROM comments WHERE id IN (1) AND deleted_at IS NULL ORDER BY id FOR UPDATE;
EXPLAIN (ANALYZE,BUFFERS,WAL,TIMING OFF)
UPDATE comments c SET likes=c.likes+x.d FROM (VALUES (1::bigint,1::bigint)) x(id,d) WHERE c.id=x.id;
COMMIT;
SELECT pg_stat_force_next_flush();
TABLE metrics; TABLE tuple_view; TABLE index_view;
SELECT 'old snapshot';
SELECT * FROM dblink('reader','select id,likes,ctid::text from comments order by id') t(id bigint,likes bigint,tid text);
SELECT 'new snapshot',id,likes,ctid FROM comments ORDER BY id;
SELECT 'reply increment';
UPDATE comments SET likes=likes+1 WHERE id=2;
SELECT pg_stat_force_next_flush();
TABLE metrics; TABLE tuple_view; TABLE index_view;
VACUUM (INDEX_CLEANUP ON) comments;
SELECT 'vacuum with snapshot';TABLE tuple_view; TABLE index_view;
SELECT dblink_exec('reader','COMMIT');
SELECT dblink_disconnect('reader');
VACUUM (INDEX_CLEANUP ON) comments;
SELECT 'vacuum after release';TABLE tuple_view; TABLE index_view;
SELECT 'non-indexed body update';
UPDATE comments SET body='edited' WHERE id=1;
SELECT pg_stat_force_next_flush();
TABLE metrics; TABLE tuple_view; TABLE index_view;
SELECT 'drop hot index in lab, likes increment';
DROP INDEX comments_hot;
UPDATE comments SET likes=likes+1 WHERE id=1;
SELECT pg_stat_force_next_flush();
TABLE metrics; TABLE tuple_view; TABLE index_view;
VACUUM (INDEX_CLEANUP ON) comments;
SELECT 'after pruning HOT chain';TABLE tuple_view; TABLE index_view;
SELECT id,likes,ctid FROM comments ORDER BY id;
