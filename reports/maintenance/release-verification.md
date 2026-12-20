# PBSSR release verification

> **Historical provenance:** Issue, pull-request, Actions, and consumer-app
> references in this report come from the original private development monorepo.
> They are not publicly accessible from this repository, and consumer checks do
> not run in the PBSSR checkout.

Evidence for #140. The 2026-12-20 final candidate verification pass at
`f5f0e9ef` is recorded first, followed by the 2026-12-19 independent verification
pass at `235e7617`, the earlier 2026-12-16 PR #259 report, and the historical
2026-12-15 records.

## 2026-12-20 final candidate verification (`f5f0e9ef`)

Tested source revision:
`f5f0e9ef07c42d13de3662e380e304bfef186fed`
(`bench(pbssr): record matched bootstrap mode benchmark results (#292)`).
This was a clean checkout with no product changes. The report change recording
these results is a documentation-only commit after the test run, so the evidence
below identifies `f5f0e9ef` as the tested source revision. Consumer checks ran in
the original development checkout's `place-app/` and `webdavao-site/` directories;
the PBSSR module and its scripts are documented from the standalone PBSSR
repository root. No hosted GitHub Actions results, Windows execution, remote
staging deployment, publication, or production data were used.

### Environment and tool versions (`f5f0e9ef`)

| Field | Value |
| --- | --- |
| Host | Apple M3, macOS 14.6.1 (Darwin 23.6.0), arm64 |
| Linux environment | OrbStack 2.2.5 / Docker 29.8.2, `arm64`; Debian GNU/Linux 12 (bookworm), kernel `7.2.12-orbstack`; final full check ran uncapped against 8 CPUs with `GOMAXPROCS=4` |
| Go | Host `go1.26.7`; all verification commands selected `go1.27.5` with `GOTOOLCHAIN=go1.27.5` |
| Node / npm / pnpm | Node `v24.18.0`, npm `11.16.0`; pnpm `11.9.0` for PBSSR, consumer workspaces auto-selected their declared pnpm `10.28.0` |
| Redis | Host `8.10.1`; Linux container `7.0.15` |
| Browser | Chromium `153.0.8010.12` (Playwright `1.63.0`) |
| Disk headroom before runs | Approximately 22 GiB available on the macOS data volume |
| Existing caches reused | pnpm store 4.8 GiB, Go module cache 1.6 GiB, Go build cache 2.2 GiB, Playwright browsers 7.7 GiB, npm cache 6.4 GiB |

No GitHub Actions jobs were awaited; hosted quota was reported exhausted.

### 1. Required Redis, Go modules, examples, and repository check

