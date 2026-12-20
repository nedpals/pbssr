#!/usr/bin/env bash
set -euo pipefail

pbssr_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
fixtures="$pbssr_root/examples/ssr-fixtures"
out_dir="${PBSSR_BOOTSTRAP_MODES_OUT:-$pbssr_root/.profiles/bootstrap-modes}"
go_bin="${GO:-go}"
node_bin="${NODE:-node}"
variants="react,preact,preact-precompiled,vue-sfc,svelte,solid,plain"
charsets="ascii,escape"
modes="legacy,escape,raw,combined"
profile_iters="${PBSSR_BOOTSTRAP_MODES_PROFILE_ITERS:-10}"
profile_warmup="${PBSSR_BOOTSTRAP_MODES_PROFILE_WARMUP:-2}"
profile_runs="${PBSSR_BOOTSTRAP_MODES_PROFILE_RUNS:-3}"
node_iters="${PBSSR_BOOTSTRAP_MODES_NODE_ITERS:-20}"
node_runs="${PBSSR_BOOTSTRAP_MODES_NODE_RUNS:-3}"
benchtime="${PBSSR_BOOTSTRAP_MODES_BENCHTIME:-300ms}"
bench_count="${PBSSR_BOOTSTRAP_MODES_BENCH_COUNT:-3}"
gomaxprocs="${PBSSR_BOOTSTRAP_MODES_GOMAXPROCS:-4}"

mkdir -p "$out_dir"
out_dir="$(cd "$out_dir" && pwd)"
mkdir -p "$out_dir/bin"

if [[ "${PBSSR_BOOTSTRAP_MODES_REBUILD:-0}" == "1" || ! -d "$fixtures/node_modules" ]]; then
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

echo "==> building Go API binary"
(
  cd "$fixtures"
  CGO_ENABLED=0 "$go_bin" build -o "$out_dir/bin/bench-go-api" ./cmd/bench-go-api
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
  echo "os=$(uname -srm)"
  echo "macos=$(sw_vers -productVersion 2>/dev/null || true)"
  echo "cpu_brand=$(sysctl -n machdep.cpu.brand_string 2>/dev/null || true)"
  echo "cpu_count=$(sysctl -n hw.ncpu 2>/dev/null || getconf _NPROCESSORS_ONLN)"
  echo "load1=$(sysctl -n vm.loadavg 2>/dev/null || cat /proc/loadavg 2>/dev/null || uptime)"
  echo "gomaxprocs=$gomaxprocs"
  echo "variants=$variants"
  echo "charsets=$charsets"
  echo "bootstrap_modes=$modes"
  echo "profile_iters=$profile_iters profile_warmup=$profile_warmup profile_runs=$profile_runs"
  echo "node_iters=$node_iters node_runs=$node_runs"
  echo "go_benchtime=$benchtime go_bench_count=$bench_count"
  echo "node_env=production (enforced by bench-node-engine.mjs)"
  echo "bundle_define=process.env.NODE_ENV=\"production\" (examples/ssr-fixtures/build.mjs)"
  echo "pnpm_lock_sha256=$(shasum -a 256 "$fixtures/pnpm-lock.yaml" | awk '{print $1}')"
  echo "go_sum_sha256=$(shasum -a 256 "$fixtures/go.sum" | awk '{print $1}')"
  echo "fixture_bundle_bytes_and_sha256:"
  fixture_total=0
  for bundle in \
    "dist/items-1000.cjs" \
    "dist/items-1000-preact.cjs" \
    "dist/items-1000-preact-precompiled.cjs" \
    "dist/items-1000-vue.cjs" \
    "dist/items-svelte/server/ssr/entry-server.cjs" \
    "dist/items-solid/server/ssr/entry-server.cjs" \
    "dist/items-1000-plain.cjs"; do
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

echo "==> verifying bootstrap mode parity and raw reuse eligibility"
(
  cd "$fixtures"
  PBSSR_REQUIRE_FIXTURES=1 "$go_bin" test -count=1 -v \
    -run '^(TestItems1000BootstrapModes|TestItems1000BootstrapSnapshotFallbacks)$' .
) | tee "$out_dir/verify.txt"

echo "==> Goja in-process bootstrap mode profile"
(
  cd "$fixtures"
  GOMAXPROCS="$gomaxprocs" \
    PBSSR_MATCHED_BOOTSTRAP_OUT="$out_dir/engine-go-profile.json" \
    PBSSR_MATCHED_BOOTSTRAP_ITERS="$profile_iters" \
    PBSSR_MATCHED_BOOTSTRAP_WARMUP="$profile_warmup" \
    PBSSR_MATCHED_BOOTSTRAP_RUNS="$profile_runs" \
    PBSSR_MATCHED_GO_VERSION="$go_version" \
    "$go_bin" test -count=1 -run '^TestProfileMatchedBootstrapModes$' -v .
) | tee "$out_dir/engine-go-profile.txt"

echo "==> Goja in-process bootstrap mode allocations (BenchmarkMatchedBootstrapModes)"
(
  cd "$fixtures"
  GOMAXPROCS="$gomaxprocs" "$go_bin" test -run '^$' \
    -bench '^BenchmarkMatchedBootstrapModes$' \
    -benchmem -benchtime="$benchtime" -count="$bench_count" .
) | tee "$out_dir/engine-go-bench.txt"

echo "==> Node in-process bootstrap mode measurements"
(
  cd "$fixtures"
  NODE_ENV=production "$node_bin" bench-node-engine.mjs \
    --api-bin "$out_dir/bin/bench-go-api" \
    --out "$out_dir/engine-node.json" \
    --iterations "$node_iters" \
    --warmup 3 \
    --runs "$node_runs" \
    --variants "$variants" \
    --cases genuine-1000 \
    --charsets "$charsets" \
    --modes "$modes"
) | tee "$out_dir/engine-node.txt"

{
  echo "post_run_date=$(date -u +%Y-%m-%dT%H:%M:%SZ)"
  echo "post_run_load=$(sysctl -n vm.loadavg 2>/dev/null || cat /proc/loadavg 2>/dev/null || uptime)"
} >> "$out_dir/environment.txt"

echo "==> generating summary"
python3 "$pbssr_root/scripts/summarize-bootstrap-modes.py" "$out_dir" > "$out_dir/summary.txt"

echo "==> saved raw and summary results under $out_dir"
echo "    environment.txt verify.txt engine-go-profile.json engine-go-profile.txt"
echo "    engine-go-bench.txt engine-node.json engine-node.txt summary.txt"
