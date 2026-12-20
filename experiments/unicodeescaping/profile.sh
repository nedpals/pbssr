#!/usr/bin/env bash
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
out_dir="${PBSSR_UNICODE_OUT:-$repo_root/.profiles/unicode-escaping}"
cpu="${PBSSR_UNICODE_CPU:-4}"
iters="${PBSSR_UNICODE_ITERS:-30}"
warmup="${PBSSR_UNICODE_WARMUP:-5}"
benchtime="${PBSSR_UNICODE_BENCHTIME:-500ms}"
bench_count="${PBSSR_UNICODE_BENCH_COUNT:-5}"
profile_time="${PBSSR_UNICODE_PROFILE_TIME:-2s}"

mkdir -p "$out_dir"
cd "$repo_root"

if [[ "${PBSSR_UNICODE_REBUILD:-1}" == "1" ]]; then
  node experiments/unicodeescaping/build.mjs
fi

echo "==> controlled profile report"
PBSSR_UNICODE_PROFILE=1 PBSSR_UNICODE_ITERS="$iters" PBSSR_UNICODE_WARMUP="$warmup" \
  go test ./experiments/unicodeescaping -run '^TestProfileControlledEscaping$' -v -count=1 -cpu="$cpu" -timeout=10m \
  > "$out_dir/profile.txt" 2>&1
cat "$out_dir/profile.txt"

echo "==> benchmarks (pooled and fresh HTTP, direct pipeline, escape stages)"
for spec in \
  "http-pooled:^BenchmarkControlledHTTPFetchPooled$" \
  "http-fresh:^BenchmarkControlledHTTPFetchFresh$" \
  "pipeline:^BenchmarkControlledMeasurePipeline$" \
  "escape-stages:^BenchmarkControlledEscapeStages$"; do
  name="${spec%%:*}"
  regex="${spec#*:}"
  go test ./experiments/unicodeescaping -run '^$' -bench "$regex" \
    -benchmem -benchtime="$benchtime" -count="$bench_count" -cpu="$cpu" \
    > "$out_dir/bench-${name}.txt" 2>&1
  cat "$out_dir/bench-${name}.txt"
done

echo "==> CPU and allocation profiles for unicode-escape"
for spec in \
  "js:pooled/js/unicode-escape" \
  "native:pooled/native/unicode-escape"; do
  name="${spec%%:*}"
  bench="${spec#*:}"
  go test ./experiments/unicodeescaping -run '^$' \
    -bench "^BenchmarkControlledHTTPFetchPooled$/${bench}$" \
    -benchmem -benchtime="$profile_time" -cpu="$cpu" \
    -cpuprofile="$out_dir/cpu-${name}.pprof" \
    -memprofile="$out_dir/mem-${name}.pprof" \
    > "$out_dir/profile-run-${name}.txt" 2>&1
  go tool pprof -top -nodecount=25 -sample_index=cpu \
    "$out_dir/cpu-${name}.pprof" > "$out_dir/cpu-${name}-top.txt"
  go tool pprof -top -nodecount=25 -sample_index=alloc_space \
    "$out_dir/mem-${name}.pprof" > "$out_dir/alloc-${name}-top.txt"
  go tool pprof -top -nodecount=25 -sample_index=alloc_objects \
    "$out_dir/mem-${name}.pprof" > "$out_dir/alloc-objects-${name}-top.txt"
done

echo "==> saved report, benchmarks, and profiles under $out_dir"
