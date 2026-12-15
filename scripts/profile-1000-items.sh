#!/usr/bin/env bash
set -euo pipefail

pbssr_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
fixtures="$pbssr_root/examples/ssr-fixtures"
out_dir="${PBSSR_PROFILE_DIR:-$pbssr_root/.profiles/items-1000}"
go_bin="${GO:-go}"
cpu="${PBSSR_PROFILE_CPU:-4}"
iters="${PBSSR_PROFILE_ITERS:-30}"
warmup="${PBSSR_PROFILE_WARMUP:-3}"
benchtime="${PBSSR_PROFILE_BENCHTIME:-500ms}"
bench_count="${PBSSR_PROFILE_BENCH_COUNT:-3}"
cpu_runs="${PBSSR_PROFILE_CPU_RUNS:-20}"
mem_runs="${PBSSR_PROFILE_MEM_RUNS:-10}"
mem_rate="${PBSSR_PROFILE_MEM_RATE:-65536}"

mkdir -p "$out_dir"

if [[ "${PBSSR_PROFILE_REBUILD:-0}" == "1" || ! -f "$fixtures/dist/items-1000.cjs" ]]; then
  if [[ ! -d "$pbssr_root/node_modules" || ! -d "$fixtures/node_modules" ]]; then
    (cd "$pbssr_root" && pnpm install --frozen-lockfile)
    (cd "$fixtures" && pnpm install --frozen-lockfile)
  fi
  (cd "$fixtures" && pnpm run build)
fi

echo "==> phase report (1000-item page)"
(
  cd "$fixtures"
  PBSSR_PROFILE_ITEMS=1 PBSSR_PROFILE_ITERS="$iters" PBSSR_PROFILE_WARMUP="$warmup" \
    "$go_bin" test -count=1 -cpu="$cpu" -run '^TestProfileItems1000$' -v .
) | tee "$out_dir/report.txt"

echo "==> benchmarks (pooled, fresh, parallel, stages, cached hit/miss)"
(
  cd "$fixtures"
  "$go_bin" test -run '^$' -cpu="$cpu" -bench '^BenchmarkItems1000' -benchmem -benchtime="$benchtime" -count="$bench_count" .
) | tee "$out_dir/benchmarks.txt"

echo "==> building profiling test binary"
(cd "$fixtures" && "$go_bin" test -c -o "$out_dir/ssrfixtures-items1000.test" .)
profile_bin="$out_dir/ssrfixtures-items1000.test"

echo "==> CPU profile (full page, pooled)"
(
  cd "$fixtures"
  "$profile_bin" \
    -test.run '^$' -test.cpu="$cpu" \
    -test.bench '^BenchmarkItems1000FullPooled$' \
    -test.benchmem \
    -test.benchtime="${cpu_runs}x" \
    -test.cpuprofile="$out_dir/cpu.pprof"
) | tee "$out_dir/cpu-run.txt"

echo "==> allocation profile (full page, pooled)"
(
  cd "$fixtures"
  "$profile_bin" \
    -test.run '^$' -test.cpu="$cpu" \
    -test.bench '^BenchmarkItems1000FullPooled$' \
    -test.benchmem \
    -test.benchtime="${mem_runs}x" \
    -test.memprofile="$out_dir/mem.pprof" \
    -test.memprofilerate="$mem_rate"
) | tee "$out_dir/mem-run.txt"

"$go_bin" tool pprof -top -nodecount=30 -sample_index=cpu "$profile_bin" "$out_dir/cpu.pprof" > "$out_dir/cpu-top.txt"
"$go_bin" tool pprof -top -cum -nodecount=30 "$profile_bin" "$out_dir/cpu.pprof" > "$out_dir/cpu-cum.txt"
"$go_bin" tool pprof -top -nodecount=30 -sample_index=alloc_space "$profile_bin" "$out_dir/mem.pprof" > "$out_dir/alloc-space.txt"
"$go_bin" tool pprof -top -nodecount=30 -sample_index=alloc_objects "$profile_bin" "$out_dir/mem.pprof" > "$out_dir/alloc-objects.txt"

echo "==> saved reports and profiles under $out_dir"
echo "    report.txt benchmarks.txt cpu-top.txt cpu-cum.txt alloc-space.txt alloc-objects.txt"
