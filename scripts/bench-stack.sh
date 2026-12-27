#!/bin/bash
# Sourced by bench.sh. Never run without the isolated fixture variables.
export FT_PPROF=1 FT_TRACE_ENDPOINT=http://127.0.0.1:24318/v1/traces FT_TRACE_RATIO=${TRACE_RATIO:-0.01}
export FT_IP_RATE_FACTOR=${IP_FACTOR:-1}
mkdir -p "$dir/bin"
go build -mod=readonly -o "$dir/bin/" ./cmd/...
tasks=()
finish() {
  for p in "${tasks[@]}"; do kill -TERM "$p" 2>/dev/null || true; done
  for p in "${tasks[@]}"; do wait "$p" || true; done
}
trap finish EXIT
for role in api media-worker relay feed-worker comment-cleaner watch-worker video comment; do
  args=("$dir/bin/$role")
  case "$role" in
    video|comment) args=("$dir/bin/interaction-worker" "--target=$role");;
  esac
  GOMAXPROCS=2 "${args[@]}" >"$dir/$role.log" 2>&1 &
  tasks+=("$!")
done
sleep 3
for p in "${tasks[@]}"; do kill -0 "$p"; done
curl -sf http://127.0.0.1:29091/metrics >/dev/null
if [ "$action" = "stack" ]; then
 wait "${tasks[0]}"
elif [ "$action" = "run" ]; then
 "$dir/bin/bench" run "$@"
else
 bash "$@"
fi
