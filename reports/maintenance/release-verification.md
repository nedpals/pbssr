# PBSSR release verification

> **Historical provenance:** Issue, pull-request, Actions, and consumer-app
> references in this report come from the original private development monorepo.
> They are not publicly accessible from this repository, and consumer checks do
> not run in the PBSSR checkout.

Evidence for #140. The 2026-12-19 independent verification pass against `master`
(`235e7617`, including PRs #262, #266, #267, #268, #269, #270, #271, and #273)
is recorded first, followed by the earlier 2026-12-16 PR #259 report and the
historical 2026-12-15 records.

## 2026-12-19 independent verification pass (`235e7617`)

Executed locally on `master` (`235e76175e3f70b92dcfe47cb98eaf2cd3817915`) after
PRs #262, #266, #267, #268, #269, #270, #271, and #273.

### Environment and tool versions (`235e7617`)

- **OS / arch:** macOS arm64 (`darwin/arm64`)
- **Revision:** `235e76175e3f70b92dcfe47cb98eaf2cd3817915` (`235e7617`)
- **Go:** `go1.26.7` host toolchain (`GOTOOLCHAIN=go1.27.5` used for `govulncheck@v1.1.4`)
- **Node:** `v24.18.0`
- **pnpm:** `10.18.1` host (`pbssr/` and `pbssr/examples/*` use `pnpm@11.9.0` via `packageManager`)
- **Browser:** Chromium `153.0.8010.12` (Playwright)

### 1. Core verification script and starters

| Scope | Command | Result |
| --- | --- | --- |
| Core & examples (`pbssr/`) | `./scripts/check.sh` | Passed (exit 0, 2m55s). `go vet ./...` and `go test -race ./...` passed across core (12 packages), `nodejs`, `pocketbase`, `examples/vanilla`, `examples/extensions`, and `examples/email-delivery`; provider mail SDK leak check passed; `pnpm typecheck`, `tsc -p examples/extensions/js/tsconfig.json --noEmit`, `pnpm run build`, and `pnpm test` (**10 test files, 160/160 tests**) passed; `examples/ssr-fixtures`, `examples/react-vite`, and `examples/routing` builds, `PBSSR_REQUIRE_FIXTURES=1 go test -race ./...`, and `pbssr-check` checks all passed. |
| TanStack Router (`pbssr/examples/tanstack-router/`) | `(cd web && pnpm install --frozen-lockfile && pnpm run build) && PBSSR_REQUIRE_FIXTURES=1 go test -race -count=1 ./...` | Passed (`ok github.com/nedpals/playground/pbssr/examples/tanstack-router` in 2.166s). |
| PocketBase React (`pbssr/examples/pocketbase-react/`) | `(cd web && pnpm install --frozen-lockfile && pnpm run build) && PBSSR_REQUIRE_FIXTURES=1 go test -race -count=1 ./...` | Passed (`ok github.com/nedpals/playground/pbssr/examples/pocketbase-react` in 2.394s). |

### 2. Packaging, tarball, Go module ZIP, and CGO-free builds

| Scope | Command | Result |
| --- | --- | --- |
| npm pack smoke (`pbssr/`) | `./scripts/verify-pack.sh` | Passed (`PASS: verify-pack.sh succeeded`; Vite `8.4.4` consumer build, `pbssr-check` `PASS: Goja rendered HTTP 200 (223 bytes, 0.8ms)`, `examples/email-delivery` `ok` in 0.396s). |
| Go module ZIP (`pbssr/`) | `./scripts/verify-go-module-zip.sh` | Passed (`Verified runtime/shims/third_party/web-streams-polyfill/polyfill.js` and `LICENSE`). |
| CGO-free builds | `CGO_ENABLED=0 go build ./...` in `pbssr/`, `pbssr/pocketbase/`, `pbssr/nodejs/`, `pbssr/examples/react-vite/`, and `pbssr/examples/pocketbase-react/` | Passed (exit 0 in all five modules). |

### 3. Timed fuzzing (all 10 targets)

`./scripts/fuzz.sh 3s` in `pbssr/` passed across **10/10** targets (**247,362** total executions):

| Package | Target | Executions | Duration |
| --- | --- | --- | --- |
| `.` | `FuzzLoadBuildManifestRawJSON` | 35,804 | 3.458s |
| `.` | `FuzzLoadSSRManifestPaths` | 31,489 | 3.362s |
| `.` | `FuzzSiteMountPaths` | 35,302 | 3.861s |
| `.` | `FuzzCopyPageHeaders` | 36,683 | 3.419s |
| `.` | `FuzzCacheKeyAndPartition` | 31,449 | 3.440s |
| `./fetch` | `FuzzNormalizeFetchURL` | 1,457 | 4.482s |
| `./fetch` | `FuzzExtractHeadersAndBody` | 4,989 | 4.334s |
| `./runtime` | `FuzzURLResolution` | 39,316 | 3.443s |
| `./runtime` | `FuzzParseAndStringifyJSON` | 21,476 | 4.327s |
| `./runtime` | `FuzzNativeArgConversion` | 9,397 | 3.369s |

### 4. Pinned WPT and Node-vs-Goja differential suites

| Suite | Command | Result |
| --- | --- | --- |
| Runtime WPT & differential (`pbssr/`) | `go test -race -count=1 -v ./runtime -run '^(TestWebPlatform\|TestDifferentialNodeVsGojaWebCompatibility)$'` | Passed (`ok` in 4.228s). `TestWebPlatform`: **1,548** cases executed, **1,546** passed, **2** pinned expected failures (`streams_writable_general`: 1, `abort_event`: 1), **0** skipped. `TestDifferentialNodeVsGojaWebCompatibility`: passed (0.11s). |
| Fetch WPT & differential (`pbssr/`) | `go test -race -count=1 -v ./fetch -run '^(TestFetchWebAPIContracts\|TestDifferentialNodeVsGojaFetchWebCompatibility)$'` | Passed (`ok` in 3.212s). `TestFetchWebAPIContracts`: **335** cases executed, **297** passed, **38** pinned expected failures (`headers_errors`: 3, `headers_basic`: 10, `request_init_002`: 1, `request_init_contenttype`: 1, `request_disturbed`: 3, `response_init_002`: 1, `response_init_contenttype`: 1, `response_static_error`: 1, `response_static_json`: 4, `response_static_redirect`: 5, `response_consume_stream`: 7, `fetch_body_formdata`: 1), **0** skipped. `TestDifferentialNodeVsGojaFetchWebCompatibility`: passed (0.10s). |
| Combined WPT + local contracts | Sum of `runtime` + `fetch` | **1,883** cases executed, **1,843** passed, **40** pinned expected failures, **0** skipped. Expected failures are pinned in [runtime/testdata/wpt/README.md](../../runtime/testdata/wpt/README.md) and are not counted as passes. |
| AsyncContext differential (`pbssr/`) | `go test -race -count=1 -v ./asynccontext -run '^TestDifferentialNodeVsGojaContract$'` | Passed (`ok` in 1.610s; test 0.07s). |
| Node modules differential (`pbssr/nodejs/`) | `go test -race -count=1 -v . -run '^TestDifferentialNodeVsGojaNodeModulesCompatibility$'` | Passed (`ok` in 1.437s; test 0.03s). |

### 5. Real Goja + Chromium browser E2E suites

| Suite | Command | Result |
| --- | --- | --- |
| Document & Svelte/Solid fixtures (`pbssr/examples/ssr-fixtures/`) | `PBSSR_REQUIRE_FIXTURES=1 PBSSR_VERIFY_BROWSER=1 go test -count=1 -v -run '^(TestDocumentBrowser\|TestSvelteSolidBrowser)$' .` | Passed (`ok` in 5.777s) in Chromium `153.0.8010.12`: 4 `TestDocumentBrowser` cases (buffered/streamed x empty-root/outlet) and 5 `TestSvelteSolidBrowser` cases (`svelte` `/` & `/async`; `solid` `/`, `/async`, & `/stream`). |
| React + Vite example (`pbssr/examples/react-vite/`) | `make e2e` (`cd web && pnpm run build && node e2e/ssr.mjs && node e2e/dev.mjs`) | Passed. `e2e/ssr.mjs` (4/4): `[1/4]` Progressive enhancement (JS disabled), `[2/4]` Stateful hydration (JS enabled), `[3/4]` Bare SPA shell & cache headers, `[4/4]` Private server artifacts blocked. `e2e/dev.mjs`: dev SSR assets, shell, and browser hydration. |
| Routing example (`pbssr/examples/routing/`) | `make e2e` (`cd web && pnpm run build && node e2e/ssr.mjs`) | Passed. `e2e/ssr.mjs` (3/3): `[1/3]` SSR route content, titles, and 404 status (JS disabled), `[2/3]` Hydration, client navigation, and back navigation, `[3/3]` Private server artifacts blocked. |
| TanStack Router example (`pbssr/examples/tanstack-router/`) | `pnpm --dir web e2e` (`node ../e2e/ssr.mjs`) | Passed: Goja full-document SSR and built CSS with JS disabled; official Query hydration, filtered data, and post-commit storage; client navigation updates data and document metadata; metadata-only mount and cached shell mount with API access blocked. |
| WebDavao hydration (`webdavao-site/server/`) | `WEBDAVAO_VERIFY_BROWSER=1 PBSSR_REQUIRE_FIXTURES=1 go test -race -count=1 -v -run '^TestGojaBrowserHydration$' .` | Passed (`ok webdavaosite/server` in 4.188s; `TestGojaBrowserHydration` 2.65s). |

### 6. Consumer builds and integration suites

| Consumer | Command | Result |
| --- | --- | --- |
| WebDavao web (`webdavao-site/web/`) | `pnpm install --frozen-lockfile && pnpm typecheck && pnpm build` | Passed. |
| WebDavao server (`webdavao-site/server/`) | `PBSSR_REQUIRE_FIXTURES=1 go test -race -count=1 ./...` | Passed (`ok webdavaosite/server` in 36.506s). |
| Place App web (`place-app/web/`) | `pnpm install --frozen-lockfile && pnpm typecheck && pnpm test && pnpm build` | Passed (**66 test files, 513/513 tests**). |
| Place App server (`place-app/server/`) | `PBSSR_REQUIRE_FIXTURES=1 go test -race -count=1 -run '^(TestAuthenticatedSSRAndCrossUserIsolation\|TestSSRBundleSmoke\|TestSSREndToEnd\|TestSSRSubrequestGuardInStaticHandler\|TestProductionEmailPreviewExcluded\|TestMailStartupValidation\|TestOTPMail\|TestAuthAlertMail\|TestInvitePublicAndUnlistedDetails\|TestInviteCardShowsLittle\|TestInvitePreviewDocStripsPrivateContent\|TestReaderVisibilityRouteAPI\|TestAllowPlaceSSRFetch\|TestStaticServing\|TestSSRUnavailablePageUsesBuiltFallback)$' . && go test -race -count=1 ./author ./migrations` | Passed (`ok placeapp/server` in 181.624s; `ok placeapp/server/author` in 1.669s; `ok placeapp/server/migrations` in 3.947s). |

### 7. Vite 5-8 compatibility matrix

Executed in isolated temporary directories in `/tmp` (copied from `pbssr/` without `node_modules` or `dist-js`, installing frozen lockfile deps then `pnpm add --save-dev "vite@<major>"`, followed by `pnpm run typecheck && pnpm run build && pnpm test`) so `pnpm-lock.yaml` was never mutated:

| Vite major | Resolved version | `typecheck` & `build` | `pnpm test` |
| --- | --- | --- | --- |
| Vite 5 | `5.4.21` | Passed | Passed (**10 files, 160/160 tests**) |
| Vite 6 | `6.4.6` | Passed | Passed (**10 files, 160/160 tests**) |
| Vite 7 | `7.3.8` | Passed | Passed (**10 files, 160/160 tests**) |
| Vite 8 | `8.4.4` | Passed | Passed (**10 files, 160/160 tests**) |

### 8. Security and dependency scans

`govulncheck@v1.1.4` was run via `GOTOOLCHAIN=go1.27.5 GOWORK=off GOFLAGS=-mod=readonly go run golang.org/x/vuln/cmd/govulncheck@v1.1.4 ./...` across all **13** Go modules (post-Goja Tinyobject upgrade #271 and new `pocketbase-react` module #268):

| Module(s) | Exit status | Findings |
| --- | --- | --- |
| `pbssr`, `pbssr/pocketbase`, `pbssr/nodejs` | 0 in each | None |
| `place-app/server`, `webdavao-site/server` | 0 in each | None |
| `pbssr/examples/{vanilla,extensions,email-delivery,ssr-fixtures,react-vite,routing,tanstack-router,pocketbase-react}` | 0 in each | None |

Node (`pnpm audit`):

| Package | `pnpm audit --prod --json` | `pnpm audit --json` |
| --- | --- | --- |
| `pbssr/` | Exit 0, **0** advisories | Exit 0, **0** advisories |
| `webdavao-site/web/` | Exit 0, **0** advisories | Exit 0, **0** advisories |
| `place-app/web/` | **2** advisories (metadata: **1** critical `vite` [GHSA-p4f5-76q4-ffq7], **1** moderate `semver` [GHSA-rfgr-cjwv-66j6]) | **25** advisories (metadata: **3** critical, **11** high, **13** moderate, **0** low, **0** info) |

---

## 2026-12-16 PR #259 verification report (PR-reported)

Reported in PR #259 (`0a50a804`,
based on PR #258 at `cc69132d`,
which was based on `4fdce2d1`). The authored report lists `4fdce2d1` as its
recorded master base while exercising the #258 fuzz/deployment additions and
#259's `pbssr/js/vite.ts` `writeBundle()` fix for Vite 8 Rolldown error
propagation. These are PR-reported local checks, not reruns performed on this
branch's head.

### Environment and tool versions (PR #259 report)

- **OS / arch:** macOS arm64 (`darwin/arm64`)
- **Recorded base / merged PRs:** base `4fdce2d1`, #258 (`cc69132d`), #259 (`0a50a804`)
- **Go:** `go1.26.7` host toolchain; `go1.27.0` selected via `GOTOOLCHAIN=auto` in
  `pbssr/` (`GOTOOLCHAIN=go1.27.5` used for `govulncheck`)
- **Node:** `v24.18.0`
- **pnpm:** `10.18.1` (`pbssr/` declares `packageManager: pnpm@11.9.0`; this run
  used host pnpm `10.18.1`, not declared `11.9.0`)
- **Browser:** Chromium `153.0.8010.12` (Playwright)

### 1. Core verification script and TanStack Router example

| Scope | Command | Result |
| --- | --- | --- |
| Core & examples (`pbssr/`) | `./scripts/check.sh` | Passed (exit 0). `go vet ./...` and `go test -race ./...` passed across `.`, `nodejs`, `pocketbase`, `examples/vanilla`, `examples/extensions`, and `examples/email-delivery`; provider mail SDK leak check passed; `pnpm typecheck`, `tsc -p examples/extensions/js/tsconfig.json --noEmit`, `pnpm run build`, and `pnpm test` (**9 test files, 144/144 tests**) passed; `examples/ssr-fixtures`, `examples/react-vite`, and `examples/routing` builds, `PBSSR_REQUIRE_FIXTURES=1 go test -race ./...`, and `pbssr-check` checks all passed. |
| TanStack Router (`pbssr/examples/tanstack-router/`) | `(cd web && pnpm install --frozen-lockfile && pnpm run build) && PBSSR_REQUIRE_FIXTURES=1 go test -race -count=1 ./...` | Passed (`web` built in 738ms; `pbssr/examples/tanstack-router` Go race suite `ok` in 2.245s). |

### 2. Packaging, tarball, Go module ZIP, and CGO-free builds

| Scope | Command | Result |
| --- | --- | --- |
| npm pack smoke (`pbssr/`) | `./scripts/verify-pack.sh` | Passed (`PASS: verify-pack.sh succeeded`). |
| Go module ZIP (`pbssr/`) | `./scripts/verify-go-module-zip.sh` | Passed in the nested monorepo layout (verified `runtime/shims/third_party/web-streams-polyfill/polyfill.js` and `LICENSE`). Standalone-root ZIP handling was fixed separately under #260. |
| CGO-free builds | `CGO_ENABLED=0 go build ./...` in `pbssr/`, `pbssr/pocketbase/`, and `pbssr/nodejs/` | Passed (exit 0 in all three modules). |

### 3. Pinned WPT and Node-vs-Goja differential suites

| Suite | Command | Result |
| --- | --- | --- |
| Runtime WPT & differential (`pbssr/`) | `go test -race -count=1 -v ./runtime -run '^(TestWebPlatform\|TestDifferentialNodeVsGojaWebCompatibility)$'` | Passed (`ok` in 4.192s). `TestWebPlatform`: **1,548** cases executed, **1,546** passed, **2** pinned expected failures (`streams_writable_general`: 1, `abort_event`: 1), **0** skipped. `TestDifferentialNodeVsGojaWebCompatibility`: passed. |
| Fetch WPT & differential (`pbssr/`) | `go test -race -count=1 -v ./fetch -run '^(TestFetchWebAPIContracts\|TestDifferentialNodeVsGojaFetchWebCompatibility)$'` | Passed (`ok` in 3.592s). `TestFetchWebAPIContracts`: **335** cases executed, **297** passed, **38** pinned expected failures (`headers_errors`: 3, `headers_basic`: 10, `request_init_002`: 1, `request_init_contenttype`: 1, `request_disturbed`: 3, `response_init_002`: 1, `response_init_contenttype`: 1, `response_static_error`: 1, `response_static_json`: 4, `response_static_redirect`: 5, `response_consume_stream`: 7, `fetch_body_formdata`: 1), **0** skipped. `TestDifferentialNodeVsGojaFetchWebCompatibility`: passed. |
| Combined WPT + local contracts | Sum of `runtime` + `fetch` | **1,883** cases executed, **1,843** passed, **40** pinned expected failures, **0** skipped. Expected failures are pinned in [runtime/testdata/wpt/README.md](../../runtime/testdata/wpt/README.md) and are not counted as passes. |
| AsyncContext differential (`pbssr/`) | `go test -race -count=1 -v ./asynccontext -run '^TestDifferentialNodeVsGojaContract$'` | Passed (`ok` in 1.585s). |
| Node modules differential (`pbssr/nodejs/`) | `go test -race -count=1 -v . -run '^TestDifferentialNodeVsGojaNodeModulesCompatibility$'` | Passed (`ok` in 1.793s). |

### 4. Browser / Chromium hydration verification

| Suite | Command | Result |
| --- | --- | --- |
| Document & Svelte/Solid fixtures (`pbssr/examples/ssr-fixtures/`) | `PBSSR_REQUIRE_FIXTURES=1 PBSSR_VERIFY_BROWSER=1 go test -count=1 -v -run '^(TestDocumentBrowser\|TestSvelteSolidBrowser)$' .` | Passed (`ok` in 5.869s) in Chromium `153.0.8010.12`: 4 `TestDocumentBrowser` cases (buffered/streamed x empty-root/outlet) and 5 `TestSvelteSolidBrowser` cases (`svelte` `/` & `/async`; `solid` `/`, `/async`, & `/stream`). |
| WebDavao hydration (`webdavao-site/server/`) | `WEBDAVAO_VERIFY_BROWSER=1 PBSSR_REQUIRE_FIXTURES=1 go test -race -count=1 -v -run '^TestGojaBrowserHydration$' .` | Passed (`ok` in 3.777s). |

### 5. Consumer builds and integration suites

| Consumer | Command | Result |
| --- | --- | --- |
| WebDavao web (`webdavao-site/web/`) | `pnpm install --frozen-lockfile && pnpm typecheck && pnpm build` | Passed. |
| WebDavao server (`webdavao-site/server/`) | `PBSSR_REQUIRE_FIXTURES=1 go test -race -count=1 ./...` | Passed (`ok webdavaosite/server` in 34.369s). |
| Place App web (`place-app/web/`) | `pnpm install --frozen-lockfile && pnpm typecheck && pnpm test && pnpm build` | Passed. |
| Place App server (`place-app/server/`) | `PBSSR_REQUIRE_FIXTURES=1 go test -race -count=1 -run '^(TestAuthenticatedSSRAndCrossUserIsolation\|TestSSRBundleSmoke\|TestSSREndToEnd\|TestSSRSubrequestGuardInStaticHandler\|TestProductionEmailPreviewExcluded\|TestMailStartupValidation\|TestOTPMail\|TestAuthAlertMail\|TestInvitePublicAndUnlistedDetails\|TestInviteCardShowsLittle\|TestInvitePreviewDocStripsPrivateContent\|TestReaderVisibilityRouteAPI\|TestAllowPlaceSSRFetch\|TestStaticServing\|TestSSRUnavailablePageUsesBuiltFallback)$' . && go test -race -count=1 ./author ./migrations` | Passed (`ok placeapp/server` in 167.680s; `ok placeapp/server/author` in 1.765s; `ok placeapp/server/migrations` in 4.096s). |

### 6. Vite 5-8 compatibility matrix

Executed in isolated temporary directories outside the repository (copied from `pbssr/` without `node_modules`, installing frozen lockfile deps then `pnpm add --save-dev "vite@<major>"`, followed by `pnpm run typecheck && pnpm run build && pnpm test`) so `pnpm-lock.yaml` was never mutated:

| Vite major | Resolved version | `typecheck` & `build` | `pnpm test` |
| --- | --- | --- | --- |
| Vite 5 | `5.4.21` | Passed | Passed (**9 files, 144/144 tests**) |
| Vite 6 | `6.4.6` | Passed | Passed (**9 files, 144/144 tests**) |
| Vite 7 | `7.3.8` | Passed | Passed (**9 files, 144/144 tests**) |
| Vite 8 | `8.4.3` | Passed | Passed (**9 files, 144/144 tests**) after gating `pbssr/js/vite.ts` publication on `writeBundle()` for Rolldown error propagation (#259) |

### 7. Security and dependency scans

`govulncheck@v1.1.4` was run with `GOTOOLCHAIN=go1.27.5 GOWORK=off GOFLAGS=-mod=readonly` (`Go: go1.27.5`, DB updated `2026-12-11 21:51:05 +0000 UTC`). (`govulncheck@v1.11.0` failed to load packages on `go1.27.5` stdlib `math/rand/v2/rand.go:213:18: generic method requires go1.27 or later`, so `v1.1.4` was used.)

| Module(s) | Exit status | Findings |
| --- | --- | --- |
| `pbssr`, `pbssr/pocketbase`, `pbssr/nodejs` | 0 in each | None |
| `place-app/server`, `webdavao-site/server` | 0 in each | None |
| `pbssr/examples/{vanilla,extensions,email-delivery,ssr-fixtures,react-vite,routing,tanstack-router}` | 0 in each | None |

Node (`pnpm audit`):

| Package | `pnpm audit --prod --json` | `pnpm audit --json` |
| --- | --- | --- |
| `pbssr/` | Exit 0, **0** advisories | Exit 0, **0** advisories |
| `webdavao-site/web/` | Exit 0, **0** advisories | Exit 0, **0** advisories |
| `place-app/web/` | **1** moderate advisory (`1253088`, `semver`, [GHSA-rfgr-cjwv-66j6](https://github.com/advisories/GHSA-rfgr-cjwv-66j6)) | **24** advisories (metadata: **2** critical, **11** high, **13** moderate, **0** low, **0** info) |

### 8. Timed fuzzing and B4 deployment checks (#258)

Reported in PR #258 (`cc69132d`, `pbssr/fuzz-and-deployment-gates`) on macOS arm64. This covers local Go integration tests, not live container or staging reverse-proxy checks:

| Scope | Command | Result |
| --- | --- | --- |
| All 10 Go fuzz targets (`pbssr/`) | `./scripts/fuzz.sh 3s` | Passed across **10/10** targets (**172,600** total executions), including `FuzzLoadSSRManifestPaths` (11,615 execs) and `FuzzNativeArgConversion` (4,329 execs), with `fuzz.sh` failing hard if any target matches zero fuzz tests. |
| B4 deployment checks (`pbssr/`) | `go vet ./... && go test -race -count=1 . ./runtime` | Passed, covering `TestDeploymentReverseProxyAndForwardedHeaderHardening`, `TestDeploymentSubpathStripPrefixAndPreviewContainment`, and `TestDeploymentNodeFreeNoCGOSingleBinary` (`CGO_ENABLED=0` + `PATH=""`). |

---

## Historical 2026-12-15 verification records

The sections below preserve earlier dated evidence, remediation history, and
cross-compilation/sustained-load checks from 2026-12-15. Later counts in the
2026-12-16 report supersede only the corresponding newer counts; they do not
erase the historical remediation trail.

### Web compatibility expansion (2026-12-15, branch `pbssr/wpt-fuzz-coverage`, base `d0481f24`)

Local evidence collected on 2026-12-15 on macOS arm64 with Go 1.27.5
(`GOTOOLCHAIN=go1.27.5`), Node 24.18.0, and pnpm 11.9.0.

The pinned WPT snapshot (`wpt@5cd8e3fa`), expected/executed/passed counts,
per-suite expected-failure baseline, intentional exclusions, and differential
scope boundaries are published in
[runtime/testdata/wpt/README.md](../../runtime/testdata/wpt/README.md).

- **Pinned WPT expansion:** 1,883 cases executed (1,830 pinned upstream WPT +
  53 local contracts), 1,843 passed, 40 pinned expected failures, 0 skipped.
  `pbssr/runtime` executes 1,548 (1,546 passed, 2 expected failures), including
  all 896 rows of upstream `urltestdata.json` and expanded URL/URLSearchParams,
  Abort, and Streams suites. `pbssr/fetch` executes 335 (297 passed, 38 expected
  failures), adding pinned upstream Headers/Request/Response/Fetch suites.
- **Differential Node-vs-Goja:** `pbssr/testdata/webcompat-contract.cjs` and
  `pbssr/nodejs/testdata/node-compat-contract.cjs` passed against Node 24.18.0.
- **JS-native properties:** `pnpm test` passed 104 tests in 5 files (superseded
  by 144 tests in 9 files on 2026-12-16).
- **Local race suites:** `GOTOOLCHAIN=go1.27.5 go test -race -count=1 ./...`
  passed across core, `nodejs`, and `pocketbase`; `pnpm typecheck` passed.

### Earlier compatibility, properties, and 6-target fuzzing (2026-12-15, base `20028feb`, #209)

Collected on macOS arm64 with Go 1.27.4, Node 24.18.0, and pnpm 11.9.0:

```sh
GOTOOLCHAIN=go1.27.4 ./scripts/check.sh
GOTOOLCHAIN=go1.27.4 go test -race -count=1 -v . ./runtime ./fetch -run '^(TestWebPlatform|TestFetchWebAPIContracts|Fuzz.*)$'
./scripts/fuzz.sh 3s
go test -race ./runtime -run '^TestSustainedRuntimeResources$' -count=5 -v
```

- Executed 160 Web API cases (107 upstream WPT + 53 local contracts), 0 skipped,
  0 expected failures (superseded by the expanded 1,883-case WPT suite above).
- `check.sh` passed on retry (a concurrent local run had timed out in
  `TestBundleExactLimit`); Vitest passed 99 tests across 4 files (superseded by
  144 tests across 9 files).
- Six three-second fuzz targets passed with two workers each (109,632 total
  executions; superseded by 9 targets on `e4c4f71d` and 10 targets in #258):
  `FuzzLoadBuildManifestRawJSON` (47,835), `FuzzCacheKeyAndPartition` (12,837),
  `FuzzNormalizeFetchURL` (15,806), `FuzzExtractHeadersAndBody` (14,842),
  `FuzzURLResolution` (5,790), `FuzzParseAndStringifyJSON` (12,522).

### Resource behavior (2026-12-15, base `20028feb`)

`go test -race ./runtime -run '^TestSustainedRuntimeResources$' -count=5 -v`
passed five race runs. Each run exercised 208 renders and nine published
revisions per mode, including eight cancellations with a native worker held
across publication, verifying disposal of all 208 fresh VMs and nine pooled VMs,
empty timer/async queues, and VM ownership via `testing/synctest`. See the
[performance baseline](../performance/runtime-baseline.md) for post-GC heap
samples. Longer concurrent load, retained-heap trends across many reloads, and
consumer memory behavior remain open.

### CGO-free cross-compilation and embedded smoke test (2026-12-15, base `20028feb`)

```sh
for module in . nodejs pocketbase examples/vanilla examples/extensions; do
  (cd "$module" && CGO_ENABLED=0 go build ./...)
done
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build ./...
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build ./...
```

All five macOS arm64 builds and both core cross-builds passed. The CGO-free
vanilla binary ran from a temporary directory with `PATH` restricted to that
directory (no Node executable): `GET /` returned 200 with Goja-rendered HTML,
embedded CSS returned 200, and the SSR entry path returned 404.

### Historical Go and npm vulnerability remediation (2026-12-15, bases `20028feb`, `e4c4f71d`, `563cdd99`)

- Initial `govulncheck@v1.1.4` on Go 1.27.4 reported six advisory IDs
  ([GO-2026-7037](https://pkg.go.dev/vuln/GO-2026-7037),
  [GO-2026-7038](https://pkg.go.dev/vuln/GO-2026-7038),
  [GO-2026-7039](https://pkg.go.dev/vuln/GO-2026-7039),
  [GO-2026-7049](https://pkg.go.dev/vuln/GO-2026-7049),
  [GO-2026-7051](https://pkg.go.dev/vuln/GO-2026-7051),
  [GO-2026-7052](https://pkg.go.dev/vuln/GO-2026-7052)), resolved by Go 1.27.5
  and upgrading `golang.org/x/net` from `v0.62.0` to `v0.64.0` across all 11
  updated module graphs in #218
  (`e4c4f71d`), after which `govulncheck@v1.1.4` on Go 1.27.5 exited 0 with zero
  findings (including `-test` on `examples/ssr-fixtures`). `CGO_ENABLED=0 go
  build ./...` passed across all 11 modules on both Go 1.27.0 and Go 1.27.5.
- Baseline `563cdd99` `pnpm audit --json` reported 2 critical (`tinypool@1.1.1`:
  [GHSA-5gmw-xhrv-c9v3](https://github.com/advisories/GHSA-5gmw-xhrv-c9v3),
  [GHSA-85c8-ppgw-ccpr](https://github.com/advisories/GHSA-85c8-ppgw-ccpr)) and
  3 moderate (`vitest@3.2.7` / `@vitest/mocker@3.2.7`:
  [GHSA-82fw-gwwq-j7x9](https://github.com/advisories/GHSA-82fw-gwwq-j7x9),
  [GHSA-qxg6-89mg-rqv8](https://github.com/advisories/GHSA-qxg6-89mg-rqv8)) dev
  records, remediated by upgrading `js-test` to Vitest 4.1.12 (removing
  `tinypool`). Production audits exited 0 on Vite 5.4.21, 6.4.6, 7.3.8, and
  8.4.4; full audit on Vite 5.4.21 reported 1 high, 7 moderate, and 1 low dev
  records (8 on `vite@5.4.21`, 1 on `esbuild@0.21.5`; Vite upstream provides
  security updates for 6.4+).

### Platform cross-vet and 9-target fuzzing (2026-12-15, base `e4c4f71d`, #218)

On macOS arm64: `go vet ./...` and `go test -race -count=1 ./...` passed across
all 12 core packages; `CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go vet ./...` and
`go test -count=1 -exec /usr/bin/true ./...` cross-compiled all 12 core test
binaries (native Windows execution still requires a Windows runner); and
`./scripts/fuzz.sh 3s` passed across 9 targets (273,987 executions; superseded
by 10 targets in #258).

## Remaining release gates

### Go module ZIP preflight

From `pbssr/`, run against the committed release candidate:

```sh
GOTOOLCHAIN=go1.27.5 ./scripts/verify-go-module-zip.sh HEAD
```

The check archives the chosen Git revision and verifies that both the embedded
`web-streams-polyfill` distribution and its upstream license ship byte-for-byte
in the core module ZIP (Go module ZIPs omit directories named `vendor`;
[Go Modules Reference](https://go.dev/ref/mod#zip-files)).

### Open gates and maintainer sign-off

- **Not executed in the 2026-12-16 pass:** Hosted cross-platform CI jobs (Linux,
  native Windows, hosted macOS; GitHub Actions runs remain blocked on
  billing/spending limits, as also seen on master run
  49485807900
  with 14 jobs and 0 executed steps), scheduled 30s fuzz runs, live
  container/staging reverse-proxy smoke, and full `place-app` Playwright E2E.
- **Maintainer sign-off:** Security model approval and reporting/supported-versions
  policy (#148), public
  contract stability policy (#247),
  final claims audit (#141),
  and standalone repository extraction and clean external install verification
  (#142) remain open.
