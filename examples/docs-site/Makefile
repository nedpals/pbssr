.PHONY: install build serve export test verify clean

BASE_URL ?= https://example.com/pbssr/
ADDR ?= 127.0.0.1:8080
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

serve:
	./docs-site serve -addr "$(ADDR)" -dist ./web/dist -base-url "$(BASE_URL)"

export:
	./docs-site export -dist ./web/dist -out "./$(OUT_DIR)" -base-url "$(BASE_URL)"

test:
	go test -race -count=1 ./...

# Execute phases sequentially inside one recipe so ordering holds even under make -j.
verify:
	$(MAKE) install
	$(MAKE) build
	$(MAKE) test
	$(MAKE) export
	@base_path=$$($(resolve_base_path)); \
	node web/scripts/verify.mjs --bin ./docs-site --dist ./web/dist --dir ./$(OUT_DIR) --base-url "$(BASE_URL)" --prefix "$$base_path" --docs ./web/src/content/docs.json

clean:
	rm -rf web/dist $(OUT_DIR) docs-site