| Scope | Command | Result |
| --- | --- | --- |
| macOS repository check | `PBSSR_REQUIRE_REDIS=1 GOTOOLCHAIN=go1.27.5 ./scripts/check.sh` | Passed (exit 0, 140s). `go vet ./...` and `go test -race ./...` passed for `.`, `nodejs`, `pocketbase`, `cache/redis`, `examples/vanilla`, `examples/extensions`, and `examples/email-delivery`. `cache/redis` ran with `-count=1`. `CGO_ENABLED=0 go build ./...` passed for `.`, `nodejs`, `pocketbase`, and `cache/redis`. Core dependency isolation check passed (no go-mail, Resend, PocketBase, or Redis SDK in core or runtime test helpers). Frozen pnpm install, typecheck, extension TypeScript check, build, and Vitest passed: **12 files, 177/177 tests**. `examples/ssr-fixtures` build and required-fixture race tests passed; `examples/react-vite` build, required-fixture race tests, `pbssr-check` fixture/compile-only checks, and Node-free embedded-binary test passed; `examples/pocketbase-react` build, required-fixture race tests, and `pbssr-check` route/404 checks passed; `examples/routing` build, required-fixture race tests, and `pbssr-check` route/404 checks passed. |
| Required Redis store contract and integration | `(cd cache/redis && PBSSR_REQUIRE_REDIS=1 GOTOOLCHAIN=go1.27.5 go test -race -count=1 -v ./...)` | Passed (exit 0, 2.385s, **0 skipped**). Covered codec/corrupt payloads, script replay generation protection, config validation, multi-replica hit and invalidation, stale-token resurrection race, rolling deployment and namespace isolation, corrupt bytes/outage/shutdown, WebDavao and Place App acceptance, cross-scope invalidation and metadata deletion, purge/epoch deletion, stale tokens with missing metadata, metadata expiry, TTL bounds, corrupt-record recovery without restart, oversized corrupt recovery, concurrent-write preservation, and policy-rejected records bypassing sharing. |
| Uncached macOS Go repeat | `GOTOOLCHAIN=go1.27.5 go test -race -count=1 ./...` in `pbssr`, `nodejs`, `pocketbase`, `cache/redis` (with `PBSSR_REQUIRE_REDIS=1`), `examples/vanilla`, `examples/extensions`, and `examples/email-delivery` | Passed (exits 0, 36s total). All packages passed without reusing Go test cache; `cache/redis` ran with real Redis required. |
| Linux repository check | `PBSSR_REQUIRE_REDIS=1 ./scripts/check.sh` in the isolated Linux container (Debian 12 arm64, Go `1.27.5`, Node `v24.18.0`, pnpm `11.9.0`, Redis `7.0.15`, 8 CPUs, `GOMAXPROCS=4`, `CHOKIDAR_USEPOLLING=1`) | Passed (exit 0, 266s). All 29 Go package result lines passed across core, `nodejs`, `pocketbase`, `cache/redis` with required real Redis, and examples; CGO-free builds, dependency isolation, pnpm typecheck/build/Vitest (**12 files, 177/177 tests**), fixture builds/tests, and `pbssr-check` smoke checks passed. An initial container run without polling failed one native-dev watcher test because a rapid second file write did not emit an inotify change on the OrbStack overlay filesystem; the focused test passed with polling (7s), and the full check passed with polling. A separate earlier 2-CPU-capped concurrent run hit render-capacity timeouts; the standalone rerun passed. Linux Chromium browser tests were not run in the container. |
| Native platform coverage | macOS runs above; Windows not executed on this host | Windows evidence unavailable; no Windows pass claim. |

### 2. Pinned Web Platform Tests and Node-vs-Goja differentials

Commands ran from the PBSSR repository root with `GOTOOLCHAIN=go1.27.5` and
`-race -count=1 -v`; total elapsed for the four suites was 13s.

| Suite | Command | Result |
| --- | --- | --- |
| Runtime WPT and differential | `go test -race -count=1 -v ./runtime -run '^(TestWebPlatform\|TestDifferentialNodeVsGojaWebCompatibility)$'` | Passed. `TestWebPlatform`: **1,548** executed, **1,546** passed, **2** pinned expected failures (`streams_writable_general`: 1, `abort_event`: 1), 0 skipped. Differential passed with Node `v24.18.0`. |
| Fetch WPT and differential | `go test -race -count=1 -v ./fetch -run '^(TestFetchWebAPIContracts\|TestDifferentialNodeVsGojaFetchWebCompatibility)$'` | Passed. `TestFetchWebAPIContracts`: **335** executed, **297** passed, **38** pinned expected failures, 0 skipped. Differential passed with Node `v24.18.0`. |
| Combined WPT and local contracts | Sum of runtime and fetch | **1,883** executed, **1,843** passed, **40** pinned expected failures, **0** skipped. Expected failures remain compatibility gaps, not passes; pinned inventory is in [runtime/testdata/wpt/README.md](../../runtime/testdata/wpt/README.md). |
| AsyncContext differential | `go test -race -count=1 -v ./asynccontext -run '^TestDifferentialNodeVsGojaContract$'` | Passed (`ok`, 0.11s test). |
| Optional Node modules differential | `(cd nodejs && go test -race -count=1 -v . -run '^TestDifferentialNodeVsGojaNodeModulesCompatibility$')` | Passed (`ok`, 0.11s test). |

### 3. Fuzzing and sustained runtime lifecycle

| Scope | Command | Result |
| --- | --- | --- |
| Bounded fuzzing | `./scripts/fuzz.sh 3s` | Passed **10/10** targets, **241,212** total executions in 59s. |
| Longer fuzzing | `./scripts/fuzz.sh 30s` | Passed **10/10** targets, **3,539,300** total executions in 318s. No crash or failing input was reported. |
| Sustained lifecycle and retained resources | `go test -race -count=5 -v ./runtime -run '^TestSustainedRuntimeResources$'` | Passed **5/5** repetitions (`ok` 3.360s). Each repetition exercised **208 renders** and **9 revisions** in fresh and pooled modes; all VMs were disposed (fresh: 208 creations and disposals; pooled: 9 creations and disposals per repetition). |

