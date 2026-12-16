# PBSSR performance baseline

Measured 2026-12-12 on a clean checkout of `origin/master` at
`c9960b4e42759c921a0f2797d4d6b585b08046f9`, before documentation edits.
Remote `master` was checked against that SHA. This is a baseline for #140,
not a release gate or a performance budget.

Environment: Go `go1.27.4 darwin/arm64` (the module-selected toolchain),
macOS Darwin 23.6.0, Apple M3, 8 physical and 8 logical CPUs; default
`GOMAXPROCS` (benchmark suffix `-8`). The host was shared: load averages were
about 2 before the run, and Paseo, its daemon, Firefox and other processes were
active during it. Scheduling and resource contention can affect these numbers;
compare changes on the same host under quieter, comparable conditions.

From `pbssr/`, with no source changes:

```sh
go version
go env GOOS GOARCH GOMAXPROCS
sysctl -n machdep.cpu.brand_string hw.logicalcpu hw.physicalcpu
uptime
ps -A -o %cpu=,comm= | sort -nr | head -10
go test -run '^$' -bench '^(BenchmarkColdVMInit|BenchmarkRenderWarmPool|BenchmarkRenderParallel|BenchmarkFetchDocumentWarmPool|BenchmarkFetchParallelSubrequests|BenchmarkFetchStreamingResponse|BenchmarkServeFetchStreaming)$' -benchmem -benchtime=1s -count=3 .
```

All seven benchmarks passed. Each row reports the median time of three runs,
with allocation figures from that same run; the time range shows run-to-run
variation. Times for parallel rendering are throughput-normalized ns/op, not
individual request latency.

| Existing benchmark | Workload | Median ns/op (range) | B/op | allocs/op |
| --- | --- | ---: | ---: | ---: |
| `BenchmarkColdVMInit` | Fresh VM per Fetch | 452,519 (451,953–465,507) | 868,018 | 11,148 |
| `BenchmarkRenderWarmPool` | Minimal render, pool of 4 | 69,503 (66,745–70,843) | 104,676 | 1,540 |
| `BenchmarkRenderParallel` | Parallel minimal renders, pool of 8 | 28,382 (27,850–32,806) | 101,730 | 1,518 |
| `BenchmarkFetchDocumentWarmPool` | Render with one in-process Fetch, pool of 4 | 86,527 (86,425–87,415) | 111,264 | 1,625 |
| `BenchmarkFetchParallelSubrequests` | Three concurrent in-process Fetch subrequests, pool of 4 | 175,614 (168,508–206,679) | 205,654 | 2,870 |
| `BenchmarkFetchStreamingResponse` | Consume a streamed Fetch response, pool of 4 | 133,838 (131,539–138,475) | 154,893 | 2,248 |
| `BenchmarkServeFetchStreaming` | Serve a stream to a discard/flush writer, pool of 4 | 144,696 (144,441–154,562) | 148,747 | 2,082 |

These synthetic benchmarks include request creation and response consumption;
warmup is outside the timed loop. The cold and pooled cases use different
bundles, so they are not a controlled fresh-versus-pooled comparison. Streaming
measures completion, not time to first byte or network delivery. Allocation
metrics are Go allocations per operation, not retained memory.

This root-package selection omits the existing React 19 and Preact fixture
benchmarks in `examples/ssr-fixtures` (including cached and streaming variants).
The expanded baseline below adds matched workloads, direct runtime calls, email
and retained memory.

## Expanded runtime baseline

Measured 2026-12-15 on the #140 branch based on `20028feb`. The machine was
an Apple M3 with eight physical and logical CPUs running Darwin 23.6.0.
Go 1.27.4 ran with four logical processors for each benchmark. The
shared host reported load averages of 10.06, 8.56 and 5.49 immediately before
the run. Treat the observed variation as part of the baseline.

Run from `pbssr/`:

```sh
GOTOOLCHAIN=go1.27.4 go test -run '^$' -bench . -benchmem -benchtime=500ms -count=3 -cpu=4 . ./email ./runtime/runtimetest
GOTOOLCHAIN=go1.27.4 go test -run '^$' -bench '^BenchmarkRetainedHeap' -benchmem -benchtime=4096x -count=3 -cpu=4 .
```

Each row uses the median of three time samples with allocations from that
sample. Cold compile and VM initialization include the initial request and
teardown. The matched SSR workloads use the same handler and request.
Buffered and streaming `ServeFetch` deliver the same HTML, with the streaming
case using a zero-delay timer. These measure completion to a discard writer.
The parallel results measure throughput. The raw pooled email benchmark
uses the underlying runtime on the same fixture with explicit pooling.

