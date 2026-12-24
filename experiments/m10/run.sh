#!/bin/bash
set -eu
cd "$(dirname "$0")"
tmp=$(mktemp -d)
password=$(openssl rand -hex 20)
rd=''
cleanup(){
 if [ -n "$rd" ]; then docker rm -fv "$rd" >/dev/null; fi
 rm -f "$tmp/bench"
 rmdir "$tmp"
}
trap cleanup EXIT
go build -mod=readonly -o "$tmp/bench" main.go
rd=$(docker run -d -p 127.0.0.1::6379 --memory=3g redis:8.10.2-alpine redis-server --requirepass "$password" --appendonly yes --maxmemory 1gb --maxmemory-policy noeviction --save '')
for i in {1..60}; do
 if docker exec -e REDISCLI_AUTH="$password" "$rd" redis-cli ping 2>/dev/null | grep -q PONG; then break; fi
 sleep .2
done
SECRET="$password" "$tmp/bench" "$(docker port "$rd" 6379/tcp)" "$@"