### 4. Packaging, module ZIP, and dependency isolation

| Scope | Command | Result |
| --- | --- | --- |
| npm tarball and external consumer | `./scripts/verify-pack.sh` | Passed (exit 0, 37.24s). Required `dist/*` files present; no `.go`, `js-test`, `js`, or `src` files leaked. Temporary consumer installed the tarball, passed `tsc --noEmit`, built with Vite `8.4.4`, and `pbssr-check` rendered HTTP 200 (223 bytes, 1.0ms) from Goja. Pinned `email-delivery` examples passed offline (`ok`, 0.478s); core provider SDK leak check passed. |
| Go module ZIP preflight | `./scripts/verify-go-module-zip.sh f5f0e9ef` | Passed (1.53s). Verified `runtime/shims/third_party/web-streams-polyfill/polyfill.js` and `LICENSE` survive module ZIP creation. |
| Dependency isolation | Core dependency list check in `scripts/check.sh` and `scripts/verify-pack.sh` | Passed. Core `pbssr`, `email/emailtest`, and `pbssrtest` do not include provider mail, PocketBase, or Redis SDKs. Standalone clean external Go/npm installation and repository extraction remain #142 work. |

### 5. JavaScript and Vite compatibility matrix

Each major ran in a separate temporary copy outside the repository with
`pnpm install --frozen-lockfile`, `pnpm add --save-dev vite@<major>`,
`pnpm run typecheck`, `pnpm run build`, and `pnpm test`. The working tree was not
modified.

| Vite major | Resolved version | `typecheck` and `build` | `pnpm test` | Elapsed |
| --- | --- | --- | --- | ---: |
| 5 | `5.4.21` | Passed | Passed (**12 files, 177/177 tests**) | 23s |
| 6 | `6.4.6` | Passed | Passed (**12 files, 177/177 tests**) | 17s |
| 7 | `7.3.8` | Passed | Passed (**12 files, 177/177 tests**) | 20s |
| 8 | `8.4.4` | Passed | Passed (**12 files, 177/177 tests**) | 17s |

### 6. Real Goja fixtures and Chromium browser checks

| Suite | Command | Result |
| --- | --- | --- |
| Document and Svelte/Solid fixtures | `(cd examples/ssr-fixtures && PBSSR_REQUIRE_FIXTURES=1 PBSSR_VERIFY_BROWSER=1 go test -race -count=1 -v -run '^(TestDocumentBrowser\|TestSvelteSolidBrowser)$' .)` | Passed (`ok`, 5.903s) in Chromium `153.0.8010.12`: 4 document cases (buffered/streamed x empty-root/outlet) and 5 Svelte/Solid cases (`svelte` `/` and `/async`; `solid` `/`, `/async`, and `/stream`). |
| React/Vite example | `(cd examples/react-vite/web && pnpm run build && pnpm run e2e && pnpm run e2e:dev)` | Passed (part of the 41s batch covering document, React/Vite, routing, and TanStack browser checks). SSR script passed 4/4 checks (JS disabled, hydration, shell/cache headers, private artifact blocking); dev script passed dev SSR assets, shell, and browser hydration. |
| Routing example | `(cd examples/routing/web && pnpm run build && pnpm run e2e)` | Passed: SSR content/title/404 without JS, hydration and client/back navigation, private artifact blocking. |
| TanStack Router example | `(cd examples/tanstack-router/web && pnpm install --frozen-lockfile && pnpm run build && pnpm run e2e)` and `(cd examples/tanstack-router && PBSSR_REQUIRE_FIXTURES=1 go test -race -count=1 ./...)` | Passed: Goja full-document SSR and built CSS with JS disabled, Query hydration/storage, client navigation and metadata, metadata-only/cached shell with API blocked; Go race suite passed (`ok`, 2.187s). |
| WebDavao browser hydration | Consumer command below | Passed in `TestGojaBrowserHydration` (3.15s). |

### 7. Consumer applications (development-checkout consumers)

