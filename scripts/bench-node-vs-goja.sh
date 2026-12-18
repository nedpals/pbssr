#!/usr/bin/env bash
set -euo pipefail

pbssr_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
fixtures="$pbssr_root/examples/ssr-fixtures"
out_dir="${PBSSR_BENCH_OUT:-$pbssr_root/.profiles/node-vs-goja}"
iters="${PBSSR_BENCH_ITERS:-30}"
warmup="${PBSSR_BENCH_WARMUP:-5}"
alloc_time="${PBSSR_BENCH_ALLOC_TIME:-10x}"
go_bin="${GO:-go}"
gomaxprocs="${PBSSR_BENCH_GOMAXPROCS:-4}"
export GOMAXPROCS="$gomaxprocs"

if [[ ! -e "$fixtures/node_modules/react/package.json" ||
      ! -e "$fixtures/node_modules/react-dom/package.json" ||
      ! -e "$fixtures/node_modules/preact/package.json" ||
      ! -e "$fixtures/node_modules/preact-render-to-string/package.json" ]]; then
  echo "==> installing ssr-fixtures dependencies"
  (cd "$fixtures" && pnpm install --frozen-lockfile)
fi

if [[ "${PBSSR_BENCH_REBUILD:-0}" == "1" ||
      ! -f "$fixtures/dist/items-1000.cjs" ||
      ! -f "$fixtures/dist/items-1000-preact.cjs" ||
      ! -f "$fixtures/dist/items-1000-plain.cjs" ]]; then
  echo "==> building ssr-fixtures bundles"
  (cd "$fixtures" && pnpm run build)
fi

mkdir -p "$out_dir/bin"

echo "==> building benchmark binaries"
(
  cd "$fixtures"
  CGO_ENABLED=0 "$go_bin" build -o "$out_dir/bin/pbssr-server" ./cmd/bench-pbssr-server
  CGO_ENABLED=0 "$go_bin" build -o "$out_dir/bin/go-api" ./cmd/bench-go-api
  CGO_ENABLED=0 "$go_bin" build -o "$out_dir/bin/bench-client" ./cmd/bench-node-vs-goja
)

file_bytes() {
  wc -c < "$1" | tr -d '[:space:]'
}

mb_value() {
  awk -v bytes="$1" 'BEGIN { printf "%.2f", bytes / 1048576 }'
}

node_bin="$(node -p 'process.execPath')"
pbssr_bytes="$(file_bytes "$out_dir/bin/pbssr-server")"
api_bytes="$(file_bytes "$out_dir/bin/go-api")"
node_bytes="$(file_bytes "$node_bin")"

runtime_pkgs="$(
  cd "$fixtures"
  node --input-type=module <<'NODE'
import { createRequire } from 'node:module';
import { readFileSync, realpathSync } from 'node:fs';
import path from 'node:path';

const require = createRequire(path.join(process.cwd(), 'bench-node-sidecar.mjs'));
const seen = new Set();

function visit(name, base) {
  const resolved = require.resolve(`${name}/package.json`, { paths: [base] });
  const real = realpathSync(resolved);
  if (seen.has(real)) return;
  seen.add(real);
  const pkg = JSON.parse(readFileSync(real, 'utf8'));
  const dir = path.dirname(real);
  for (const dep of Object.keys(pkg.dependencies ?? {})) visit(dep, dir);
}

for (const name of ['react', 'react-dom', 'preact', 'preact-render-to-string']) {
  visit(name, process.cwd());
}
console.log([...seen].join('\n'));
NODE
)"

node_modules_kb=0
while IFS= read -r pkg_json; do
  [[ -n "$pkg_json" ]] || continue
  pkg_dir="$(dirname "$pkg_json")"
  pkg_kb="$(du -sk "$pkg_dir" | awk '{ print $1 }')"
  node_modules_kb=$((node_modules_kb + pkg_kb))
done <<< "$runtime_pkgs"
node_modules_bytes=$((node_modules_kb * 1024))
node_stack_bytes=$((api_bytes + node_bytes + node_modules_bytes))

echo "==> environment"
echo "go: $(cd "$fixtures" && "$go_bin" version)"
echo "node: $(node --version)"
echo "GOMAXPROCS: $gomaxprocs"
echo "iterations: $iters warmup: $warmup alloc benchtime: $alloc_time"

echo "==> deployable footprint"
echo "pbssr-server:      $pbssr_bytes bytes ($(mb_value "$pbssr_bytes") MB)"
echo "go-api:            $api_bytes bytes ($(mb_value "$api_bytes") MB)"
echo "node executable:   $node_bytes bytes ($(mb_value "$node_bytes") MB)"
echo "node_modules deps: $node_modules_bytes bytes ($(mb_value "$node_modules_bytes") MB)"
echo "pbssr single:      $pbssr_bytes bytes ($(mb_value "$pbssr_bytes") MB)"
echo "go-api + node:     $node_stack_bytes bytes ($(mb_value "$node_stack_bytes") MB)"

echo "==> Go allocations (go test -benchmem)"
(
  cd "$fixtures"
  PBSSR_REQUIRE_FIXTURES=1 "$go_bin" test -run '^$' -bench '^BenchmarkNodeVsGojaAllocs' -benchmem -benchtime="$alloc_time" -count=1 .
) | tee "$out_dir/allocations.txt"

echo "==> latency, HTML parity, and RSS"
"$out_dir/bin/bench-client" \
  -pbssr-bin "$out_dir/bin/pbssr-server" \
  -api-bin "$out_dir/bin/go-api" \
  -node-bin "$node_bin" \
  -sidecar-script "$fixtures/bench-node-sidecar.mjs" \
  -fixtures-dir "$fixtures" \
  -iterations "$iters" \
  -warmup "$warmup" \
  -out "$out_dir/results.json" \
  -pbssr-bytes "$pbssr_bytes" \
  -api-bytes "$api_bytes" \
  -node-bytes "$node_bytes" \
  -node-modules-bytes "$node_modules_bytes" \
  | tee "$out_dir/summary.txt"

echo "==> saved outputs under $out_dir"
echo "    summary.txt allocations.txt results.json"
