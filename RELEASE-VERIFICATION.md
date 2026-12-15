# PBSSR release verification

Evidence for [#140](https://github.com/nedpals/playground/issues/140), collected
locally on 2026-12-15 from the verification branch based on master at
`20028feb` ([#209](https://github.com/nedpals/playground/pull/209)). The test
environment was macOS arm64 with Go 1.27.4, Node 24.18.0 and pnpm 11.9.0.

## Web compatibility expansion (branch `pbssr/wpt-fuzz-coverage`)

Local evidence collected on 2026-12-15 from `pbssr-wpt-fuzz-coverage` based on
master `d0481f24`, on macOS arm64 with Go 1.27.5 (`GOTOOLCHAIN=go1.27.5`), Node
24.18.0, and the repository's pnpm 11.9.0 package-manager setup.

The pinned WPT snapshot (`wpt@5cd8e3fa`), expected/executed/passed counts,
per-suite expected-failure baseline, intentional exclusions, and differential
scope boundaries are published in
[runtime/testdata/wpt/README.md](runtime/testdata/wpt/README.md).

- **Pinned WPT expansion:** 1,883 cases executed (1,830 pinned upstream WPT +
  53 local contracts), 1,843 passed, 40 pinned expected failures, 0 skipped.
  `pbssr/runtime` executes 1,548 (1,546 passed, 2 expected failures), including
  all 896 rows of upstream `urltestdata.json` and expanded URL/URLSearchParams,
  Abort, and Streams suites. `pbssr/fetch` executes 335 (297 passed, 38 expected
  failures), adding pinned upstream Headers/Request/Response/Fetch suites.
  Exact expected counts remain enforced by the runners; expected failures are
  pinned by test name/status and are not counted as passes.
- **Differential Node-vs-Goja:** a shared contract
  (`pbssr/testdata/webcompat-contract.cjs`) compares normalized URL,
  URLSearchParams, encoding, Abort, Streams, Headers, Request, and Response
  outputs plus 64 seeded URL/search-parameter and 64 seeded Headers property
  sequences against Node 24.18.0. A second contract
  (`pbssr/nodejs/testdata/node-compat-contract.cjs`) compares the declared
  optional Buffer/`util.format`/`node:url` subset. All differential tests
  passed with Node present; they still execute the Goja half when Node is
  absent and skip only the Node comparison.
- **JS-native properties:** `js-test/web-compat.test.ts` passed as part of
  `pnpm test`: 104 tests in 5 files, including deterministic shared-contract
  checks and seeded properties for 256 URL/URLSearchParams cases, 128 Headers
  operation sequences, and 128 Request/Response clone bodies.
- **Local race suites:** from `pbssr/`,
  `GOTOOLCHAIN=go1.27.5 go test -race -count=1 ./...` passed across all 12
  core packages; `cd nodejs && GOTOOLCHAIN=go1.27.5 go test -race -count=1
  ./...` passed; `cd pocketbase && GOTOOLCHAIN=go1.27.5 go test -race -count=1
  ./...` passed. `pnpm typecheck` passed.
- **Commands used:**
  ```sh
  GOTOOLCHAIN=go1.27.5 go test -race -count=1 -v ./runtime -run '^(TestWebPlatform|TestDifferentialNodeVsGojaWebCompatibility)$'
  GOTOOLCHAIN=go1.27.5 go test -race -count=1 -v ./fetch -run '^(TestFetchWebAPIContracts|TestDifferentialNodeVsGojaFetchWebCompatibility)$'
  (cd nodejs && GOTOOLCHAIN=go1.27.5 go test -race -count=1 -v . -run '^TestDifferentialNodeVsGojaNodeModulesCompatibility$')
  GOTOOLCHAIN=go1.27.5 go test -race -count=1 ./...
  (cd nodejs && GOTOOLCHAIN=go1.27.5 go test -race -count=1 ./...)
  (cd pocketbase && GOTOOLCHAIN=go1.27.5 go test -race -count=1 ./...)
  pnpm test
  pnpm typecheck
  ```

This is scoped compatibility evidence, not a universal Web/Node compliance
claim. Hosted CI, scheduled fuzz runs, external clean installation, both
consumer release matrices, and the remaining #140 gates are unchanged by this
branch.

## Compatibility and properties

From `pbssr/`:

```sh
GOTOOLCHAIN=go1.27.4 ./scripts/check.sh
GOTOOLCHAIN=go1.27.4 go test -race -count=1 -v . ./runtime ./fetch -run '^(TestWebPlatform|TestFetchWebAPIContracts|Fuzz.*)$'
./scripts/fuzz.sh 3s
go test -race ./runtime -run '^TestSustainedRuntimeResources$' -count=5 -v
```

- The [Web API suites](runtime/testdata/wpt/README.md) executed and passed 160
  cases, including 107 pinned upstream WPT cases and 53 local PBSSR contracts.
  There were zero skips or expected failures. The vendored JavaScript and
  selected URL data rows matched the pinned revision. (Superseded by the
  expanded 1,883-case WPT run in the section above.)
- `check.sh` passed on retry with Go vet and the race detector across the five
  listed modules, plus required built SSR fixtures and React/Vite fixture and
  compile checks. A concurrent local run had timed out in the existing
  `TestBundleExactLimit` test. Vitest passed 99 tests across four files. The bootstrap test exercises 256
  deterministic cases through the actual serializer and checks the DOM
  attributes and parsed JSON. The Go seed corpora run as part of
  `go test -race ./...` in `check.sh`.
- All six three-second Go fuzz runs passed with two workers each, for 109,632 executions. The duration argument to
  `scripts/fuzz.sh` can be increased for a longer manual run.

| Target | Executions |
| --- | ---: |
| `FuzzLoadBuildManifestRawJSON` | 47,835 |
| `FuzzCacheKeyAndPartition` | 12,837 |
| `FuzzNormalizeFetchURL` | 15,806 |
| `FuzzExtractHeadersAndBody` | 14,842 |
| `FuzzURLResolution` | 5,790 |
| `FuzzParseAndStringifyJSON` | 12,522 |

## Resource behavior

The sustained test passed five race runs. Each run exercised 208 renders and
nine published revisions per mode, including eight cancellations with a
native worker held across publication. Each repetition disposed all 208 fresh
VMs and all nine pooled VMs. It checked the async worker and callback counts,
empty timer and async queues at run end, and VM ownership after every batch
and at shutdown. The test uses Go's `testing/synctest` to wait for quiescence
inside the test bubble. The [performance baseline](PERFORMANCE-BASELINE.md)
contains post-GC process heap samples for repeated renders. Longer concurrent
load, retained-heap trends across many reloads and consumer memory behavior
remain open.

## CGO-free builds and embedded smoke test

```sh
for module in . nodejs pocketbase examples/vanilla examples/extensions; do
  (cd "$module" && CGO_ENABLED=0 go build ./...)
done
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build ./...
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build ./...
```

All five macOS arm64 builds and both core cross-builds passed.
The CGO-free vanilla executable ran in production mode from a temporary
directory, with `PATH` set to that directory and no Node executable available.
`GET /` returned 200 with the expected Goja-rendered message, the embedded CSS
returned 200, and the SSR entry path returned 404.

## Dependency scans

From the root `pbssr` Go module, `go run golang.org/x/vuln/cmd/govulncheck@v1.1.4 ./...`
on Go 1.27.4 reported six unique advisory IDs at symbol level. All six
included standard-library results that list Go 1.27.5 as the fix. Two IDs
also listed the selected `golang.org/x/net` v0.62.0 and point to v0.64.0 as the
module fix. The scanner returned status 3.

| Component | Advisory IDs |
| --- | --- |
| Go 1.27.4 standard library | [GO-2026-7037](https://pkg.go.dev/vuln/GO-2026-7037), [GO-2026-7038](https://pkg.go.dev/vuln/GO-2026-7038), [GO-2026-7039](https://pkg.go.dev/vuln/GO-2026-7039), [GO-2026-7049](https://pkg.go.dev/vuln/GO-2026-7049), [GO-2026-7051](https://pkg.go.dev/vuln/GO-2026-7051), [GO-2026-7052](https://pkg.go.dev/vuln/GO-2026-7052) |
| `golang.org/x/net` v0.62.0 | [GO-2026-7051](https://pkg.go.dev/vuln/GO-2026-7051), [GO-2026-7052](https://pkg.go.dev/vuln/GO-2026-7052) |

A repeat of the scan using Go 1.27.5 and `-show=verbose` reported zero
standard-library findings, `GO-2026-7051` at symbol level and
`GO-2026-7052` at module level for the same `x/net` version.

On 2026-12-15, the dependency update based on `e4c4f71d` (#218)
selected `golang.org/x/net` v0.64.0 in all 11 updated module graphs.
The Go advisory records list v0.64.0 as the module fix for both IDs.
[GO-2026-7051](https://pkg.go.dev/vuln/GO-2026-7051)
[GO-2026-7052](https://pkg.go.dev/vuln/GO-2026-7052)

`go list -mod=readonly -m all` also confirmed `x/crypto` v0.60.0,
`x/mod` v0.42.0, `x/sync` v0.25.0, `x/sys` v0.50.0, `x/text` v0.44.0
and `x/tools` v0.52.0 in each selected graph. Graph membership includes
transitive modules outside the packages loaded by the scanner.
`go mod tidy -diff` and `go mod verify` passed in all 11 modules.

The follow-up used `govulncheck` v1.1.4 on Go 1.27.5, macOS arm64 and
the public Go vulnerability database. Install the pinned scanner once,
then run it from each module directory in source mode.

```sh
export GOTOOLCHAIN=go1.27.5 GOWORK=off
scan_bin="$(mktemp -d)"
GOBIN="$scan_bin" go install golang.org/x/vuln/cmd/govulncheck@v1.1.4
GOFLAGS=-mod=readonly "$scan_bin/govulncheck" -show=verbose ./...
```

| Scanned modules | Exit status | Findings |
| --- | --- | --- |
| PBSSR core, Node, PocketBase | 0 in each | None |
| Place App server, WebDavao server | 0 in each | None |
| Email delivery, extensions, React/Vite, SSR fixtures, TanStack Router, vanilla | 0 in each | None |

The SSR fixtures module also exited 0 with no findings when scanned with
`-test` to include its test packages. The other rows cover the default
source scan without test packages.

The `go 1.27.0` directives still declare the minimum compiler version.
Go 1.27.5 supplies the patched standard library for this release verification.
`CGO_ENABLED=0 go build ./...` passed for all 11 modules on both Go 1.27.0
and Go 1.27.5.

PBSSR npm audits were repeated on 2026-12-15 with pnpm 11.9.0 after frozen
installs of the `563cdd99` baseline and the remediated workspace lockfile.

| Command from `pbssr/` | Baseline | Remediated |
| --- | --- | --- |
| `pnpm audit --prod --json` | Exit 0, zero findings | Exit 0, zero findings |
| `pnpm audit --json` | Exit 1, 2 critical and 3 moderate records | Exit 0, zero findings |

The five baseline development records corresponded to four advisories.

| Registry record(s) | Locked package | Severity | Advisory |
| --- | --- | --- | --- |
| 1241260 | `tinypool@1.1.1` | Critical | [GHSA-5gmw-xhrv-c9v3](https://github.com/advisories/GHSA-5gmw-xhrv-c9v3) |
| 1241261 | `tinypool@1.1.1` | Critical | [GHSA-85c8-ppgw-ccpr](https://github.com/advisories/GHSA-85c8-ppgw-ccpr) |
| 1193683, 1193684 | `vitest@3.2.7`, `@vitest/mocker@3.2.7` | Moderate | [GHSA-82fw-gwwq-j7x9](https://github.com/advisories/GHSA-82fw-gwwq-j7x9) |
| 1242767 | `@vitest/mocker@3.2.7` | Moderate | [GHSA-qxg6-89mg-rqv8](https://github.com/advisories/GHSA-qxg6-89mg-rqv8) |

The private test workspace locks Vitest and `@vitest/mocker` at 4.1.12, which
includes both Vitest fixes. The updated lockfile has no Tinypool dependency.
The runner uses Vite 6.4.6 as its host and the plugin tests load the root
project's Vite. [Vitest 4.1.12 release](https://github.com/vitest-dev/vitest/releases/tag/v4.1.12)

Production audits returned exit 0 with zero findings in all four compatibility
installs. Full audits were also clean on Vite 6.4.6, 7.3.8, and 8.4.4.
The Vite 5.4.21 install returned exit 1 from the full audit with 1 high,
7 moderate, and 1 low development record, eight on `vite@5.4.21` and one on
`esbuild@0.21.5`. The Vite project currently provides security updates for
Vite 6.4 and newer supported lines.
[Vite release support](https://vite.dev/releases#supported-versions)

## Platform and fuzz checks

The PBSSR workflow retains the Linux Go race suite and Vite 5–8 matrix. Its
native core jobs run vet and the full core Go suite on macOS with the race
detector and on Windows with CGO disabled. The filesystem tests run on both
platforms. The legacy root lifetime test skips on Windows because an open
root prevents renaming the directory it holds.

The PBSSR fuzz workflow runs the expanded nine-target script for three seconds
per target on pull requests. Weekly and manual runs use 30 seconds per target
once the workflow is on the default branch.
The bootstrap encoding property test remains part of the JavaScript suites.

Local verification on macOS arm64 from the branch based on
`e4c4f71d` ([#218](https://github.com/nedpals/playground/pull/218)):

| Command from `pbssr/` | Result |
| --- | --- |
| `go vet ./...` and `go test -race -count=1 ./...` | Vet and the race suite passed across all 12 core packages on macOS. |
| `CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go vet ./...` | Cross-target vet passed for Windows amd64. |
| `CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go test -count=1 -exec /usr/bin/true ./...` | All 12 core test binaries cross-compiled. The command substitutes `true` for test execution. Native Windows test results require a Windows runner. |
| `./scripts/fuzz.sh 3s` | All nine targets passed with two workers per target and 273,987 total executions. |

## Remaining release gates

### Go module ZIP preflight

From `pbssr/`, run the manual check against the committed release candidate:

```sh
GOTOOLCHAIN=go1.27.5 ./scripts/verify-go-module-zip.sh HEAD
```

The check archives the chosen Git revision and uses the pinned Go module ZIP
builder to verify that both the embedded `web-streams-polyfill` distribution and
its upstream license ship byte-for-byte in the core module ZIP. Go module ZIPs
omit directories named `vendor`. [Go Modules Reference](https://go.dev/ref/mod#zip-files)

### External verification

- Run the hosted Linux and Vite 5–8 matrix, native Windows and hosted macOS filesystem
  jobs, and browser hydration checks. The [master run after #209](https://github.com/nedpals/playground/actions/runs/49485807900)
  had 14 jobs and zero executed steps. Record results for the native platform
  jobs and the pull request, scheduled, and manual fuzz runs once hosted runners
  execute them.
- Verify the mandatory built-bundle, real-Goja consumer workflows under
  [Place App #138](https://github.com/nedpals/playground/issues/138) and
  [WebDavao #139](https://github.com/nedpals/playground/issues/139). Include
  clean consumer installation under [#142](https://github.com/nedpals/playground/issues/142)
  and the full policy traceability evidence under [#148](https://github.com/nedpals/playground/issues/148).
