# PBSSR release verification

Evidence for [#140](https://github.com/nedpals/playground/issues/140), collected
independently on 2026-12-16 from `pbssr/release-verification-run` at `master`
revision `4fdce2d1` (post-PRs #249–#256).

## Environment and tool versions

- **OS / arch:** macOS arm64 (`darwin/arm64`)
- **Commit:** `4fdce2d1`
- **Go:** `go1.26.7` host toolchain; `go1.27.0` selected via `GOTOOLCHAIN=auto` in
  `pbssr/` (`GOTOOLCHAIN=go1.27.5` used for `govulncheck`)
- **Node:** `v24.18.0`
- **pnpm:** `10.18.1` (`pbssr/` declares `packageManager: pnpm@11.9.0`)
- **Browser:** Chromium `153.0.8010.12` (Playwright)

## 1. Core verification script and TanStack Router example

| Scope | Command | Result |
| --- | --- | --- |
| Core & examples (`pbssr/`) | `./scripts/check.sh` | Passed (exit 0). `go vet ./...` and `go test -race ./...` passed across `.`, `nodejs`, `pocketbase`, `examples/vanilla`, `examples/extensions`, and `examples/email-delivery`; provider mail SDK leak check passed; `pnpm typecheck`, `tsc -p examples/extensions/js/tsconfig.json --noEmit`, `pnpm run build`, and `pnpm test` (**9 test files, 144/144 tests**) passed; `examples/ssr-fixtures`, `examples/react-vite`, and `examples/routing` builds, `PBSSR_REQUIRE_FIXTURES=1 go test -race ./...`, and `pbssr-check` checks all passed. |
| TanStack Router (`pbssr/examples/tanstack-router/`) | `(cd web && pnpm install --frozen-lockfile && pnpm run build) && PBSSR_REQUIRE_FIXTURES=1 go test -race -count=1 ./...` | Passed (`web` built in 738ms; `pbssr/examples/tanstack-router` Go race suite `ok` in 2.245s). |

## 2. Packaging, tarball, Go module ZIP, and CGO-free builds

| Scope | Command | Result |
| --- | --- | --- |
| npm pack smoke (`pbssr/`) | `./scripts/verify-pack.sh` | Passed (`PASS: verify-pack.sh succeeded`). |
| Go module ZIP (`pbssr/`) | `./scripts/verify-go-module-zip.sh` | Passed (verified `runtime/shims/third_party/web-streams-polyfill/polyfill.js` and `LICENSE`). |
| CGO-free builds | `CGO_ENABLED=0 go build ./...` in `pbssr/`, `pbssr/pocketbase/`, and `pbssr/nodejs/` | Passed (exit 0 in all three modules). |

## 3. Pinned WPT and Node-vs-Goja differential suites

| Suite | Command | Result |
| --- | --- | --- |
| Runtime WPT & differential (`pbssr/`) | `go test -race -count=1 -v ./runtime -run '^(TestWebPlatform\|TestDifferentialNodeVsGojaWebCompatibility)$'` | Passed (`ok` in 4.192s). `TestWebPlatform`: **1,548** cases executed, **1,546** passed, **2** pinned expected failures (`streams_writable_general`: 1, `abort_event`: 1), **0** skipped. `TestDifferentialNodeVsGojaWebCompatibility`: passed. |
| Fetch WPT & differential (`pbssr/`) | `go test -race -count=1 -v ./fetch -run '^(TestFetchWebAPIContracts\|TestDifferentialNodeVsGojaFetchWebCompatibility)$'` | Passed (`ok` in 3.592s). `TestFetchWebAPIContracts`: **335** cases executed, **297** passed, **38** pinned expected failures (`headers_errors`: 3, `headers_basic`: 10, `request_init_002`: 1, `request_init_contenttype`: 1, `request_disturbed`: 3, `response_init_002`: 1, `response_init_contenttype`: 1, `response_static_error`: 1, `response_static_json`: 4, `response_static_redirect`: 5, `response_consume_stream`: 7, `fetch_body_formdata`: 1), **0** skipped. `TestDifferentialNodeVsGojaFetchWebCompatibility`: passed. |
| Combined WPT + local contracts | Sum of `runtime` + `fetch` | **1,883** cases executed, **1,843** passed, **40** pinned expected failures, **0** skipped. Expected failures are pinned in [runtime/testdata/wpt/README.md](runtime/testdata/wpt/README.md) and are not counted as passes. |
| AsyncContext differential (`pbssr/`) | `go test -race -count=1 -v ./asynccontext -run '^TestDifferentialNodeVsGojaContract$'` | Passed (`ok` in 1.585s). |
| Node modules differential (`pbssr/nodejs/`) | `go test -race -count=1 -v . -run '^TestDifferentialNodeVsGojaNodeModulesCompatibility$'` | Passed (`ok` in 1.793s). |

## 4. Browser / Chromium hydration verification

| Suite | Command | Result |
| --- | --- | --- |
| Document & Svelte/Solid fixtures (`pbssr/examples/ssr-fixtures/`) | `PBSSR_REQUIRE_FIXTURES=1 PBSSR_VERIFY_BROWSER=1 go test -count=1 -v -run '^(TestDocumentBrowser\|TestSvelteSolidBrowser)$' .` | Passed (`ok` in 5.869s) in Chromium `153.0.8010.12`: 4 `TestDocumentBrowser` cases (buffered/streamed × empty-root/outlet) and 5 `TestSvelteSolidBrowser` cases (`svelte` `/` & `/async`; `solid` `/`, `/async`, & `/stream`). |
| WebDavao hydration (`webdavao-site/server/`) | `WEBDAVAO_VERIFY_BROWSER=1 PBSSR_REQUIRE_FIXTURES=1 go test -race -count=1 -v -run '^TestGojaBrowserHydration$' .` | Passed (`ok` in 3.777s). |

## 5. Consumer builds and integration suites

| Consumer | Command | Result |
| --- | --- | --- |
| WebDavao web (`webdavao-site/web/`) | `pnpm install --frozen-lockfile && pnpm typecheck && pnpm build` | Passed. |
| WebDavao server (`webdavao-site/server/`) | `PBSSR_REQUIRE_FIXTURES=1 go test -race -count=1 ./...` | Passed (`ok webdavaosite/server` in 34.369s). |
| Place App web (`place-app/web/`) | `pnpm install --frozen-lockfile && pnpm typecheck && pnpm test && pnpm build` | Passed. |
| Place App server (`place-app/server/`) | `PBSSR_REQUIRE_FIXTURES=1 go test -race -count=1 -run '^(TestAuthenticatedSSRAndCrossUserIsolation\|TestSSRBundleSmoke\|TestSSREndToEnd\|TestSSRSubrequestGuardInStaticHandler\|TestProductionEmailPreviewExcluded\|TestMailStartupValidation\|TestOTPMail\|TestAuthAlertMail\|TestInvitePublicAndUnlistedDetails\|TestInviteCardShowsLittle\|TestInvitePreviewDocStripsPrivateContent\|TestReaderVisibilityRouteAPI\|TestAllowPlaceSSRFetch\|TestStaticServing\|TestSSRUnavailablePageUsesBuiltFallback)$' . && go test -race -count=1 ./author ./migrations` | Passed (`ok placeapp/server` in 167.680s; `ok placeapp/server/author` in 1.765s; `ok placeapp/server/migrations` in 4.096s). |

## 6. Vite 5–8 compatibility matrix

Executed in isolated temporary directories outside the repository (copied from `pbssr/` without `node_modules`, installing frozen lockfile deps then `pnpm add --save-dev "vite@<major>"`, followed by `pnpm run typecheck && pnpm run build && pnpm test`) so `pnpm-lock.yaml` was never mutated:

| Vite major | Resolved version | `typecheck` & `build` | `pnpm test` |
| --- | --- | --- | --- |
| Vite 5 | `5.4.21` | Passed | Passed (**9 files, 144/144 tests**) |
| Vite 6 | `6.4.6` | Passed | Passed (**9 files, 144/144 tests**) |
| Vite 7 | `7.3.8` | Passed | Passed (**9 files, 144/144 tests**) |
| Vite 8 | `8.4.3` | Passed | Passed (**9 files, 144/144 tests**) after gating `pbssr/js/vite.ts` publication on `writeBundle()` for Rolldown error propagation |

## 7. Security and dependency scans

### Go (`govulncheck`)

`govulncheck@v1.1.4` was run with `GOTOOLCHAIN=go1.27.5 GOWORK=off GOFLAGS=-mod=readonly` (`Go: go1.27.5`, DB updated `2026-12-11 21:51:05 +0000 UTC`). (Note: `govulncheck@v1.11.0` failed to load packages on `go1.27.5` stdlib `math/rand/v2/rand.go:213:18: generic method requires go1.27 or later`, so `v1.1.4` was used.)

| Module(s) | Exit status | Findings |
| --- | --- | --- |
| `pbssr`, `pbssr/pocketbase`, `pbssr/nodejs` | 0 in each | None |
| `place-app/server`, `webdavao-site/server` | 0 in each | None |
| `pbssr/examples/{vanilla,extensions,email-delivery,ssr-fixtures,react-vite,routing,tanstack-router}` | 0 in each | None |

### Node (`pnpm audit`)

| Package | `pnpm audit --prod --json` | `pnpm audit --json` |
| --- | --- | --- |
| `pbssr/` | Exit 0, **0** advisories | Exit 0, **0** advisories |
| `webdavao-site/web/` | Exit 0, **0** advisories | Exit 0, **0** advisories |
| `place-app/web/` | **1** moderate advisory (`1253088`, `semver`, [GHSA-rfgr-cjwv-66j6](https://github.com/advisories/GHSA-rfgr-cjwv-66j6)) | **24** advisories (metadata: **2** critical, **11** high, **13** moderate, **0** low, **0** info) |

## 8. Timed fuzzing and B4 deployment checks (#258)

Verified in companion PR #258 (`pbssr/fuzz-and-deployment-gates`) on macOS arm64:

| Scope | Command | Result |
| --- | --- | --- |
| All 10 Go fuzz targets (`pbssr/`) | `./scripts/fuzz.sh 3s` | Passed across **10/10** targets (**172,600** total executions), including `FuzzLoadSSRManifestPaths` (11,615 execs) and `FuzzNativeArgConversion` (4,329 execs), with `fuzz.sh` failing hard if any target matches zero fuzz tests. |
| B4 deployment checks (`pbssr/`) | `go vet ./... && go test -race -count=1 . ./runtime` | Passed, covering `TestDeploymentReverseProxyAndForwardedHeaderHardening`, `TestDeploymentSubpathStripPrefixAndPreviewContainment`, and `TestDeploymentNodeFreeNoCGOSingleBinary` (`CGO_ENABLED=0` + `PATH=""`). |

## Remaining release gates

- **Not executed in this pass:** Hosted cross-platform CI jobs (Linux, native Windows, hosted macOS — blocked on GitHub Actions billing/spending limits), scheduled 30s fuzz runs, live container/staging reverse-proxy smoke, and full `place-app` Playwright E2E suite.
- **Maintainer sign-off:** Security model approval & reporting/supported-versions policy ([#148](https://github.com/nedpals/playground/issues/148)), public contract stability policy ([#247](https://github.com/nedpals/playground/issues/247)), final claims audit ([#141](https://github.com/nedpals/playground/issues/141)), and standalone repository extraction & clean external install verification ([#142](https://github.com/nedpals/playground/issues/142)) remain open.
