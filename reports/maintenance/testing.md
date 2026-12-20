# Maintainer testing and release checks

## Testing execution-scoped timers

Timer tests use two layers; scheduler advancement uses the deterministic clock seam, while small real-clock checks only verify production integration:

- **Deterministic scheduler clock (`runtime/timers_clock_test.go`):** An internal test-only seam implements `timerClock` (`now() time.Time` / `newTimer(d time.Duration)`) and drives the single reusable Go deadline timer. There is no public clock API on `runtime.Config` or `VM`. These tests cover positive-delay `setTimeout`, equal-deadline insertion order, delay conversion/clamping, callback arguments, clearing and interval capacity, self-clearing/rescheduling intervals, no catch-up bursts, cumulative `MaxTimerTicks` / `ErrTimerTickLimit`, `MaxPendingTimers` across timer kinds, timer/host-completion multiplexing, init/warmup/validation/reload/shutdown/cancellation cleanup, pooled reuse, `AbortSignal.timeout`, and stream pulls/cancellation.
- **Small real-clock integration (`runtime/timers_test.go`, `fetch/fetch_test.go`, `asynccontext/asynccontext_test.go`, `timers_test.go`):** Short positive delays (a few milliseconds to a couple hundred milliseconds, bounded by context timeouts) verify the production `time.Timer` path, `AbortSignal.timeout(ms)` aborting an in-flight Fetch subrequest, normal Fetch completion discarding the timeout, AsyncLocalStorage propagation across delayed timers/intervals and independent Promise branches, and streamed responses consumed through `renderer.Fetch`/`ServeFetch`. Prefer `errors.Is(err, runtime.ErrTimerTickLimit)` and barrier/channel synchronization over elapsed-time assertions.
- **Benchmarks:** `go test -run '^$' -bench=Timer -benchmem ./runtime` measures the synchronous fast path, zero-delay timers, a 1 ms positive-delay timer, and a `DispatchAsync` host completion. Compare with the root render benchmarks when changing the scheduler fast path.

Timer callbacks must execute only on the owning Goja goroutine. Do not add per-timer goroutines, Node `ref`/`unref` handle APIs, detached JS tasks/`waitUntil`, or a persistent event loop to extension tests.

## Security reviewers

Security checks combine policy unit tests, real-Goja integration tests, race detection, and fuzzing. From the repository root:

```sh
# Core module, optional adapters, and runnable examples:
for module in . nodejs pocketbase cache/redis examples/vanilla examples/extensions examples/email-delivery; do
  (cd "$module" && go vet ./... && go test -race -count=1 ./...)
done

# Fuzz targets with two workers per target (default duration 3s):
./scripts/fuzz.sh 3s

# Full local check including built Vite fixtures and the React/Vite build:
./scripts/check.sh
```

The default `go test -race ./...` suite includes the policy tests and their seeds; `scripts/fuzz.sh` runs the ten fuzz targets (failing if any requested target matches zero fuzz tests):

```text
FuzzLoadBuildManifestRawJSON    FuzzLoadSSRManifestPaths
FuzzSiteMountPaths              FuzzCopyPageHeaders
FuzzCacheKeyAndPartition        FuzzNormalizeFetchURL
FuzzExtractHeadersAndBody       FuzzURLResolution
FuzzParseAndStringifyJSON       FuzzNativeArgConversion
```

Useful test groups when reviewing a change:

- Request privacy, VM choice, cache bypass, and host header precedence: `privacy_test.go`, `security_test.go`, `cache_privacy_test.go`, `origin_test.go`.
- Cache sharing, coalescing, invalidation, revision changes, and stale responses: `cache_test.go`, `cache_revision_test.go`, `cache_state_test.go`.
- Fetch authorization, canonical targets, outbound address checks, and credentials: `fetch/authorization_test.go`, `fetch/outbound_test.go`, `fetch/routes_test.go`, `fetch/budget_test.go`.
- VM ownership, shutdown, retirement, async context, timers, and cancellation: `runtime/shutdown_test.go`, `runtime/retirement_test.go`, `runtime/async_test.go`, `runtime/asynccontext_test.go`, `runtime/timers_test.go`, `runtime/timers_clock_test.go`, `runtime/timers_bench_test.go`, `fetch/fetch_test.go` (`AbortSignal.timeout` races), `asynccontext/asynccontext_test.go`, and `timers_test.go` (stream timers/cancellation).
- Response headers, static containment, fallback, and redaction: `response_headers_test.go`, `client_root_test.go`, `effective_config_test.go`, `pocketbase/redaction_test.go`.

Write deterministic tests for new policy behavior. Use `pbssrtest.WithSiteObserver` / `WithRendererObserver` to assert isolation and cache decisions, `fetchtest.NewBarrier` to hold concurrent requests and cancellation without sleeps, and `runtimetest.Gate` / `RunConcurrent` for extension workers. Assert that denied routes never reach a fixture handler, that default diagnostics redact credentials and query values, and that private renders return `Cache-Control: private, no-store`.

