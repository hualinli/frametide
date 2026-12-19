#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")"
if test -f .local; then echo "Run in a fresh directory without .local"; exit 1; fi
trap 'python3 run.py down' EXIT
go vet ./...
python3 run.py up
python3 run.py seed
python3 run.py read >read.csv
PLAN=force_custom_plan python3 run.py read >custom.csv
PLAN=force_generic_plan python3 run.py read >generic.csv
python3 run.py sparse
SPARSE=yes python3 run.py read >sparse.csv
python3 run.py fan >fan.csv
python3 run.py relay >relay.csv
python3 run.py check | tee guarded-checks.txt
python3 run.py end >end.csv
GUARD=1 python3 run.py read >guarded.csv
python3 run.py capacity >capacity.csv
python3 run.py small >small.csv
