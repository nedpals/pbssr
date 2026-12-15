#!/usr/bin/env bash
set -euo pipefail

pbssr_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"

for module in . nodejs pocketbase examples/vanilla examples/extensions; do
  (
    cd "$pbssr_root/$module"
    go vet ./...
    go test -race ./...
  )
done

(
  cd "$pbssr_root"
  pnpm install --frozen-lockfile
  pnpm run typecheck
  pnpm exec tsc -p examples/extensions/js/tsconfig.json --noEmit
  pnpm run build
  pnpm test
)
(
  cd "$pbssr_root/examples/ssr-fixtures"
  pnpm install --frozen-lockfile
  pnpm run build
  PBSSR_REQUIRE_FIXTURES=1 go test -race ./...
)
(
  cd "$pbssr_root/examples/react-vite/web"
  pnpm install --frozen-lockfile
  pnpm run typecheck
  pnpm run build
)
(
  cd "$pbssr_root/examples/react-vite"
  PBSSR_REQUIRE_FIXTURES=1 go test -race ./...
  go run ../../cmd/pbssr-check -dir ./web/dist -fixture ./fixtures.json
  go run ../../cmd/pbssr-check -dir ./web/dist -compile-only
)