| Benchmark | Median ns/op (range) | B/op | allocs/op |
| --- | ---: | ---: | ---: |
| `BenchmarkRenderWarmPool` | 72,282 (71,689–74,144) | 101,811 | 1,507 |
| `BenchmarkFetchDocumentWarmPool` | 93,895 (93,007–97,064) | 111,190 | 1,625 |
| `BenchmarkFetchStreamingResponse` | 144,740 (140,232–154,136) | 155,465 | 2,158 |
| `BenchmarkColdVMInit` | 491,637 (476,536–557,387) | 863,530 | 11,091 |
| `BenchmarkRenderParallel` | 39,310 (38,205–42,709) | 99,107 | 1,485 |
| `BenchmarkFetchParallelSubrequests` | 178,943 (164,363–192,393) | 209,780 | 2,926 |
| `BenchmarkServeFetchStreaming` | 150,566 (148,288–152,980) | 155,384 | 2,158 |
| `BenchmarkColdCompileAndVMInit` | 538,037 (528,824–538,502) | 882,372 | 11,331 |
| `BenchmarkSSRMatchedFresh` | 543,064 (505,670–548,910) | 870,498 | 11,153 |
| `BenchmarkSSRMatchedPooled` | 74,555 (71,756–84,023) | 102,198 | 1,510 |
| `BenchmarkServeFetchBuffered` | 56,656 (54,076–59,799) | 70,600 | 1,099 |
| `BenchmarkRuntimeCallPooled` | 11,707 (11,702–13,016) | 12,552 | 366 |
| `BenchmarkRuntimeCallFresh` | 471,322 (445,012–483,992) | 729,013 | 11,069 |
| `BenchmarkRuntimeCallBytesPooled` | 12,345 (12,309–12,640) | 12,141 | 371 |
| `BenchmarkRuntimeCallBytesFresh` | 482,629 (476,522–483,548) | 727,963 | 11,091 |
| `BenchmarkEmailRenderFresh` | 363,743 (362,707–447,503) | 686,921 | 9,016 |
| `BenchmarkEmailTemplateRenderFresh` | 380,245 (369,997–390,954) | 686,873 | 9,016 |
| `BenchmarkEmailRawPooledCall` | 13,734 (13,585–13,974) | 15,499 | 412 |
| `BenchmarkEmailRenderFreshParallel` | 408,273 (251,117–484,384) | 685,998 | 9,014 |
| `BenchmarkEmailRawPooledCallParallel` | 8,736 (8,074–13,306) | 15,475 | 413 |
| `BenchmarkCallPooled` | 15,235 (14,996–15,377) | 16,130 | 417 |
| `BenchmarkCallFresh` | 386,735 (379,032–448,183) | 690,510 | 9,058 |

### Budget-boundary benchmarks

Measured on 2026-12-15 on the same Apple M3 host with Go 1.27.4
(darwin/arm64), `-cpu=4` and a shared, busy host. Run from `pbssr/`:

```sh
GOTOOLCHAIN=go1.27.4 go test -run '^$' -bench '^(BenchmarkSSRMatchedFreshParallel|BenchmarkFetchLargeUploadPooled|BenchmarkSSRMaxResponsePooled)$' -benchmem -benchtime=500ms -count=3 -cpu=4 .
```

`BenchmarkSSRMatchedFreshParallel` runs concurrent fresh-VM renders on
`matchedSSRBundle`. `BenchmarkFetchLargeUploadPooled` sends an exact 1 MiB
request body through default Fetch budgets. `BenchmarkSSRMaxResponsePooled`
returns an exact 8 MiB response through the default SSR output limit. Each
row is the median of three runs; ranges show the shared-host variation.
Parallel time is throughput-normalized per operation.

| Benchmark | Workload | Median ns/op (range) | B/op | allocs/op |
| --- | --- | ---: | ---: | ---: |
| `BenchmarkSSRMatchedFreshParallel` | Concurrent fresh minimal renders | 331,849 (307,191–632,190) | 869,564 | 11,150 |
| `BenchmarkFetchLargeUploadPooled` | Exact 1 MiB Fetch upload | 452,915 (316,974–576,639) | 2,206,878 | 1,581 |
| `BenchmarkSSRMaxResponsePooled` | Exact 8 MiB SSR response | 31,618,739 (30,349,882–32,184,250) | 25,242,630 | 1,134 |

