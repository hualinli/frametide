#!/bin/bash
set -euo pipefail
cd "$(dirname "$0")/.."
export BENCH_SCALE=${SCALE:-small}
case "$BENCH_SCALE" in small|medium) ;; *) exit 2;; esac
export BENCH_PORT=25432
if [ "$BENCH_SCALE" = medium ]; then export BENCH_PORT=25433; fi
dir=".bench/$BENCH_SCALE"
umask 077
mkdir -p "$dir"
if [ ! -f "$dir/password" ]; then openssl rand -hex 24 > "$dir/password"; fi
export FT_DEV_PASSWORD="$(cat "$dir/password")"
export FT_POSTGRES_DSN="postgres://frametide:$FT_DEV_PASSWORD@127.0.0.1:$BENCH_PORT/bench_$BENCH_SCALE?sslmode=disable"
export FT_REDIS_URL="redis://default:$FT_DEV_PASSWORD@127.0.0.1:26379/0"
export FT_REDIS_CACHE_URL="redis://default:$FT_DEV_PASSWORD@127.0.0.1:26380/0"
export FT_KAFKA_BROKERS=127.0.0.1:29093 FT_S3_ENDPOINT=http://127.0.0.1:29000
export FT_ADDR=127.0.0.1:28080 FT_METRICS_ADDR=127.0.0.1:29091 BASE_URL=http://127.0.0.1:28080
compose(){ docker compose -p "frametide-bench-$BENCH_SCALE" -f deploy/bench/compose.yaml "$@"; }
psql_bench(){ compose exec -T postgres psql -U frametide -d "bench_$BENCH_SCALE" -v ON_ERROR_STOP=1 "$@"; }
action=$1; shift
case "$action" in
up)
 compose up -d --wait --wait-timeout 120
 psql_bench -c "CREATE EXTENSION IF NOT EXISTS pg_stat_statements"
 if [ "$(psql_bench -Atc "SELECT to_regclass('users') IS NULL")" = t ]; then
   for file in db/migrations/*.up.sql; do psql_bench < "$file"; done
 fi
 if [ "$(psql_bench -Atc "SELECT count(*) FROM information_schema.columns WHERE table_name='outbox_events' AND column_name='trace_parent'")" = 0 ]; then psql_bench < db/migrations/000012_trace.up.sql; fi
 if [ "$(psql_bench -Atc "SELECT to_regclass('comments_live_replies') IS NULL")" = t ]; then psql_bench < db/migrations/000013_reply_index.up.sql; fi
 for topic in frametide.media.jobs frametide.video.public frametide.comment.deleted frametide.watch.v1; do
 compose exec -T kafka /opt/kafka/bin/kafka-topics.sh --bootstrap-server kafka:29092 --topic "$topic" --create --if-not-exists --partitions 3 --replication-factor 1
 done;;
media) source scripts/bench-media.sh;;
stack|run|suite) source scripts/bench-stack.sh;;
down) compose down;;
seed) go run ./cmd/bench seed "$@"
 psql_bench -v repair=1 < scripts/check-counts.sql
 psql_bench -c 'ANALYZE';;
verify) psql_bench < scripts/check-counts.sql; psql_bench < scripts/bench-verify.sql;;
inspect) psql_bench -c 'SELECT relname,n_live_tup,pg_total_relation_size(relid) bytes,pg_indexes_size(relid) indexes FROM pg_stat_user_tables ORDER BY bytes DESC';;
*) echo "unknown action"; exit 2;;
esac
