#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")"
: "${FT_REPO:?set FT_REPO to your FrameTide checkout}"
: "${CHROMIUM_PATH:?set CHROMIUM_PATH to the Chromium executable}"
if test -e .config || test -e .lab; then echo 'Use a fresh directory'; exit 1; fi
npm install --ignore-scripts --no-audit --no-fund playwright-core@1.66.0
trap 'python3 run.py down' EXIT
python3 run.py up
python3 run.py build
python3 media.py
python3 cost.py >cost.json
python3 large.py >large.json
for mode in media pools revised memory; do python3 run.py ui "$mode"; done
python3 summary.py
python3 run.py api >isolated.csv
python3 run.py recheck >isolated-control.csv
python3 run.py rtt >isolated-rtt.csv
python3 report.py isolated isolated-control isolated-rtt