| Consumer | Command | Result |
| --- | --- | --- |
| WebDavao web | `(cd webdavao-site/web && pnpm install --frozen-lockfile && pnpm typecheck && pnpm test && pnpm build)` | Passed (12s total): install, typecheck, Vitest **2 files, 9/9 tests**, client and SSR/email builds. |
| WebDavao server, browser, email | `(cd webdavao-site/server && PBSSR_REQUIRE_FIXTURES=1 WEBDAVAO_VERIFY_BROWSER=1 go test -race -count=1 -v ./...)` | Passed (`ok`, 35.903s; command 38.39s). Included `TestGojaBrowserHydration` (3.15s), `TestGojaEmailStartupValidation`, `TestGojaEmailEndToEndWithFakeResend` (18.07s), email fallback/limits/execution, feeds/calendar, API, cache invalidation, static/private-preview containment, SEO, and SSR tests. |
| Place App web | `(cd place-app/web && pnpm install --frozen-lockfile && pnpm typecheck && pnpm test && pnpm build)` | Passed: install 5s, typecheck 5s, Vitest **66 files, 513/513 tests** (15.79s), build 10.5s. |
| Place App server, email, race | `(cd place-app/server && PBSSR_REQUIRE_FIXTURES=1 go test -race -count=1 -timeout=25m -v ./...)` | Passed (exit 0, 1373s / 22m53s). All **106/106** top-level server tests passed with **0 skipped**, plus the `author` and `migrations` packages (`ok` author 1.701s, migrations 4.451s). Included SSR/static/private-preview containment, fresh-VM checks, authenticated isolation, email startup validation, OTP/auth-alert mail, email preview exclusion, embed/preview privacy, SEO, media/coauthoring, and rate-limit tests. |
| Place App Playwright browser suite | `(cd place-app/web && pnpm e2e)` and serial `pnpm exec playwright test --last-failed --workers=1` | **Failed: 108 passed, 13 failed** in 182s. Serial rerun reproduced the **same 13 failures** in 262s, so they are deterministic on this checkout. Failures were `authors.spec.ts` (1), `map-transition.spec.ts` (1), `path-points.spec.ts` (1), `save-regressions.spec.ts` (1), and `search.spec.ts` (8). Page snapshots and errors point to consumer test helper or selector drift: the search helper checks `isVisible()` once immediately after `page.goto('/create')` and falls back to an `Add stop` button absent on an empty draft; `path-points` expects `Delete stop` only in a menu while the rendered UI has an inline button; `save-regressions` asks for count 0 of a non-exact `Copy link` locator that also matches `Make unlisted & copy link` while the private notice is present; mobile `Preview roads` and the `0.5s` map-transition record were absent. These failures remain an unresolved consumer browser gate, not a PBSSR pass. No Place App product or test files were changed in this pass. |

### 8. Linux container, local container packaging, and reverse-proxy smoke

`PBSSR_REQUIRE_REDIS=1 ./scripts/check.sh` passed inside an isolated
`golang:1.27-bookworm` OrbStack Linux arm64 container (see table above).
No Linux Chromium run was performed; browser checks ran natively on macOS.

Local container images were built from a clean `git archive f5f0e9ef` context
with OrbStack Linux arm64:

| Image | Build command | Digest / size | Build time |
| --- | --- | --- | ---: |
| Place App | `docker build -f place-app/Dockerfile -t pbssr-place-verify .` | `sha256:b36f697d913118bbdbd06fea59eb7508e80786eb61051a15ae049e6014d6be8d`, 70,310,347 bytes | 185s |
| WebDavao | `docker build -f webdavao-site/Dockerfile -t pbssr-webdavao-verify .` | `sha256:912525256a5bdf252defede124ccc8c82368f52aace73413f7d5e7d8ca236411`, 50,793,002 bytes | 99s |

Both images ran with ephemeral `tmpfs` data directories and
`PUBLIC_ORIGIN` set to their isolated proxy URLs. An `nginx:alpine` reverse proxy
on a private Docker network exposed the containers through local ports while
direct container ports stayed available for comparison. No production data,
external deployment, or publication was involved.

- **Health and pages:** Direct and proxied `GET /api/health` and `GET /` returned
  200 for both applications; Place App home contained the RouteTwelve shell and
  WebDavao returned its site HTML.
- **Private artifacts and previews:** Direct and proxied requests for stable
  SSR/email bundles, manifests, source maps, `/.pbssr-generations/`,
  `/server/ssr/.pbssr-generations/` parents, and `/__emails` preview routes
  returned 404 for both applications (52 direct/proxy status checks total, all
  passed). Exact generation entry paths read from each built manifest also
  returned 404 directly and through the proxy (8 checks, all passed).
