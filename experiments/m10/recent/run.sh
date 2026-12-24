#!/bin/bash
set -eu
cd "$(dirname "$0")"
tmp=$(mktemp -d)
password=$(openssl rand -hex 20)
pg=''
rd=''
cleanup(){
 if [ -n "$pg" ]; then docker rm -fv "$pg" >/dev/null; fi
 if [ -n "$rd" ]; then docker rm -fv "$rd" >/dev/null; fi
 rm -f "$tmp/bench"
 rmdir "$tmp"
}
trap cleanup EXIT
go build -mod=readonly -o "$tmp/bench" .
pg=$(docker run -d -p 127.0.0.1::5432 -e POSTGRES_PASSWORD="$password" postgres:18.6 -c shared_preload_libraries=pg_stat_statements -c shared_buffers=256MB)
rd=$(docker run -d -p 127.0.0.1::6379 --memory=3g redis:8.10.2-alpine redis-server --requirepass "$password" --appendonly yes --maxmemory 1gb --maxmemory-policy noeviction --save '')
for i in {1..60}; do
 if docker exec "$pg" pg_isready -h 127.0.0.1 -U postgres >/dev/null; then break; fi
 sleep .5
done
SECRET="$password" "$tmp/bench" "$(docker port "$rd" 6379/tcp)" "$(docker port "$pg" 5432/tcp)" "$pg" "$@"
