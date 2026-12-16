.PHONY: install dev build test check e2e

install:
	pnpm --dir ../.. install --frozen-lockfile
	pnpm --dir ../.. build
	pnpm --dir web install --frozen-lockfile

dev:
	@trap 'kill 0' INT TERM EXIT; \
	go run . -dev & \
	pnpm --dir web dev

build:
	pnpm --dir web build
	go build -o tanstack-router .

test:
	PBSSR_REQUIRE_FIXTURES=1 go test -race ./...

check:
	go run ../../cmd/pbssr-check -dir ./web/dist -target ssr -fixture ./fixtures.json

e2e:
	pnpm --dir web exec playwright install chromium
	pnpm --dir web e2e
