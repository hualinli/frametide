#!/bin/sh
set -eu

# Isolate the WAL measurement from development data and other clients.
docker run --rm -i --network none --user postgres --entrypoint sh postgres:18.6 -ec '
  dir=$(mktemp -d)
  initdb -D "$dir/db" --auth-local=trust --auth-host=reject >/dev/null
  pg_ctl -D "$dir/db" -l "$dir/server.log" -o "-k $dir -c listen_addresses= -c autovacuum=off" -w start >/dev/null
  psql -h "$dir" -X -q -v ON_ERROR_STOP=1 postgres
  pg_ctl -D "$dir/db" -m fast -w stop >/dev/null
' <<'SQL'
CREATE TABLE mark_first (
    id bigint PRIMARY KEY,
    payload text NOT NULL,
    sent_at timestamptz
);
CREATE INDEX ON mark_first (id) WHERE sent_at IS NULL;
CREATE TABLE direct_delete (LIKE mark_first INCLUDING ALL);

-- Identical initial rows and indexes. Each phase runs in 50 batches of 200.
SELECT pg_current_wal_insert_lsn() AS start_lsn \gset
SELECT format('INSERT INTO mark_first SELECT id, repeat(''x'', 256) FROM generate_series(%s, %s) id', n, n+199)
FROM generate_series(1,10000,200) n \gexec
SELECT pg_current_wal_insert_lsn() AS inserted \gset
SELECT format('INSERT INTO direct_delete SELECT id, repeat(''x'', 256) FROM generate_series(%s, %s) id', n, n+199)
FROM generate_series(1,10000,200) n \gexec

SELECT pg_current_wal_insert_lsn() AS before_mark \gset
SELECT format('UPDATE mark_first SET sent_at = now() WHERE id BETWEEN %s AND %s', n, n+199)
FROM generate_series(1,10000,200) n \gexec
SELECT pg_current_wal_insert_lsn() AS marked \gset
SELECT format('DELETE FROM mark_first WHERE id BETWEEN %s AND %s', n, n+199)
FROM generate_series(1,10000,200) n \gexec
SELECT pg_current_wal_insert_lsn() AS cleaned \gset
SELECT format('DELETE FROM direct_delete WHERE id BETWEEN %s AND %s', n, n+199)
FROM generate_series(1,10000,200) n \gexec
SELECT pg_current_wal_insert_lsn() AS finished \gset

SELECT pg_wal_lsn_diff(:'inserted', :'start_lsn') AS insert_a_bytes,
       pg_wal_lsn_diff(:'before_mark', :'inserted') AS insert_b_bytes,
       pg_wal_lsn_diff(:'marked', :'before_mark') AS mark_bytes,
       pg_wal_lsn_diff(:'cleaned', :'marked') AS delete_after_mark_bytes,
       pg_wal_lsn_diff(:'finished', :'cleaned') AS direct_delete_bytes,
       pg_wal_lsn_diff(:'inserted', :'start_lsn') + pg_wal_lsn_diff(:'cleaned', :'before_mark') AS total_a_bytes,
       pg_wal_lsn_diff(:'before_mark', :'inserted') + pg_wal_lsn_diff(:'finished', :'cleaned') AS total_b_bytes;
SQL
