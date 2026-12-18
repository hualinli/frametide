#!/bin/sh
set -eu
set -a
. ./.env
set +a

go build -o ./bin/ ./cmd/api ./cmd/media-worker ./cmd/interaction-worker
./bin/media-worker &
worker=$!
./bin/interaction-worker &
projector=$!
trap 'kill -TERM "$worker" "$projector" 2>/dev/null || true; wait "$worker" || true; wait "$projector" || true' EXIT
trap 'exit 0' INT TERM
./bin/api
