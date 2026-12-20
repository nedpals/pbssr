#!/usr/bin/env bash
set -euo pipefail

pbssr_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
fixtures="$pbssr_root/examples/ssr-fixtures"
out_dir="${PBSSR_MATCHED_OUT:-$pbssr_root/.profiles/matched-ssr}"
go_bin="${GO:-go}"
node_bin="${NODE:-node}"
runs="${PBSSR_MATCHED_RUNS:-3}"
duration="${PBSSR_MATCHED_DURATION:-2s}"
cache_duration="${PBSSR_MATCHED_CACHE_DURATION:-1s}"
engine_iters="${PBSSR_MATCHED_ENGINE_ITERS:-30}"
engine_runs="${PBSSR_MATCHED_ENGINE_RUNS:-3}"
benchtime="${PBSSR_MATCHED_BENCHTIME:-500ms}"
bench_count="${PBSSR_MATCHED_BENCH_COUNT:-3}"
profile_iters="${PBSSR_MATCHED_PROFILE_ITERS:-20}"
profile_warmup="${PBSSR_MATCHED_PROFILE_WARMUP:-2}"
gomaxprocs="${PBSSR_MATCHED_GOMAXPROCS:-4}"
load_warmup="${PBSSR_MATCHED_LOAD_WARMUP:-5}"
cache_benchtime="${PBSSR_MATCHED_CACHE_BENCHTIME:-500ms}"
cache_count="${PBSSR_MATCHED_CACHE_COUNT:-5}"

mkdir -p "$out_dir"
out_dir="$(cd "$out_dir" && pwd)"
mkdir -p "$out_dir/bin"

required_bundles=(
  "dist/items-1000.cjs"
  "dist/items-1000-preact.cjs"
  "dist/items-1000-preact-precompiled.cjs"
  "dist/items-1000-plain.cjs"
  "dist/items-1000-plain-fast.cjs"
  "dist/items-1000-vue.cjs"
  "dist/items-1000-stream.cjs"
  "dist/items-svelte/server/ssr/entry-server.cjs"
  "dist/items-solid/server/ssr/entry-server.cjs"
)

if [[ "${PBSSR_MATCHED_REBUILD:-0}" == "1" || ! -d "$fixtures/node_modules" ]]; then
  echo "==> installing ssr-fixtures dependencies"
  (cd "$fixtures" && pnpm install --frozen-lockfile)
fi
echo "==> building ssr-fixtures bundles"
(cd "$fixtures" && pnpm run build)

go_version="$(cd "$fixtures" && "$go_bin" version)"
node_version="$("$node_bin" --version)"
pnpm_version="$(cd "$fixtures" && pnpm --version)"
goja_version="$(awk '/github.com\/dop251\/goja/{print $2}' "$pbssr_root/go.mod" | head -n 1)"
git_commit="$(git -C "$pbssr_root" rev-parse HEAD)"
git_branch="$(git -C "$pbssr_root" rev-parse --abbrev-ref HEAD)"
redis_version="$(redis-server --version 2>/dev/null || true)"

echo "==> building matched benchmark binaries"
(
  cd "$fixtures"
  CGO_ENABLED=0 "$go_bin" build -o "$out_dir/bin/bench-pbssr-server" ./cmd/bench-pbssr-server
  CGO_ENABLED=0 "$go_bin" build -o "$out_dir/bin/bench-go-api" ./cmd/bench-go-api
  CGO_ENABLED=0 "$go_bin" build -o "$out_dir/bin/bench-go-template" ./cmd/bench-go-template
  CGO_ENABLED=0 "$go_bin" build -o "$out_dir/bin/bench-matched-ssr" ./cmd/bench-matched-ssr
)

