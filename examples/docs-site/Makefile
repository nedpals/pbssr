.PHONY: install build export test verify clean

BASE_URL ?= https://example.com/pbssr/
OUT_DIR ?= out

define resolve_base_path
node -e "const u = new URL(process.argv[1]); const p = u.pathname; console.log(p.endsWith('/') ? p : p + '/');" "$(BASE_URL)"
endef

install:
	pnpm --dir ../.. install --frozen-lockfile
	pnpm --dir ../.. build
	pnpm --dir web install --frozen-lockfile

build:
	@base_path=$$($(resolve_base_path)); \
	cd web && PBSSR_BASE_PATH="$$base_path" pnpm run typecheck && PBSSR_BASE_PATH="$$base_path" pnpm run build
	go build -o docs-site .

export:
	./docs-site -dist ./web/dist -out ./$(OUT_DIR) -base-url "$(BASE_URL)"

test:
	go test -race -count=1 ./...

# Execute phases sequentially inside one recipe so ordering holds even under make -j.
verify:
	$(MAKE) install
	$(MAKE) build
	$(MAKE) export
	$(MAKE) test
	@base_path=$$($(resolve_base_path)); \
	node web/scripts/verify.mjs --dir ./$(OUT_DIR) --prefix "$$base_path" --docs ./web/src/content/docs.json

clean:
	rm -rf web/dist $(OUT_DIR) docs-site
