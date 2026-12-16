.PHONY: install dev build test check e2e

install:
	pnpm --dir ../.. install --frozen-lockfile
	pnpm --dir ../.. build
	pnpm --dir web install --frozen-lockfile

dev:
	@trap 'kill 0' INT TERM EXIT; \
	go run . -dev & \
	cd web && pnpm dev

build:
	cd web && pnpm run typecheck && pnpm run build
	go build -o routing .

test:
	PBSSR_REQUIRE_FIXTURES=1 go test -race -count=1 ./...

check:
	go run ../../cmd/pbssr-check -dir ./web/dist -target ssr -fixture ./fixtures.json
	go run ../../cmd/pbssr-check -dir ./web/dist -target ssr -fixture ./fixtures.json -url http://127.0.0.1/todos/2
	go run ../../cmd/pbssr-check -dir ./web/dist -target ssr -fixture ./fixtures.json -url http://127.0.0.1/todos/999 -status 404

e2e:
	cd web && pnpm run build
	node e2e/ssr.mjs