The [security guide](../../guides/security.md) defines the current trust boundaries. The [security traceability matrix](../verification/security-traceability.md) maps the invariant tests to files, release blockers and open maintainer questions. PBSSR runs trusted application bundles and extensions in the Go process. A fresh VM separates JavaScript state for one execution, while Go memory, native modules, and application services remain shared. Do not treat `pbssr` testing helpers, pooled VMs, or `AsyncLocalStorage` as a boundary for untrusted code or as a hard per-VM heap limit. See [SECURITY.md](../../SECURITY.md) for the current disclosure and reporting status.

For browser output review, the standalone document fixture and the Svelte 5/Solid 1 fixture can exercise Chromium with Playwright when dependencies are installed. The Solid fixture includes sync, async (`renderToStringAsync` with a positive-delay resource loader), and streaming (`renderToStream`) routes covered by `TestSolidAsyncSSRInGoja`, `TestSolidStreamingSSRInGoja`, and the browser `TestSvelteSolidBrowser` cases. Follow [maintainer testing guide](testing.md) for the exact commands and fixture build steps.

## Contributors

Repository checks run from a checkout with Go 1.27+, Node 24, pnpm 11.9.0, and `redis-server` on `PATH` for required Redis checks. Supported toolchain versions and fixture versions are listed in [compatibility guide](../../guides/compatibility.md).

Redis integration tests are optional for ordinary local checks and skip when `redis-server` is not on `PATH`. For release-candidate checks, install `redis-server` with your package manager (for example, `brew install redis` or `apt-get install redis-server`), confirm `command -v redis-server` resolves, and run with `PBSSR_REQUIRE_REDIS=1` so a missing binary fails instead of skipping.

```sh
# Full local gate: Go vet and race tests for all modules, CGO-free module builds,
# npm build/tests, required SSR fixtures, React/Vite build, and pbssr-check smoke tests.
./scripts/check.sh

# Release-candidate gate requiring real Redis:
PBSSR_REQUIRE_REDIS=1 ./scripts/check.sh

# Clean tarball consumer check:
./scripts/verify-pack.sh

# Go module ZIP preflight for the committed candidate:
./scripts/verify-go-module-zip.sh HEAD

# Fuzz targets:
./scripts/fuzz.sh 3s
```

`check.sh` runs `go vet` and race-enabled tests in the core module, `nodejs`, `pocketbase`, `cache/redis`, `examples/vanilla`, `examples/extensions`, and `examples/email-delivery`. The `cache/redis` run uses `go test -race -count=1 ./...` so the test result cache cannot hide skipped Redis tests when `PBSSR_REQUIRE_REDIS=1` is set. It also runs `CGO_ENABLED=0 go build ./...` for the core, `nodejs`, `pocketbase`, and `cache/redis` modules. It checks that provider mail, PocketBase, and Redis SDKs stay out of the core module and runtime test helpers, installs the frozen pnpm workspace, runs typecheck, builds and tests the npm package, builds and tests `examples/ssr-fixtures` with `PBSSR_REQUIRE_FIXTURES=1`, builds `examples/react-vite/web`, runs its Go tests and `pbssr-check` fixture and compile-only checks, and builds and checks `examples/routing` with Go tests and `pbssr-check` route and 404 fixtures. CI also runs the routing example's Playwright checks.

`verify-pack.sh` builds and packs the npm tarball, checks that Go and source/test files did not leak into it, installs the tarball into a temporary external consumer, runs `tsc`, `vite build`, and `pbssr-check`, verifies the pinned email delivery examples offline, and reruns the same core provider SDK leak check as `check.sh` (mail, PocketBase, and Redis).

CI runs Go vet and race-enabled tests across the Go module matrix, including real Redis tests with `redis-server` and `PBSSR_REQUIRE_REDIS=1`, explicit Node 24 for the core and `nodejs` Node differential tests, native core jobs on macOS and Windows, a CGO-free build matrix for the core, `nodejs`, `pocketbase`, and `cache/redis` modules, the framework fixtures, React/Vite, routing, and TanStack Router fixtures with browser checks, the packed tarball and Go module ZIP checks, and a Vite 5, 6, 7, and 8 matrix. The fuzz workflow runs the ten targets on pull requests and on a weekly schedule. Browser tests require Playwright browsers; the document fixture command in [maintainer testing guide](testing.md) explains the manual Chromium setup.

When adding a test, keep it deterministic. Avoid `time.Sleep` when a barrier, observer event, or `testing.TB` cleanup can express the condition. Use `-race` for concurrent code. Keep frontend bundle builds separate from Go unit tests unless the test is explicitly a fixture or integration test. Update [compatibility guide](../../guides/compatibility.md) when a supported version, fixture version, capability status, or limit changes.
