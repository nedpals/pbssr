# PBSSR release verification

Evidence for [#140](https://github.com/nedpals/playground/issues/140), collected
locally on 2026-12-15 from the verification branch based on master at
`20028feb` ([#209](https://github.com/nedpals/playground/pull/209)). The test
environment was macOS arm64 with Go 1.27.4, Node 24.18.0 and pnpm 11.9.0.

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
  selected URL data rows matched the pinned revision.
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
`GO-2026-7052` at module level for the same `x/net` version. The audit
covered the root Go module. Optional modules and applications still need
their own dependency scans.

`pnpm audit --prod` exited 0 with zero findings. `pnpm audit --json` exited 1
with two critical Tinypool records and three moderate Vitest or
`@vitest/mocker` records across four unique advisory IDs. These findings
remain open for dependency updates and re-verification.
[Tinypool advisory 1](https://github.com/advisories/GHSA-5gmw-xhrv-c9v3)
[Tinypool advisory 2](https://github.com/advisories/GHSA-85c8-ppgw-ccpr)
[Vitest advisory 1](https://github.com/advisories/GHSA-82fw-gwwq-j7x9)
[Vitest advisory 2](https://github.com/advisories/GHSA-qxg6-89mg-rqv8)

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