echo "==> recording environment"
{
  echo "date=$(date -u +%Y-%m-%dT%H:%M:%SZ)"
  echo "git_commit=$git_commit"
  echo "git_branch=$git_branch"
  echo "go_version=$go_version"
  echo "goja_version=$goja_version"
  echo "node_version=$node_version"
  echo "pnpm_version=$pnpm_version"
  echo "redis_version=$redis_version"
  echo "os=$(uname -srm)"
  echo "macos=$(sw_vers -productVersion 2>/dev/null || true)"
  echo "cpu_brand=$(sysctl -n machdep.cpu.brand_string 2>/dev/null || true)"
  echo "cpu_count=$(sysctl -n hw.ncpu 2>/dev/null || getconf _NPROCESSORS_ONLN)"
  echo "load1=$(sysctl -n vm.loadavg 2>/dev/null || cat /proc/loadavg 2>/dev/null || uptime)"
  echo "gomaxprocs=$gomaxprocs"
  echo "matched_runs=$runs"
  echo "matched_duration=$duration"
  echo "cache_duration=$cache_duration"
  echo "engine_iters=$engine_iters engine_runs=$engine_runs"
  echo "go_benchtime=$benchtime go_bench_count=$bench_count"
  echo "profile_iters=$profile_iters profile_warmup=$profile_warmup"
  echo "cache_benchtime=$cache_benchtime cache_count=$cache_count"
  echo "node_env=production (enforced by bench-node-sidecar.mjs and bench-node-engine.mjs)"
  echo "bundle_define=process.env.NODE_ENV=\"production\" (examples/ssr-fixtures/build.mjs)"
  echo "pnpm_lock_sha256=$(shasum -a 256 "$fixtures/pnpm-lock.yaml" | awk '{print $1}')"
  echo "go_sum_sha256=$(shasum -a 256 "$fixtures/go.sum" | awk '{print $1}')"
  echo "redis_go_sum_sha256=$(shasum -a 256 "$pbssr_root/cache/redis/go.sum" | awk '{print $1}')"
  echo "pbssr_server_binary_bytes=$(wc -c < "$out_dir/bin/bench-pbssr-server" | tr -d '[:space:]')"
  echo "go_api_binary_bytes=$(wc -c < "$out_dir/bin/bench-go-api" | tr -d '[:space:]')"
  echo "go_template_binary_bytes=$(wc -c < "$out_dir/bin/bench-go-template" | tr -d '[:space:]')"
  node_exec="$("$node_bin" -p 'process.execPath')"
  echo "node_binary=$node_exec"
  echo "node_binary_bytes=$(wc -c < "$node_exec" | tr -d '[:space:]')"
  echo "fixture_bundle_bytes_and_sha256:"
  fixture_total=0
  for bundle in "${required_bundles[@]}"; do
    bundle_bytes="$(wc -c < "$fixtures/$bundle" | tr -d '[:space:]')"
    fixture_total=$((fixture_total + bundle_bytes))
    bundle_sha="$(shasum -a 256 "$fixtures/$bundle" | awk '{print $1}')"
    echo "  $bundle bytes=$bundle_bytes sha256=$bundle_sha"
  done
  echo "fixture_bundle_total_bytes=$fixture_total"
  echo "node_framework_versions:"
  (cd "$fixtures" && "$node_bin" --input-type=module <<'NODE'
import { readFileSync } from 'node:fs';
const packages = [
  'react', 'react-dom', 'preact', 'preact-render-to-string',
  'svelte', 'solid-js', 'vue', '@vue/server-renderer',
  'vite', 'esbuild', 'typescript',
  '@sveltejs/vite-plugin-svelte', 'vite-plugin-solid',
];
for (const name of packages) {
  const pkg = JSON.parse(readFileSync(`node_modules/${name}/package.json`, 'utf8'));
  console.log(`  ${name}=${pkg.version}`);
}
NODE
  )
} | tee "$out_dir/environment.txt"

echo "==> verifying shared-bundle equivalence"
"$out_dir/bin/bench-matched-ssr" \
  -phase verify \
  -pbssr-bin "$out_dir/bin/bench-pbssr-server" \
  -api-bin "$out_dir/bin/bench-go-api" \
  -node-bin "$node_bin" \
  -go-template-bin "$out_dir/bin/bench-go-template" \
  -sidecar-script "$fixtures/bench-node-sidecar.mjs" \
  -fixtures-dir "$fixtures" \
  -variants all \
  -cases all \
  -charsets ascii,escape \
  -out "$out_dir/verify.json" \
  -summary "$out_dir/verify.txt" | tee "$out_dir/verify.stdout.txt"

echo "==> Go in-process phase profile (matched matrix)"
(
  cd "$fixtures"
  GOMAXPROCS="$gomaxprocs" \
    PBSSR_MATCHED_PROFILE_OUT="$out_dir/engine-go-profile.json" \
    PBSSR_MATCHED_PROFILE_ITERS="$profile_iters" \
    PBSSR_MATCHED_PROFILE_WARMUP="$profile_warmup" \
    PBSSR_MATCHED_GO_VERSION="$go_version" \
    "$go_bin" test -count=1 -run '^TestProfileMatchedEngine$' -v .
) | tee "$out_dir/engine-go-profile.txt"

