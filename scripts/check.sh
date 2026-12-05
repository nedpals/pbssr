#!/usr/bin/env bash
set -euo pipefail

pbssr_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"

for module in . nodejs pocketbase examples/vanilla; do
  (
    cd "$pbssr_root/$module"
    go vet ./...
    go test -race ./...
  )
done

(
  cd "$pbssr_root/web"
  pnpm install --frozen-lockfile
  pnpm run typecheck
  pnpm run build
  pnpm test
)
(
  cd "$pbssr_root/vite-plugin"
  pnpm install --frozen-lockfile
  pnpm run typecheck
  pnpm run build
  pnpm test
)
(
  cd "$pbssr_root/examples/ssr-fixtures"
  pnpm install --frozen-lockfile
  pnpm run build
  PBSSR_REQUIRE_FIXTURES=1 go test -race ./...
)
