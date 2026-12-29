#!/bin/bash
# Only run against an offline, disposable copy. Never connect directly to the benchmark service.
set -euo pipefail
cd "$(dirname "$0")"
src=frametide-bench-medium_postgres-data
docker volume inspect "$src" >/dev/null
active=$(docker ps -q --filter volume="$src")
if [[ -n "$active" ]]; then echo "Stop Medium first" >&2; exit 1; fi
out=$(mktemp -d "${TMPDIR:-/tmp}/ft-proto.XXXXXXXX")
echo "Results: $out"
go build -o "$out/prototype" .
box=$(docker run --rm -d --cpus=2 --memory=3072m --shm-size=512m -p 127.0.0.1::5432 \
  --mount "type=volume,src=$src,dst=/source,readonly" postgres:18.6 bash -ec '
  test -d /source/18/docker; test ! -e /source/18/docker/postmaster.pid
  cp -a /source/18 /var/lib/postgresql/
  exec docker-entrypoint.sh postgres -c shared_preload_libraries=pg_stat_statements -c shared_buffers=768MB -c max_wal_size=4GB')
trap 'docker stop -t 10 "$box" >/dev/null' EXIT
for i in {1..180}; do
 if docker exec "$box" pg_isready -h 127.0.0.1 -U frametide -d bench_medium >/dev/null; then break; fi
 sleep 1
done
docker exec -i "$box" psql -XqAt -v ON_ERROR_STOP=1 -U frametide -d bench_medium < setup.sql > "$out/size.txt"
export TESTPORT=$(docker port "$box" 5432 | cut -d: -f2)
export PGPASSWORD=$(cat ../../.bench/medium/password)
for phase in a b cd ab plans sat late; do
 "$out/prototype" "$phase" > "$out/$phase.csv" 2>"$out/$phase.log"
done
cp summary.py "$out/"
(cd "$out"; python3 summary.py > summary.csv)
