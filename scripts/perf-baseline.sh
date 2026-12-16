#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
mkdir -p .dev/perf
out=".dev/perf/$(date -u +%Y%m%dT%H%M%SZ)-$$.jsonl"
echo "Report: $out"
timeout=10m
for arg in "$@"; do
  case "$arg" in
    -perf.duration=*) timeout=73h ;;
    -perf.interval=*|-perf.files=*) ;;
    *) echo "Usage: bash scripts/perf-baseline.sh [-perf.duration=24h] [-perf.interval=30s] [-perf.files=10000]" >&2; exit 2 ;;
  esac
done
GOFLAGS=-p=2 GOMAXPROCS=2 go test -count=1 -tags perfbaseline -timeout="$timeout" \
  -run '^Test(PerformanceBaseline|PerfStats)$' ./internal/server -args -perf.output="../../$out" "$@"
tail -n 1 "$out"