The 1 MiB upload allocates about 2.2 MiB per operation; the 8 MiB response
allocates about 24.1 MiB per operation after pooling. These allocations are
temporary Go and Goja copies; they show why byte budgets are not Go heap
quotas.

### Retained heap after 4,096 renders

The pooled case warms one VM and uses the default recycling policy. The fresh
case compiles before timing and keeps no idle VM. The benchmark forces GC
twice before and after each measured run and reads process-wide `HeapAlloc`.
The delta includes Go runtime state and test-process noise. These are
before-and-after samples for a bounded workload.

| Mode | Median ns/op (range) | B/op | allocs/op | Post-GC live heap range | Post-GC heap delta range | Idle VMs |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| Pooled | 74,231 (71,766–74,436) | 102,468 | 1,513 | 2,131–2,137 KiB | +16,744 to +18,008 B | 1 |
| Fresh | 501,582 (494,914–521,085) | 870,474 | 11,153 | 1,531–1,542 KiB | +1,680 to +8,176 B | 0 |

## Consumer resource limits

Rebaselined on 2026-12-15 on top of `93edf3a1` with Go 1.27.4
(darwin/arm64), Node 24.18.0, and pnpm 10.28.0. Both web apps used frozen
lockfiles and `pnpm run build` to produce their production client, SSR and
email outputs. These are local shared-host measurements, not a production
capacity plan.

| Consumer | SSR entry bytes | Email entry bytes | Largest external map bytes |
| --- | ---: | ---: | ---: |
| Place App | 2,008,752 | 954,165 | 15,052,622 |
| WebDavao | 482,784 | 967,162 | 2,795,828 |

Place App's SSR external map uses 89.7% of its separate 16 MiB allowance,
leaving 1,724,594 bytes of headroom. WebDavao's largest map is its email map
at 2,795,828 bytes. The fixed entry limit still fits both production builds.
Oversized maps fall back to generated locations without blocking publication.

### Fixture and large-payload workloads

A temporary Go test overlay used each consumer's real PocketBase router and
built bundle with default limits. It requested the Place App home and public
route pages, and the WebDavao home, events index, event, newsletter index and
newsletter issue pages with a query string to bypass shared cache and force
the default fresh render. Rendered responses peaked at 46,649 bytes for Place
App and 54,790 bytes for WebDavao; each rendered entry made two Fetch calls.

A separate large Place App route stored 200 points with 9,900 characters of
notes each. Its validated JSON doc was 2,014,210 bytes. The in-process Fetch
response was 2,014,610 bytes (24% of the 8 MiB per-response limit) and the SSR
response was 2,546,632 bytes (30% of the 8 MiB output limit), completing in
about 0.92 s on the shared host without hitting a limit.

### Sustained concurrent renders

Each consumer ran for four seconds at each concurrency level with its default
configuration: `MaxConcurrent` = 8 (from `GOMAXPROCS`), `AcquireTimeout` = 2 s,
`RenderTimeout` = 3 s, default Fetch budgets, and fresh VMs per render. Times
include slot queueing. No render, Fetch byte, header, output or bundle limit
failed. All fresh VMs were retired or disposed; no idle VMs remained.
Process-wide post-GC heap deltas were +19 to +77 KiB for Place App after up to
462 fresh renders and +129 to +156 KiB for WebDavao after up to 2,278 fresh
renders, consistent with normal Go runtime noise for this bounded workload.

| Consumer | Concurrency | Requests | Requests/s | p50 | p95 | Max | Failures |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| Place App | 8 | 97 | 21.2 | 334 ms | 611 ms | 635 ms | 0 |
| Place App | 16 | 99 | 21.2 | 684 ms | 1.05 s | 1.25 s | 0 |
| Place App | 32 | 115 | 21.9 | 1.34 s | 1.72 s | 1.82 s | 0 |
| WebDavao | 8 | 765 | 189.4 | 36 ms | 79 ms | 93 ms | 0 |
| WebDavao | 16 | 785 | 193.4 | 77 ms | 121 ms | 137 ms | 0 |
| WebDavao | 32 | 702 | 167.9 | 184 ms | 251 ms | 282 ms | 0 |

Place App's 2 MiB entry saturates around the default eight render slots; extra
concurrency queues within the two-second `AcquireTimeout`. In a separate
64-concurrency Place overload run, 32 requests hit `ErrBusy` after the default
admission wait and fell back to the shell under Place's application fallback
policy; no render timeouts or byte-limit errors occurred. WebDavao's smaller
entry sustains higher throughput and still finishes queued work well inside
the same defaults.

