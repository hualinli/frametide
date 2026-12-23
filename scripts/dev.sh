#!/bin/sh
set -eu
set -a
. ./.env
set +a

go build -o ./bin/ ./cmd/...
workers=''
stop_workers() {
    for pid in $workers; do kill -TERM "$pid" 2>/dev/null || true; done
    for pid in $workers; do wait "$pid" || true; done
}
trap stop_workers EXIT
trap 'exit 0' INT TERM
for app in media-worker interaction-worker relay comment-cleaner feed-worker watch-worker; do
    "./bin/$app" &
    workers="$workers $!"
done
./bin/interaction-worker --target=comment &
workers="$workers $!"
./bin/api
