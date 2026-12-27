#!/bin/bash
set -eu
cd "$(dirname "$0")"
dir=$(mktemp -d)
export LAB_DIR="$dir/fixture"
trap 'python3 lab.py down; rm -f "$LAB_DIR/data" "$LAB_DIR/lab.yaml"; rmdir "$LAB_DIR" "$dir"' EXIT
python3 lab.py up
python3 lab.py production