### Limit-boundary checks

- Exact 1 MiB Fetch uploads succeed under the default request limit in about
  1.2 ms sequentially, and about 453 µs/op pooled with the benchmark above.
  Exact 1 MiB incoming SSR POST bodies succeed in about 1.1 ms. One byte over
  either limit is rejected by existing boundary tests.
- An exact 8 MiB SSR output succeeds in the benchmark above; one byte over
  returns `ErrResponseBodyTooLarge`.
- Four concurrent exact 8 MiB Fetch responses fit the default 32 MiB
  aggregate budget. A 32 MiB aggregate run allocated about 97 MiB of temporary
  Go memory (`TotalAlloc`) while returning to a near-baseline post-GC heap.
  The fifth 7 MiB response fails with `ErrFetchBytesExceeded` in the committed
  regression test.

### Default disposition and limiter decision

| Default | Measured use | Disposition |
| --- | --- | --- |
| `RenderTimeout` = `3s` | Place App large route render 0.92 s and request p95 up to 1.82 s including queueing; WebDavao p95 up to 282 ms | Keep; tune per host and bundle |
| `MaxConcurrent` = `max(2, min(8, GOMAXPROCS))`; Site `AcquireTimeout` = `2s` | Place App saturates near 8 slots; 32 concurrent stays under the wait; 64 concurrent rejects excess work with `ErrBusy` | Keep; lower or fail-fast for heavier workloads |
| `MaxFetchCount` = 32; `MaxConcurrentFetches` = 4 | Consumer renders use 2 Fetch attempts; exact 4-way concurrency and aggregate boundaries pass | Keep |
| `MaxFetchResponseBytes` = 8 MiB; `MaxTotalFetchBytes` = 32 MiB | Large route Fetch is 2.01 MiB; 4 × 8 MiB fits; 5 × 7 MiB rejects | Keep 32 MiB aggregate; raise only for demonstrated payloads |
| `MaxRequestBodyBytes` = 1 MiB (incoming and Fetch) | Exact-limit upload and SSR POST succeed near 1 ms; 1 MiB upload allocates about 2.2 MiB Go memory | Keep safe default; host may raise for large uploads |
| `MaxResponseBodyBytes` = 8 MiB | Fixture max 54,790 B; large route 2.55 MiB (30%) | Keep |
| `MaxRequestHeaderBytes` / `MaxResponseHeaderBytes` = 64 KiB | No header limit failures in sustained runs; boundary tests cover exact and overflow cases | Keep |
| Bundle entry and external map ceilings = 16 MiB fixed | Place App entry 2.01 MiB; map 15.05 MiB (89.7%); WebDavao entry 483 KiB | Keep fixed 16 MiB cap; monitor Place App map headroom |
| `PoolSize`; `MaxRendersPerVM` = 500; `MaxIdleTime` = 5m | Fresh-by-default sustained runs retired every VM and retained no idle VMs | Keep; tune only with measured pooled workloads |

A shared application-wide limiter was evaluated and not added. Per-Site
render slots with bounded `AcquireTimeout` already bound active renders and
queue wait for each renderer; overload returned `ErrBusy` instead of growing
an unbounded queue. Cross-renderer, multi-Site and non-SSR work remains the
host's admission responsibility. Applications can configure each renderer's
`MaxConcurrent`/`AcquireTimeout` and use their HTTP server, proxy, middleware
or container limits for an application-wide cap. These local measurements do
not justify a new library-level limiter.

The limits bound supported I/O and work, not a hard heap quota. A 32 MiB Fetch
body budget produced roughly 97 MiB of temporary allocations in one workload.
Hosts still need process/container memory limits, HTTP read and write
deadlines, and slow-peer/transport timeouts. These runs did not cover slow
upstreams, long streams, or a multi-renderer production workload.

## Request-scoped application factories (2026-12-16)

Measured on an Apple M3 (8 physical/logical CPUs), Darwin 23.6.0, module toolchain Go `go1.27.0` (darwin/arm64), `-cpu=8` default, on a shared host with high load (load averages 31.43, 21.23, 13.11 immediately before the final run). These are local, noisy measurements rather than a release gate. Workloads use the same ordinary `createApp(initial)` factory (new store/router/query client per request, prepared public context snapshot, bounded JSON) and controlled public inputs; no private user data or relaxed privacy policy is involved. Warmup is outside the timed loops. Background compilation (VM initialization + bundle evaluation) is measured separately from warm renders; the public runtime API compiles and evaluates as one unit during `Validate`, so those two phases are reported together.

