# Contributing to pbssr

Bug fixes, Web Platform API improvements, framework fixtures, and documentation updates are welcome.

## Prerequisites

- Go 1.27+
- Node.js 24+
- pnpm 11.9.0

## Workspace layout

The Go runtime and the npm package live side by side under `pbssr/`:

- `pbssr/`: core Go runtime (`pbssr`), `cmd/pbssr-check`, and the root `pbssr` npm package (`js/`, `js-test/`).
- `pbssr/pocketbase/`: separate Go sub-module for PocketBase integration.
- `pbssr/nodejs/`: separate Go sub-module wrapping `goja_nodejs`.
- `pbssr/examples/vanilla/`: zero-bundler Go + JS starter app.
- `pbssr/examples/routing/`: two-page React + Vite app with shared route definitions, per-route data, 404 status, and client navigation.
- `pbssr/examples/ssr-fixtures/`: bundled React 19, Preact, Vue 3, Svelte 5 (sync and async), and Solid 1 (sync, async, and streaming) integration tests.
- `pbssr/examples/email-delivery/`: pinned external module with offline stdlib MIME, `go-mail`, PocketBase, and Resend delivery examples.

Keep the core `pbssr` Go module free of PocketBase, `goja_nodejs`, provider mail SDKs, and CGO dependencies. Optional integrations belong in their own sub-modules, external examples, or npm subpaths.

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
cd pbssr/examples/email-delivery && go vet ./... && go test -race ./...
cd pbssr && pnpm install --frozen-lockfile && pnpm run typecheck && pnpm run build && pnpm test
cd pbssr/examples/ssr-fixtures && pnpm install --frozen-lockfile && pnpm run build && PBSSR_REQUIRE_FIXTURES=1 go test -race ./...
```

From the repository root, run the document browser fixture with the TanStack
example's Playwright installation. It opens buffered and streamed Goja responses
in Chromium over loopback.

```sh
pnpm --dir pbssr install --frozen-lockfile
pnpm --dir pbssr/examples/tanstack-router/web install --frozen-lockfile
pnpm --dir pbssr/examples/tanstack-router/web exec playwright install chromium
cd pbssr/examples/ssr-fixtures
pnpm install --frozen-lockfile && pnpm run build
PBSSR_REQUIRE_FIXTURES=1 PBSSR_VERIFY_BROWSER=1 go test -race -run '^TestDocumentBrowser$' -v
```

The Svelte 5 sync/async and Solid 1 sync/async/streaming browser fixture checks
hydration, head and CSS markers, CSP nonces, and interactions in Chromium. It uses
the fixture package's Playwright dependency and runs separately from the default
fixture test suite.

```sh
cd pbssr/examples/ssr-fixtures
pnpm install --frozen-lockfile && pnpm run build
pnpm exec playwright install chromium
PBSSR_REQUIRE_FIXTURES=1 PBSSR_VERIFY_BROWSER=1 go test -race -run '^TestSvelteSolidBrowser$' -v
```

## Guidelines

The [testing guide](docs/testing.md) covers Go `httptest` patterns, the optional SSR, Fetch, email, and runtime test helpers, Vitest, `pbssr-check`, security checks, and contributor CI checks.

1. Test JS shims and Vite build changes in real Goja in addition to Node or JSDOM. `pbssr/js-test/vite.test.ts` runs `go run ./cmd/pbssr-check -dir <dist>` to catch Goja ES2020 and runtime regressions.
2. Run Go tests with `-race`. Pooled VM reuse, parallel `fetch()` subrequests, and `ResponseCache` invalidation are concurrent paths.
3. Preserve security defaults: keep `AllowJSCredentials` off by default, keep dial-time address filtering in the default outbound transport, and never forward host `SubrequestHeaders` cross-origin.
4. Use conventional commit messages (`feat(pbssr): ...`, `fix(pocketbase): ...`, `docs(pbssr): ...`) in focused, atomic commits.
5. Update [DOCS.md](DOCS.md), [README.md](README.md), or [COMPATIBILITY.md](COMPATIBILITY.md) when public options or runtime guarantees change.

## Release and standalone distribution

Before extracting `pbssr` into its own repository, module and package targets are:

- Go core module: `github.com/nedpals/pbssr` (including `cmd/pbssr-check`)
- Go PocketBase adapter: `github.com/nedpals/pbssr/pocketbase`
- Go Node compatibility adapter: `github.com/nedpals/pbssr/nodejs`
- npm package: `pbssr`

These targets are verified available and are pending explicit repository creation and publish.

### Validation commands

Run the full workspace suite and the clean tarball consumer check before tagging a release:

```sh
./pbssr/scripts/check.sh
./pbssr/scripts/verify-pack.sh
```

`check.sh` runs `go vet` and `go test -race` across all Go modules (including the pinned `examples/email-delivery` recipes), builds and tests the `pbssr` npm package, and runs `examples/ssr-fixtures` with `PBSSR_REQUIRE_FIXTURES=1`. `verify-pack.sh` packs the npm tarball, verifies no Go or source/test files leaked into it, compiles and tests the pinned email delivery examples, installs the tarball into a temporary external consumer project, and runs `tsc`, `vite build`, and `pbssr-check`.

### Coordinated v0.1.0 release checklist

1. Switch Go module and import paths from `github.com/nedpals/playground/pbssr` to `github.com/nedpals/pbssr` (and sub-modules).
2. Remove local Go `replace` directives and npm `file:` dependencies, replacing them with the published `v0.1.0` versions.
3. Run `./pbssr/scripts/check.sh` and `./pbssr/scripts/verify-pack.sh` after the path updates.
4. Tag `v0.1.0`, `pocketbase/v0.1.0`, and `nodejs/v0.1.0` in Go, and publish `pbssr@0.1.0` to npm.

## License

By contributing, you agree that your contributions will be licensed under the [MIT License](LICENSE).
