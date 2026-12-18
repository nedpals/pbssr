#!/usr/bin/env bash
set -euo pipefail

pbssr_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
fixtures="$pbssr_root/examples/ssr-fixtures"
out_dir="${PBSSR_PGO_GC_DIR:-$pbssr_root/.profiles/pgo-gc}"
go_bin="${GO:-go}"
cpu="${PBSSR_PGO_GC_CPU:-4}"
profile_benchtime="${PBSSR_PGO_GC_PROFILE_BENCHTIME:-20x}"
pgo_benchtime="${PBSSR_PGO_GC_BENCHTIME:-500ms}"
pgo_count="${PBSSR_PGO_GC_COUNT:-6}"
gc_benchtime="${PBSSR_PGO_GC_GC_BENCHTIME:-750ms}"
gc_count="${PBSSR_PGO_GC_GC_COUNT:-3}"
memlimit="${PBSSR_PGO_GC_MEMLIMIT:-256MiB}"

mkdir -p "$out_dir"

if [[ "${PBSSR_PGO_GC_REBUILD:-0}" == "1" || ! -f "$fixtures/dist/items-1000.cjs" || ! -f "$fixtures/dist/items-1000-vue.cjs" ]]; then
  if [[ ! -d "$pbssr_root/node_modules" || ! -d "$fixtures/node_modules" ]]; then
    (cd "$pbssr_root" && pnpm install --frozen-lockfile)
    (cd "$fixtures" && pnpm install --frozen-lockfile)
  fi
  (cd "$fixtures" && pnpm run build)
fi

echo "==> environment"
(
  cd "$fixtures"
  echo "date=$(date -u +%Y-%m-%dT%H:%M:%SZ)"
  echo "go=$("$go_bin" version)"
  echo "goos=$("$go_bin" env GOOS) goarch=$("$go_bin" env GOARCH)"
  echo "fixtures=$fixtures"
  echo "out_dir=$out_dir"
) | tee "$out_dir/environment.txt"

echo "==> collecting fresh CPU profile from BenchmarkItems1000FullPooled"
(
  cd "$fixtures"
  "$go_bin" test -run '^$' -pgo=off -cpu="$cpu" \
    -bench '^BenchmarkItems1000FullPooled$' -benchmem \
    -benchtime="$profile_benchtime" \
    -cpuprofile="$out_dir/cpu.pprof" . \
    | tee "$out_dir/cpu-profile-run.txt"
)
if [[ ! -s "$out_dir/cpu.pprof" ]]; then
  echo "expected CPU profile at $out_dir/cpu.pprof" >&2
  exit 1
fi

echo "==> PGO comparison (-pgo=off vs -pgo=$out_dir/cpu.pprof)"
: > "$out_dir/pgo-off.txt"
: > "$out_dir/pgo-on.txt"
for mode in off on; do
  if [[ "$mode" == "off" ]]; then
    pgo_arg="-pgo=off"
  else
    pgo_arg="-pgo=$out_dir/cpu.pprof"
  fi
  (
    cd "$fixtures"
    "$go_bin" test -run '^$' "$pgo_arg" -cpu="$cpu" \
      -bench '^BenchmarkItems1000FullPooled$' -benchmem \
      -benchtime="$pgo_benchtime" -count="$pgo_count" .
    "$go_bin" test -run '^$' "$pgo_arg" -cpu="$cpu" \
      -bench '^BenchmarkItems1000RenderVariants$/^(react|svelte)$' -benchmem \
      -benchtime="$pgo_benchtime" -count="$pgo_count" .
  ) >> "$out_dir/pgo-$mode.txt" 2>&1
done

python3 - "$out_dir/pgo-off.txt" "$out_dir/pgo-on.txt" <<'PY' | tee "$out_dir/pgo-summary.txt"
import re
import statistics
import sys

def parse(path):
    samples = {}
    with open(path, encoding="utf-8") as handle:
        for line in handle:
            if not line.startswith("Benchmark"):
                continue
            fields = line.split()
            name = re.sub(r"-\d+$", "", fields[0])
            ns = re.search(r"([\d.]+)\s+ns/op", line)
            bop = re.search(r"(\d+)\s+B/op", line)
            allocs = re.search(r"(\d+)\s+allocs/op", line)
            if not (ns and bop and allocs):
                continue
            entry = samples.setdefault(name, {"ns": [], "bop": [], "allocs": []})
            entry["ns"].append(float(ns.group(1)))
            entry["bop"].append(float(bop.group(1)))
            entry["allocs"].append(float(allocs.group(1)))
    return samples

off = parse(sys.argv[1])
on = parse(sys.argv[2])
benchmarks = [name for name in off if name in on]
missing = sorted(set(off) ^ set(on))
if missing or not benchmarks:
    raise SystemExit(f"PGO benchmark mismatch: off={sorted(off)} on={sorted(on)}")

def pct(new, old):
    if old == 0:
        return 0.0
    return (new - old) / old * 100.0

