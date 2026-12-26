#!/bin/bash
set -eu
cd "$(dirname "$0")"
dir=$(mktemp -d)
export LAB_DIR="$dir/fixture"
cleanup() {
 if [ -f "$LAB_DIR/lab.yaml" ]; then
  python3 lab.py down
  rm -f "$LAB_DIR"/{data,lab.yaml,ready,down,resume}
  rmdir "$LAB_DIR"
 fi
 rmdir "$dir"
}
trap cleanup EXIT
python3 lab.py up
for mode in outbox variants scale likes continuous kafka dlq outage; do
 python3 lab.py "$mode"
done
python3 validate.py
python3 summary.py