- **Forwarded-host handling:** Requests with spoofed `Host`,
  `X-Forwarded-Host: attacker.example`, `Forwarded: ...`, and
  `X-Forwarded-Proto: https` did not reflect the attacker value in response
  headers or bodies. This is containment smoke coverage with fixed configured
  origins; it is not a test of a remote TLS terminator, trusted-proxy policy
  configuration, or a deployed staging environment, which remain unverified.

The local images and containers were created for verification only. They are
not release artifacts and were not pushed to any registry.

### 9. Dependency and vulnerability review

`govulncheck@v1.1.4` was built with Go `1.27.5` and run with
`GOTOOLCHAIN=go1.27.5 GOWORK=off GOFLAGS=-mod=readonly` across all **14** Go
modules (62s total): `pbssr`, `pbssr/nodejs`, `pbssr/pocketbase`,
`pbssr/cache/redis`, eight `pbssr/examples/*` modules, `place-app/server`, and
`webdavao-site/server`. All 14 exited 0 with **no vulnerabilities found**. The
local vulnerability database reported last updated `2026-12-16 21:59:06 UTC`.

`pnpm audit --prod --json` and `pnpm audit --json` results:

| Workspace or example | Production audit | Full audit |
| --- | --- | --- |
| `pbssr/` | 0 advisories | 0 advisories |
| `webdavao-site/web/` | 0 advisories | 0 advisories |
| `place-app/web/` | **2 advisories**: critical `vite` `>=8.3.0 <8.3.7` ([GHSA-p4f5-76q4-ffq7](https://github.com/advisories/GHSA-p4f5-76q4-ffq7), via `@tailwindcss/vite > vite`) and moderate `semver` `>=7.0.0 <7.8.6` ([GHSA-rfgr-cjwv-66j6](https://github.com/advisories/GHSA-rfgr-cjwv-66j6), via `react-email > conf > semver`) | **25 advisory records** (pnpm metadata reports 3 critical, 11 high, and 13 moderate counts across dependency paths): `cross-spawn`, `storybook`, `vite`, `sharp`, `undici`, `ws`, `glob`, `minimatch`, and `semver` in development, build, Storybook, ESLint, and jsdom paths |
| `pbssr/examples/ssr-fixtures/` | 0 advisories | 1 low: `@babel/core <=7.29.0` ([GHSA-4x5r-pxfx-6jf8](https://github.com/advisories/GHSA-4x5r-pxfx-6jf8), via `vite-plugin-solid`) |
| Other PBSSR example web workspaces (`react-vite`, `routing`, `tanstack-router`, `pocketbase-react`) | 0 advisories | 0 advisories |

Applicability: the Place App production binary runs PocketBase and PBSSR with
prebuilt assets and no Node process. The Vite advisory concerns a
network-exposed Vite development server; the semver advisory is in the
React Email/configuration dependency path used while building or previewing.
`pnpm audit --prod` still reports both because the workspace classifies the
resolved dependency path as production. The full-audit advisories are in
development and build tooling (ESLint, Storybook, sharp, jsdom/undici,
workbox/glob/minimatch). They are not runtime PBSSR dependencies, but they
remain unresolved for the Place App workspace. This pass changed no product or
dependency versions and makes no public-release claim; dependency disposition
and remediation remain open before publication.

### 10. Performance evidence reviewed (not rerun)

Long benchmarks were not rerun in this pass. The committed reports on the
candidate source were reviewed instead:

- [Matched Goja and Node SSR baseline](../performance/matched-ssr-baseline.md)
  and [post-merge rerun](../performance/matched-ssr-rerun.md) (#278/#291) preserve
  the unchanged baseline at `bb9ba6b6` and the post-#288/#289/#290 rerun at
  `d903c924`. All 90 paired outputs were equivalent. The reports record Node
  faster for uncached 1,000-item rendering, improved `plain` and escaping-heavy
  profiles after #290, a documented `plain-fast` regression after it re-exported
  `plain`, and large Redis response measurements: 489,913-byte shared document
  `ResponseCache` replica hit median 0.8406 ms (`Store.Get` 0.8575 ms, local
  0.001128 ms); the earlier 487,677-byte synthetic document changed from
  961,744 ns to 1,003,090 ns (+4.3%), 82 to 89 allocs/op. These are normal-path
  measurements, not corrupt-recovery or failover benchmarks.
- [Shared bootstrap mode benchmarks](../performance/bootstrap-modes.md) (#292,
  committed in `f5f0e9ef`) record production source `7c021b7e` with harness
  `6f82e232`: all 168 Goja cells and 168 Node cells passed verification and
  matched hashes, with byte-identical responses across legacy, escape-only,
  raw-reuse, and combined modes. React 1,000-item escaping wall p50 fell
  211.052 to 204.966 ms and serialize p50 12.890 to 8.485 ms; plain wall p50
  fell 16.848 to 7.506 ms on ASCII and 37.714 to 25.239 ms on escaping input.
  Combined had the lowest `B/op` in all 14 rows. Limitations include shared-host
  load, synthetic in-process workloads, and Node not reporting allocations.
- [Controlled Unicode escaping profile and native prototype](../performance/unicode-escaping.md)
  (#289/#275) records an experimental test-only prototype with matching
  reference/JS output and 54.6% / 26.0% pooled full-page improvements for
  `ascii-escape` / `unicode-escape` (71% fewer allocation objects); clear-page
  gains were small or noisy. Production keeps the JS helpers. The result
  satisfies the evidence-driven prototype criterion and does not claim a
  production change.
- [Compiled SSR and Go runtime tuning](../performance/compiled-ssr-and-tuning.md)
  (#279) and [release maintenance](releasing.md) record the PGO/GC/soft memory
  guidance and the limits of the synthetic profiles. No numerical performance
  threshold was invented for candidate acceptance.

### 11. Documentation, security, dependency disposition, and open gates

The executed checks support the candidate gap list and the accepted v0.1.0
compatibility scope. They do not establish public-release readiness or a
security certification claim.

- **Documentation, #148, #247, and #141 review:** The reviewed security model,
  traceability structure, compatibility scope, and maintenance policy remain
  the governing contracts. A separate docs-only audit on `f5f0e9ef` (PR #293)
  reconciles stale Redis pending wording and the security traceability/model
  and guide claims; it was open and not merged during this verification, did
  not edit this report, and leaves final sign-off to review. No competing
  guide or security-model edits were made here.
- **Private reporting route:** The GitHub private vulnerability reporting
  endpoint has not been verified for the current development repository or the
  intended standalone repository; #148 records a 404 response. Policy text in
  `SECURITY.md` is not evidence that the route is operational. This remains a
  publication gate in #142 and #148.
- **Standalone distribution (#142):** No extraction, Go module path rewrite,
  coordinated tags, npm publication, clean external Go install, or clean
  external npm install was performed. `verify-pack.sh` and
  `verify-go-module-zip.sh` validate local committed inputs only.
- **Unresolved findings:** Place App Playwright has 13 deterministic browser
  failures; Place App npm audit reports 2 production-path advisories and 25
  full-audit records; `examples/ssr-fixtures` has 1 low full-audit advisory.
  No dependency remediation or consumer test rewrite was applied in this
  pass.
- **Platform and hosted gaps:** Hosted Actions checks were not waited on while
  quota was exhausted. Native Windows execution is unavailable and not
  claimed; Linux Go/JavaScript/fixture checks ran in the OrbStack container
  with the documented watcher-polling caveat, while Linux Chromium browser
  checks were not run. Remote staging, production-like TLS/reverse-proxy
  rollout, and hosted cross-platform evidence remain unavailable.
- **Performance scope:** #278/#291/#289/#292/#279 evidence was reviewed rather
  than rerun. Long benchmarks, Redis failover/replication behavior, and
  production telemetry remain outside the executed scope; the 40 pinned WPT
  expected failures remain accepted compatibility gaps.
- **Candidate status:** PBSSR-native checks, both consumer server/email/frontend
  suites, WebDavao browser checks, Goja/Vite fixture browser checks, local Linux
  verification, dependency scans, and isolated local container smoke are
  recorded above. Candidate sign-off remains open because the Place App
  Playwright suite has 13 failures and the platform, deployment, dependency,
  documentation-review, and #142 publication gates above are unresolved. Issue
  #140 and all issue states were left unchanged.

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

## Historical remaining release gates (2026-12-16)

The 2026-12-20 candidate gates in the section above supersede this historical
list.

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
