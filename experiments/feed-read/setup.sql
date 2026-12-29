CREATE SCHEMA proto;
SET search_path=proto,public;
DO $$
DECLARE k int; t text; r text;
BEGIN
FOREACH k IN ARRAY ARRAY[1,4,8,16,64] LOOP
 FOREACH t IN ARRAY ARRAY['comment','favorite'] LOOP
 r:=t||k;
 EXECUTE format('CREATE TABLE %I(target bigint NOT NULL REFERENCES videos(id),%s n bigint NOT NULL CHECK(n>=0),PRIMARY KEY(target%s)) WITH(fillfactor=80,autovacuum_enabled=false)',r,case when k>1 then 'shard smallint NOT NULL,' else '' end,case when k>1 then ',shard' else '' end);
 EXECUTE format('INSERT INTO %I SELECT target,%s sum(n)::bigint FROM public.%I GROUP BY target%s ORDER BY 1,2',r,case when k>1 then 'shard%'||k||',' else '' end,t||'_counts',case when k>1 then ',2' else '' end);
 END LOOP;
END LOOP;
END$$;
SELECT format('VACUUM ANALYZE proto.%I',tablename) FROM pg_tables WHERE schemaname='proto' \gexec
select relname,n_live_tup,pg_total_relation_size(relid) from pg_stat_user_tables where schemaname='proto' order by relname;
