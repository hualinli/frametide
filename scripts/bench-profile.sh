#!/bin/bash
set -eu
dir=.bench/$BENCH_SCALE
results=$dir/results
mkdir -p "$results"
sql(){ docker exec -i "frametide-bench-$BENCH_SCALE-postgres-1" psql -v ON_ERROR_STOP=1 -U frametide -d "bench_$BENCH_SCALE" -Atc "$1"; }
metrics(){ curl -fsS --max-time 4 http://127.0.0.1:29091/metrics; }
stage(){
 name="$1"; shift
 echo "$BENCH_SCALE $name"
 sql "select pg_stat_statements_reset()" >/dev/null
 metrics >"$results/$name.before"
 "$dir/bin/bench" run "$@" >"$results/$name.csv" &
 pid=$!
 : > "$results/$name.samples"
 while kill -0 "$pid" 2>/dev/null; do
   metrics | awk '/^(go_goroutines |go_memstats_heap_alloc_bytes |process_cpu_seconds_total |frametide_state_memory_ratio |frametide_(comment_)?like_oldest_seconds\{|frametide_http_requests_in_flight |go_sql_wait_count_total)/{split($1,k,"{");if(!seen[k[1]]++||$2>v[k[1]])v[k[1]]=$2} END{for (field in v)printf "%s=%s ",field,v[field];print ""}' >>"$results/$name.samples"
   sleep 2
 done
 wait "$pid"
 metrics >"$results/$name.after"
 sql "SELECT calls,round(total_exec_time::numeric,1),shared_blks_hit,shared_blks_read,wal_bytes,left(regexp_replace(query,'[[:space:]]+',' ','g'),110) FROM pg_stat_statements WHERE dbid=(select oid from pg_database where datname=current_database()) ORDER BY total_exec_time DESC LIMIT 12" >"$results/$name.sql"
 grep '^total,' "$results/$name.csv"
}
if [ "${MIDPOINT:-0}" = 1 ];then
 stage midpoint_warm --qps 500 --seconds 15
 stage mix750 --qps 750 --seconds 60
 sleep 8
 metrics > "$results/midpoint.metrics"
 exit
elif [ "$BENCH_SCALE" = small ];then
 stage warm --qps 250 --seconds 10
 stage mix250 --qps 250 --seconds 20
 stage mix500 --qps 500 --seconds 20
 stage behavior --mode behavior --qps 60 --seconds 12
else
 stage warm --qps 250 --seconds 30
 for m in me latest following like comments;do stage "$m" --mode "$m" --qps 240 --seconds 10;done
 stage mix250 --qps 250 --seconds 60
 stage mix500 --qps 500 --seconds 60
 (sleep 8;curl -fsS "http://127.0.0.1:6060/debug/pprof/profile?seconds=15" > "$results/api.pprof") &
 profiler=$!
 stage mix1000 --qps 1000 --seconds 60
 wait "$profiler"
 stage hotspot --qps 500 --seconds 20 --hot 90
 stage behavior --mode behavior --qps 100 --seconds 20
fi
sleep 8
metrics > "$results/final.metrics"
sql "SELECT (SELECT count(*) FROM outbox_events),(SELECT count(*) FROM kafka_dead_letters),(SELECT count(*) FROM outbox_dead_letters),(SELECT sum(views) FROM video_view_counts)-(SELECT sum(views) FROM watch_minutes)" > "$results/drain"
