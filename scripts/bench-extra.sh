#!/bin/bash
set -eu
dir=".bench/$BENCH_SCALE"
mkdir -p "$dir/results"
bin=$dir/bin/bench
"$bin" ranges >"$dir/results/range.csv"
"$bin" probe >"$dir/results/probe.csv"
"$bin" run --mode comments --qps 240 --seconds 10 >"$dir/results/comments_repeat.csv"
"$bin" run --qps 500 --seconds 12 >"$dir/results/default_limits.csv"
sleep 6
curl -fsS http://127.0.0.1:29091/metrics > "$dir/results/extra.metrics"
