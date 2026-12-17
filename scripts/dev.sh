#!/bin/sh
set -eu
set -a
. ./.env
set +a

go build -o ./bin/ ./cmd/api ./cmd/media-worker
./bin/media-worker &
worker=$!
trap 'kill -TERM "$worker" 2>/dev/null || true; wait "$worker" || true' EXIT
trap 'exit 0' INT TERM
./bin/api
