# Contributing to pbssr

Bug fixes, Web Platform API improvements, framework fixtures, and documentation updates are welcome.

## Prerequisites

- Go 1.27+ (required by `pbssr/pocketbase`)
- Node.js 24+
- pnpm 11.9.0

## Workspace layout

The Go runtime and the npm package live side by side under `pbssr/`:

- `pbssr/`: core Go runtime (`pbssr`), `cmd/pbssr-check`, and the root `pbssr` npm package (`js/`, `js-test/`).
- `pbssr/pocketbase/`: separate Go sub-module for PocketBase integration.
- `pbssr/nodejs/`: separate Go sub-module wrapping `goja_nodejs`.
- `pbssr/examples/vanilla/`: zero-bundler Go + JS starter app.
- `pbssr/examples/ssr-fixtures/`: bundled React 19, Preact, and Vue 3 integration tests.

Keep the core `pbssr` Go module free of PocketBase, `goja_nodejs`, and CGO dependencies. Optional integrations belong in their own sub-modules or npm subpaths.

## Running checks

Run the full verification script before opening a pull request:

```sh
./pbssr/scripts/check.sh
```

For faster iteration on a single area:

```sh
cd pbssr && go vet ./... && go test -race ./...
cd pbssr/pocketbase && go vet ./... && go test -race ./...
cd pbssr/nodejs && go vet ./... && go test -race ./...
cd pbssr/examples/vanilla && go vet ./... && go test -race ./...
cd pbssr && pnpm install --frozen-lockfile && pnpm run typecheck && pnpm run build && pnpm test
cd pbssr/examples/ssr-fixtures && pnpm install --frozen-lockfile && pnpm run build && PBSSR_REQUIRE_FIXTURES=1 go test -race ./...
```

## Guidelines

1. Test JS shims and Vite build changes in real Goja, not only Node or JSDOM. `pbssr/js-test/vite.test.ts` runs `go run ./cmd/pbssr-check -dir <dist>` to catch Goja ES2020 and runtime regressions.
2. Run Go tests with `-race`. Pooled VM reuse, parallel `fetch()` subrequests, and `ResponseCache` invalidation are concurrent paths.
3. Preserve security defaults: keep `AllowJSCredentials` off by default, keep SSRF dial filtering on the default outbound transport, and never forward host `SubrequestHeaders` cross-origin.
4. Use conventional commit messages (`feat(pbssr): ...`, `fix(pocketbase): ...`, `docs(pbssr): ...`) in focused, atomic commits.
5. Update [DOCS.md](DOCS.md), [README.md](README.md), or [COMPATIBILITY.md](COMPATIBILITY.md) when public options or runtime guarantees change.

## License

By contributing, you agree that your contributions will be licensed under the [MIT License](LICENSE).
