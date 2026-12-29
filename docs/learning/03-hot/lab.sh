#!/bin/bash
set -euo pipefail
cd "$(dirname "$0")"
box=$(docker run -d --rm --network none --memory=1g -e POSTGRES_PASSWORD="$(openssl rand -hex 20)" postgres:18.6)
trap 'docker stop -t 3 "$box" >/dev/null' EXIT
for i in {1..60}; do docker exec "$box" pg_isready -h 127.0.0.1 -U postgres >/dev/null && break; sleep .3; done
psql_lab(){ docker exec -i "$box" psql -XqAt -v ON_ERROR_STOP=1 -U postgres; }
psql_lab < setup.sql
psql_lab < "${MIGRATION:-../../../db/migrations/000009_comments.up.sql}"
psql_lab < versions.sql | sed '/^$/d;s/[[:space:]]*$//' > versions.txt
psql_lab < churn.sql | sed '/^$/d;s/[[:space:]]*$//' > churn.txt
