.PHONY: install dev dev-native build test check

install:
	pnpm --dir ../.. install --frozen-lockfile
	pnpm --dir ../.. build
	pnpm --dir web install --frozen-lockfile

dev:
	@trap 'kill 0' INT TERM EXIT; \
	go run . serve --dev --http=127.0.0.1:8090 --dir ./pb_data & \
	cd web && PBSSR_DEV_MODE=node pnpm dev

dev-native:
	@trap 'kill 0' INT TERM EXIT; \
	go run . serve --dev --http=127.0.0.1:8090 --dir ./pb_data & \
	cd web && PBSSR_DEV_MODE=native pnpm dev

build:
	cd web && pnpm run typecheck && pnpm run build
	$(MAKE) check
	CGO_ENABLED=0 go build -o pocketbase-react .

test:
	PBSSR_REQUIRE_FIXTURES=1 go test -race -count=1 ./...

check:
	go run ../../cmd/pbssr-check -dir ./web/dist -target ssr -fixture ./fixtures.json
	go run ../../cmd/pbssr-check -dir ./web/dist -target ssr -fixture ./fixtures.json -url http://127.0.0.1/posts/one-binary-pocketbase
	go run ../../cmd/pbssr-check -dir ./web/dist -target ssr -fixture ./fixtures.json -url http://127.0.0.1/posts/does-not-exist -status 404
