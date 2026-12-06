.PHONY: install dev build test check

install:
	cd web && pnpm install

dev:
	@trap 'kill 0' INT TERM EXIT; \
	go run . -dev & \
	cd web && pnpm dev

build:
	cd web && pnpm run typecheck && pnpm run build
	go build -o react-vite .

test:
	PBSSR_REQUIRE_FIXTURES=1 go test -race -count=1 ./...

check:
	go run ../../cmd/pbssr-check -dir ./web/dist -fixture ./fixtures.json
