#!/usr/bin/env bash
set -euo pipefail

pbssr_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
export GOWORK=off

for module in . nodejs pocketbase cache/redis examples/vanilla examples/extensions examples/email-delivery; do
  "$pbssr_root/scripts/with-workspace.sh" "$module" go vet ./...
  if [[ "$module" == "cache/redis" ]]; then
    "$pbssr_root/scripts/with-workspace.sh" "$module" go test -race -count=1 ./...
  else
    "$pbssr_root/scripts/with-workspace.sh" "$module" go test -race ./...
  fi
done

for module in . nodejs pocketbase cache/redis; do
  CGO_ENABLED=0 "$pbssr_root/scripts/with-workspace.sh" "$module" go build ./...
done

core_deps="$(
  cd "$pbssr_root"
  go list -deps . ./email/emailtest ./pbssrtest
)"
if grep -Eq 'github\.com/(wneessen/go-mail|resend/resend-go|pocketbase/pocketbase|redis/go-redis)' <<< "$core_deps"; then
  echo "ERROR: provider mail, pocketbase, or redis SDK leaked into core pbssr or runtime testing helpers" >&2
  exit 1
fi

(
  cd "$pbssr_root"
  pnpm install --frozen-lockfile
  pnpm run typecheck
  pnpm exec tsc -p examples/extensions/js/tsconfig.json --noEmit
  pnpm run build
  "$pbssr_root/scripts/with-workspace.sh" nodejs bash -c 'cd "$1" && pnpm test' _ "$pbssr_root"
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
  go run ../../cmd/pbssr-check -dir ./web/dist -target ssr -fixture ./fixtures.json
  go run ../../cmd/pbssr-check -dir ./web/dist -target ssr -compile-only
)
(
  cd "$pbssr_root"
  PBSSR_REQUIRE_FIXTURES=1 go test -race -count=1 . -run '^TestDeploymentReactViteNodeFreeNoCGOSingleBinary$'
)
(
  cd "$pbssr_root/examples/pocketbase-react/web"
  pnpm install --frozen-lockfile
  pnpm run typecheck
  pnpm run build
)
(
  cd "$pbssr_root/examples/pocketbase-react"
  PBSSR_REQUIRE_FIXTURES=1 go test -race ./...
  go run ../../cmd/pbssr-check -dir ./web/dist -target ssr -fixture ./fixtures.json
  go run ../../cmd/pbssr-check -dir ./web/dist -target ssr -fixture ./fixtures.json -url http://127.0.0.1/posts/one-binary-pocketbase
  go run ../../cmd/pbssr-check -dir ./web/dist -target ssr -fixture ./fixtures.json -url http://127.0.0.1/posts/does-not-exist -status 404
)
(
  cd "$pbssr_root/examples/routing/web"
  pnpm install --frozen-lockfile
  pnpm run typecheck
  pnpm run build
)
(
  cd "$pbssr_root/examples/routing"
  PBSSR_REQUIRE_FIXTURES=1 go test -race ./...
  go run ../../cmd/pbssr-check -dir ./web/dist -target ssr -fixture ./fixtures.json
  go run ../../cmd/pbssr-check -dir ./web/dist -target ssr -fixture ./fixtures.json -url http://127.0.0.1/todos/2
  go run ../../cmd/pbssr-check -dir ./web/dist -target ssr -fixture ./fixtures.json -url http://127.0.0.1/todos/999 -status 404
)