From `pbssr/`:

```sh
go test -run '^$' -bench '^BenchmarkRequestScoped' -benchmem -benchtime=500ms -count=3 .
```

From `pbssr/examples/ssr-fixtures/` (built fixture, 1,000 items, React 19 renderToString):

```sh
go test -run '^$' -bench '^BenchmarkItems1000RequestScoped(Fresh|Pooled)$' -benchmem -benchtime=500ms -count=3 .
```

Each row is the median of three runs; the time range and per-run iteration counts are shown for context. `B/op` and `allocs/op` are Go allocations per operation, not retained heap.

| Benchmark | Isolation / cache | Median ns/op (range, b.N) | B/op | allocs/op |
| --- | --- | ---: | ---: | ---: |
| `BenchmarkRequestScopedFactoryFresh` | Public, fresh VM, no cache | 1,692,528 (1,691,606–2,147,263; 328–408) | 890,193 | 11,445 |
| `BenchmarkRequestScopedFactoryPooled` | Public, audited pooled VM, no cache | 250,571 (221,275–261,673; 2,396–3,854) | 114,218 | 1,725 |
| `BenchmarkRequestScopedSerializeFresh` | Fresh VM, app creation + 64-item bootstrap serialization | 2,555,141 (2,178,212–3,524,364; 201–380) | 1,050,772 | 14,378 |
| `BenchmarkRequestScopedSerializePooled` | Pooled VM, app creation + 64-item bootstrap serialization | 603,877 (566,698–805,662; 1,224–1,453) | 267,144 | 4,639 |
| `BenchmarkRequestScopedCacheHit` | Public + `IsolationFresh` + `CachePolicyAuto`, warm hit | 11,001 (8,009–11,668; 51,321–66,220) | 6,870 | 40 |
| `BenchmarkRequestScopedCacheMissFresh` | Fresh miss + cache store | 1,991,932 (1,518,755–2,118,719; 301–370) | 893,267 | 11,475 |
| `BenchmarkRequestScopedCacheMissPooled` | Pooled miss + cache store | 261,389 (256,474–319,225; 1,712–3,170) | 117,453 | 1,755 |
| `BenchmarkRequestScopedColdInit` | New renderer: compile + VM init + bundle eval, no render | 1,941,508 (1,654,067–1,991,368; 316–387) | 855,301 | 11,264 |
| `BenchmarkItems1000RequestScopedFresh` | 1,000-item React app, fresh VM | 307,513,646 (291,992,729–318,567,666; 2) | 99,814,200 | 2,149,159 |
| `BenchmarkItems1000RequestScopedPooled` | 1,000-item React app, pooled VM | 304,683,834 (297,791,938–313,153,333; 2) | 98,328,764 | 2,131,082 |

The minimal fixture shows the intended warm-VM benefit: pooled execution removes compile/init/eval cost and drops allocations from ~890 KB to ~114 KB per render (roughly 6.8× faster and 7.8× fewer bytes in this sample). App construction and bootstrap serialization still run on every request in both modes. Cache hits bypass VM acquisition and app construction entirely (~11 µs, ~6.9 KB, 40 allocs); a pooled cache miss adds cache bookkeeping (~10 µs / ~3 KB over an uncached pooled render in these samples). At the 1,000-item page size, React rendering and hydration payload work dominate: both modes allocate ~98–100 MB per page, fresh is ~1.5 MB / ~18k allocs higher, and wall time is within shared-host noise (pooled median ~1% lower here). Do not promise a fixed speedup or extrapolate these noisy samples; the large-page delta is bounded by VM init/eval (~2 ms) against a ~300 ms render. The earlier [1000-item profile](docs/profiling-1000-items.md) remains the reference for stage timings and CPU/allocation hotspots.

## 1000-item page profile

A separate repeatable workload and profiling workflow for a React 19 1000-item
SSR page is documented in [docs/profiling-1000-items.md](docs/profiling-1000-items.md).
It records phase timings via `Server-Timing`, per-stage and full-page benchmark
allocations, cached-hit/miss comparisons and cached public `Site` hosting
(including invalidation, coalescing, stale-while-revalidate, privacy bypass,
and response-writer throughput), Preact/plain/paginated/streaming render
alternatives, and CPU/allocation profile hotspots. Use that report as the
baseline for follow-up render-pipeline improvements.
