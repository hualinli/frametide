#!/bin/bash
set -eu
cd "$(dirname "$0")"
if [ "$#" -ne 3 ]; then
  echo 'usage: bash run.sh 16000 3 2048' >&2
  exit 2
fi
build=$(mktemp -d)
pass=$(openssl rand -hex 16)
pg=''
rd=''
cleanup(){
  rm -f "$build/bench"
  rmdir "$build"
  if [ -n "$pg" ]; then docker rm -fv "$pg" >/dev/null; fi
  if [ -n "$rd" ]; then docker rm -fv "$rd" >/dev/null; fi
}
trap cleanup EXIT
go build -mod=readonly -o "$build/bench" main.go
pg=$(docker run -d -p 127.0.0.1::5432 -e POSTGRES_PASSWORD="$pass" postgres:18.6)
rd=$(docker run -d -p 127.0.0.1::6379 redis:8.10.2-alpine redis-server --requirepass "$pass" --appendonly yes --save '')
for i in {1..40}; do
 if docker exec "$pg" pg_isready -h 127.0.0.1 -U postgres >/dev/null; then break; fi
 sleep .5
done
schema=../../db/migrations/000009_comments.up.sql
if [ -f 000009_comments.up.sql ]; then schema=000009_comments.up.sql; fi
SECRET="$pass" "$build/bench" "$(docker port "$pg" 5432/tcp)" "$(docker port "$rd" 6379/tcp)" "$schema" "$@"
