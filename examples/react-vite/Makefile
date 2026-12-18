.PHONY: install dev dev-native build test check e2e e2e-dev

install:
	pnpm --dir ../.. install --frozen-lockfile
	pnpm --dir ../.. build
	pnpm --dir web install --frozen-lockfile

dev:
	@trap 'kill 0' INT TERM EXIT; \
	go run . -dev & \
	cd web && PBSSR_DEV_MODE=node pnpm dev

dev-native:
	@trap 'kill 0' INT TERM EXIT; \
	go run . -dev & \
	cd web && PBSSR_DEV_MODE=native pnpm dev

build:
	cd web && pnpm run typecheck && pnpm run build
	$(MAKE) check
	CGO_ENABLED=0 go build -o react-vite .

test:
	PBSSR_REQUIRE_FIXTURES=1 go test -race -count=1 ./...

check:
	go run ../../cmd/pbssr-check -dir ./web/dist -target ssr -fixture ./fixtures.json

e2e:
	cd web && pnpm run build
	node e2e/ssr.mjs
	node e2e/dev.mjs

e2e-dev:
	node e2e/dev.mjs
