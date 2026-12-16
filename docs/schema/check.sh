#!/bin/sh
set -eu
cd "$(dirname "$0")/../.."
go test -count=1 ./internal/media ./internal/video
# Only disposable fixtures, no app DSN or database volume.
COPYFILE_DISABLE=1 tar --format=ustar -cf - db/migrations/000001_users.up.sql docs/schema/*.sql |
docker run --rm -i --network none --user postgres --entrypoint sh postgres:18.6 -ec '
  dir=$(mktemp -d)
  cd "$dir"
  tar -xf -
  initdb -D "$dir/dbdata" --auth-local=trust --auth-host=reject >/dev/null
  pg_ctl -D "$dir/dbdata" -l "$dir/pg.log" -o "-k $dir -c listen_addresses=" -w start >/dev/null
  export PGHOST="$dir" PGDATABASE=postgres
  run() { psql -X -qAt -v ON_ERROR_STOP=1 "$@"; }
  run -f db/migrations/000001_users.up.sql -f docs/schema/media.up.sql -f docs/schema/optional.up.sql
  cd docs/schema
  test "$(run -c "SELECT count(*) FROM pg_trigger WHERE NOT tgisinternal")" = 0
  run -f publish.sql -f operations.sql -f verify.sql >setup.log
  grep -Fx "stale-lease 0" setup.log
  grep -Fx "draft|1" setup.log

  run -f publish.sql -f race-a.sql >a.log &
  a=$!
  i=0
  until [ -e locked ]; do i=$((i+1)); [ "$i" -lt 150 ] || exit 1; sleep .03; done
  run -f publish.sql -f race-b.sql >b.log &
  b=$!
  run -f operations.sql -f race-c.sql >c.log &
  c=$!
  i=0
  until [ "$(run -c "SELECT count(*) FROM pg_stat_activity WHERE cardinality(pg_blocking_pids(pid)) > 0")" = 2 ]; do
    i=$((i+1)); [ "$i" -lt 80 ] || exit 1; sleep .03
  done
  touch release
  wait "$a"; wait "$b"; wait "$c"
  grep -Fx "published 1" a.log
  grep -Fx "duplicate 0" b.log
  grep -Fx "replacement 0" c.log
  run -f operations.sql -f after.sql >result.log
  diff -u - result.log <<EOF
published|2|101
1
snapshot 1
detached 1
marked 1
recycling|4|5
deleted|3|
EOF
  run -f optional.down.sql -f media.down.sql
  run -f media.up.sql -f optional.up.sql
  echo "OK: no custom triggers, explicit writes, rollback, CAS contention and re-apply"
  pg_ctl -D "$dir/dbdata" -m fast -w stop >/dev/null
'