print("PGO summary (median across samples; negative delta means -pgo improved)")
print(f"{'benchmark':<45} {'metric':<10} {'off':>14} {'on':>14} {'delta':>9}")
for name in sorted(benchmarks):
    values = {}
    for metric, key, scale in (("ns/op", "ns", 1.0), ("B/op", "bop", 1.0), ("allocs/op", "allocs", 1.0)):
        values[metric] = (
            statistics.median(off[name][key]) / scale,
            statistics.median(on[name][key]) / scale,
        )
    for metric in ("ns/op", "B/op", "allocs/op"):
        old, new = values[metric]
        if metric == "ns/op":
            old_text, new_text = f"{old:.0f}", f"{new:.0f}"
        else:
            old_text, new_text = f"{old:.0f}", f"{new:.0f}"
        print(f"{name:<45} {metric:<10} {old_text:>14} {new_text:>14} {pct(new, old):>+8.2f}%")
    old_ms, new_ms = values["ns/op"][0] / 1e6, values["ns/op"][1] / 1e6
    print(f"{name:<45} {'ms/op':<10} {old_ms:>14.3f} {new_ms:>14.3f} {pct(new_ms, old_ms):>+8.2f}%")
PY

echo "==> building benchmark test binary for GOGC / GOMEMLIMIT runs"
(
  cd "$fixtures"
  "$go_bin" test -c -pgo=off -o "$out_dir/ssrfixtures-pgo-gc.test" .
)
gc_bin="$out_dir/ssrfixtures-pgo-gc.test"

run_gc_config() {
  local name="$1"
  local gogc="$2"
  local limit="$3"
  local out="$out_dir/gc-$name.txt"
  local rss_file="$out_dir/gc-$name.rss-kb"
  local pid peak rss
  if [[ -n "$limit" ]]; then
    (
      cd "$fixtures"
      exec env GOGC="$gogc" GOMEMLIMIT="$limit" "$gc_bin" \
        -test.run '^$' -test.bench '^BenchmarkItems1000FullParallel$' -test.benchmem \
        -test.benchtime="$gc_benchtime" -test.count="$gc_count" -test.cpu="$cpu"
    ) > "$out" 2>&1 &
  else
    (
      cd "$fixtures"
      exec env -u GOMEMLIMIT GOGC="$gogc" "$gc_bin" \
        -test.run '^$' -test.bench '^BenchmarkItems1000FullParallel$' -test.benchmem \
        -test.benchtime="$gc_benchtime" -test.count="$gc_count" -test.cpu="$cpu"
    ) > "$out" 2>&1 &
  fi
  pid=$!
  peak=0
  while kill -0 "$pid" 2>/dev/null; do
    rss="$(ps -o rss= -p "$pid" 2>/dev/null | tr -d ' ' || true)"
    if [[ -n "$rss" && "$rss" -gt "$peak" ]]; then
      peak="$rss"
    fi
    sleep 0.05
  done
  wait "$pid"
  echo "$peak" > "$rss_file"
}

echo "==> GOGC / GOMEMLIMIT comparison on BenchmarkItems1000FullParallel"
run_gc_config "gogc-100" "100" ""
run_gc_config "gogc-200" "200" ""
run_gc_config "gogc-400" "400" ""
run_gc_config "gogc-200-memlimit" "200" "$memlimit"

python3 - "$out_dir" "$memlimit" <<'PY' | tee "$out_dir/gc-summary.txt"
import re
import statistics
import sys

out_dir = sys.argv[1]
memlimit = sys.argv[2]
configs = [
    ("gogc-100", "100", "-"),
    ("gogc-200", "200", "-"),
    ("gogc-400", "400", "-"),
    ("gogc-200-memlimit", "200", memlimit),
]

def parse(path):
    ns, bop, allocs = [], [], []
    with open(path, encoding="utf-8") as handle:
        for line in handle:
            if not line.startswith("Benchmark"):
                continue
            ns_match = re.search(r"([\d.]+)\s+ns/op", line)
            bop_match = re.search(r"(\d+)\s+B/op", line)
            allocs_match = re.search(r"(\d+)\s+allocs/op", line)
            if not (ns_match and bop_match and allocs_match):
                continue
            ns.append(float(ns_match.group(1)))
            bop.append(float(bop_match.group(1)))
            allocs.append(float(allocs_match.group(1)))
    if not ns:
        raise SystemExit(f"no benchmark samples in {path}")
    return ns, bop, allocs

print("GOGC / GOMEMLIMIT summary (median across samples; peak RSS sampled via ps -o rss=)")
print(f"{'config':<20} {'GOGC':>5} {'GOMEMLIMIT':>11} {'ns/op':>12} {'ms/op':>8} {'renders/s':>10} {'B/op':>12} {'allocs/op':>10} {'peak RSS MiB':>13}")
for name, gogc, limit in configs:
    base = f"{out_dir}/gc-{name}"
    ns, bop, allocs = parse(base + ".txt")
    with open(base + ".rss-kb", encoding="utf-8") as handle:
        rss_kb = int(handle.read().strip() or "0")
    median_ns = statistics.median(ns)
    renders_per_sec = 1e9 / median_ns if median_ns > 0 else 0.0
    print(
        f"{name:<20} {gogc:>5} {limit:>11} "
        f"{median_ns:>12.0f} {median_ns / 1e6:>8.2f} {renders_per_sec:>10.2f} "
        f"{statistics.median(bop):>12.0f} {statistics.median(allocs):>10.0f} {rss_kb / 1024.0:>13.1f}"
    )
PY

echo "==> saved raw runs and summaries under $out_dir"
echo "    cpu.pprof pgo-off.txt pgo-on.txt pgo-summary.txt"
echo "    gc-gogc-100.txt gc-gogc-200.txt gc-gogc-400.txt gc-gogc-200-memlimit.txt gc-summary.txt"
