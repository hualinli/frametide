#!/bin/bash
set -eu
box=$(docker run -d --rm --network none -e POSTGRES_PASSWORD="$(openssl rand -hex 20)" postgres:18.6)
trap 'docker stop -t 3 "$box" >/dev/null' EXIT
for i in {1..60}; do docker exec "$box" pg_isready -h 127.0.0.1 -U postgres >/dev/null && break; sleep .3; done
docker exec -i "$box" psql -X -U postgres < visibility.sql > visibility.txt
cat visibility.txt