echo "==> Go in-process allocations (BenchmarkMatchedEngine)"
(
  cd "$fixtures"
  GOMAXPROCS="$gomaxprocs" "$go_bin" test -run '^$' -bench '^BenchmarkMatchedEngine$' \
    -benchmem -benchtime="$benchtime" -count="$bench_count" .
) | tee "$out_dir/engine-go-bench.txt"

echo "==> Node in-process matched engine measurements"
(
  cd "$fixtures"
  NODE_ENV=production "$node_bin" bench-node-engine.mjs \
    --api-bin "$out_dir/bin/bench-go-api" \
    --out "$out_dir/engine-node.json" \
    --iterations "$engine_iters" \
    --warmup 3 \
    --runs "$engine_runs" \
    --variants all \
    --cases all \
    --charsets ascii,escape
) | tee "$out_dir/engine-node.txt"

run_load() {
  local name="$1"
  local modes="$2"
  local variants="$3"
  local cases="$4"
  local run_duration="$5"
  local rps="$6"
  local charsets="${7:-ascii}"
  local args=(
    -phase load
    -pbssr-bin "$out_dir/bin/bench-pbssr-server"
    -api-bin "$out_dir/bin/bench-go-api"
    -node-bin "$node_bin"
    -go-template-bin "$out_dir/bin/bench-go-template"
    -sidecar-script "$fixtures/bench-node-sidecar.mjs"
    -fixtures-dir "$fixtures"
    -modes "$modes"
    -variants "$variants"
    -cases "$cases"
    -charsets "$charsets"
    -runs "$runs"
    -duration "$run_duration"
    -warmup "$load_warmup"
    -gomaxprocs "$gomaxprocs"
    -out "$out_dir/load-$name.json"
    -summary "$out_dir/load-$name.tsv"
  )
  if [[ -n "$rps" ]]; then
    args+=(-rps "$rps")
  fi
  echo "==> sustained open-arrival load: $name"
  "$out_dir/bin/bench-matched-ssr" "${args[@]}" \
    > "$out_dir/load-$name.stdout.txt" 2> "$out_dir/load-$name.progress.txt"
}

run_load main pbssr-pooled,node-sidecar all all "$duration" ""
run_load cache pbssr-cache,node-cache all genuine-1000 "$cache_duration" 100
run_load fresh pbssr-fresh,pbssr-pooled,node-fresh,node-sidecar react,plain-fast genuine-20,genuine-100,genuine-1000 "$duration" ""
run_load stream pbssr-pooled,node-sidecar stream all "$duration" ""
run_load template go-template go-template all "$duration" "" "ascii,escape"

echo "==> fully drained large local cache hit benchmark"
(
  cd "$pbssr_root"
  GOMAXPROCS="$gomaxprocs" "$go_bin" test -run '^$' -bench '^BenchmarkResponseCacheLargeLocalHit$' \
    -benchmem -benchtime="$cache_benchtime" -count="$cache_count" .
) | tee "$out_dir/cache-local.txt"

echo "==> fully drained large Redis replica cache hit benchmark (normal path baseline)"
(
  cd "$pbssr_root/cache/redis"
  PBSSR_REQUIRE_REDIS=1 GOMAXPROCS="$gomaxprocs" "$go_bin" test -run '^$' \
    -bench '^(BenchmarkResponseCacheLargeRedisReplicaHit|BenchmarkLargeCacheDocumentRedisStoreGet)$' \
    -benchmem -benchtime="$cache_benchtime" -count="$cache_count" .
) | tee "$out_dir/cache-redis.txt"

{
  echo "post_run_date=$(date -u +%Y-%m-%dT%H:%M:%SZ)"
  echo "post_run_load=$(sysctl -n vm.loadavg 2>/dev/null || cat /proc/loadavg 2>/dev/null || uptime)"
} >> "$out_dir/environment.txt"

echo "==> generating combined summary"
python3 "$pbssr_root/scripts/summarize-matched-ssr.py" "$out_dir" > "$out_dir/summary.txt"

echo "==> saved raw and summary results under $out_dir"
echo "    environment.txt verify.json engine-go-profile.json engine-go-bench.txt engine-node.json"
echo "    load-main.json load-cache.json load-fresh.json load-stream.json load-template.json cache-local.txt cache-redis.txt summary.txt"
