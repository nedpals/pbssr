# Profiling a 1000-item page

This page describes a repeatable profiling setup for a large SSR page: a React
19 listing page that fetches 1,000 items from a Go API, parses the JSON, renders
the list, and returns a document with a hydration bootstrap. It records phase
timings, Go allocations, CPU profiles, VM lifecycle counts, cached-path
responses, cached public `Site` hosting, render alternatives, streaming
time-to-first-byte, and parallel throughput so render-pipeline bottlenecks can
be compared before and after changes.

The setup is a measurement harness for optimization work. It does not change
default renderer behavior or claim production capacity.

## Workload and files

- `examples/ssr-fixtures/src/items-1000.tsx`: React 19 fixture built as
  `dist/items-1000.cjs` by `examples/ssr-fixtures/build.mjs`.
- `examples/ssr-fixtures/src/items-1000-shared.ts`: shared fetch/parse/render
  pipeline, `Server-Timing`, document assembly, and `?limit=` pagination.
- `examples/ssr-fixtures/src/items-1000-preact.tsx`: Preact 10 +
  `preact-render-to-string` variant.
- `examples/ssr-fixtures/src/items-1000-plain.ts`: plain string-template
  variant with the same escaping and bootstrap contract.
- `examples/ssr-fixtures/src/items-1000-stream.tsx`: React 19
  `renderToReadableStream` + `<Suspense>` variant.
- `examples/ssr-fixtures/items_1000_test.go`: correctness tests,
  `BenchmarkItems1000*` benchmarks, and `TestProfileItems1000` reports.
- `examples/ssr-fixtures/items_1000_site_test.go`: cached public `Site`
  hosting lifecycle tests, benchmarks, and `TestProfileItems1000SiteCache`
  report.
- `examples/ssr-fixtures/items_1000_variants_test.go`: render-variant tests,
  benchmarks, streaming TTFB benchmark, and `TestProfileItems1000RenderVariants`
  report.
- `scripts/profile-1000-items.sh`: builds the fixture if needed, runs all
  reports and benchmarks, collects CPU/allocation profiles, and writes pprof
  top reports.

The API returns 1,000 deterministic items with seven fields each. The payload
is 198,668 bytes of JSON. The full React response is 497,929 bytes of HTML (a
2.50x output amplification): 299,045 bytes of React markup plus a
`__PB_SSR_DATA__` hydration script containing the serialized payload.

The fixture supports a `?stage=` query parameter so the same bundle can isolate
pipeline work. Each response includes a standard `Server-Timing` header with
the JavaScript-observed durations:

| Stage | Work performed | Response body |
| --- | --- | --- |
| `fetch` | In-process `fetch('/api/items')`, including Go handler and JS `Response` construction | `ok` |
| `text` | `fetch` plus `await res.text()` (UTF-8 decoding) | text length |
| `parse` | `text` plus `JSON.parse` | item count |
| `render` | `parse` plus the variant renderer | variant markup |
| `full` | `render` plus bootstrap JSON serialization, escaping, and document assembly | complete page |

`Server-Timing` phases are `fetch`, `text`, `parse`, `render`, `serialize`
(full stage only), and `total`. All durations are in milliseconds and come from
`performance.now()` inside the Goja VM. They exclude Go VM checkout/reset and
response draining, which are visible in the benchmark and report wall times.

All full-render variants support `?limit=N`, which slices the parsed items and
truncates the hydration bootstrap to the rendered slice while keeping
`data-total="1000"`; the API fetch and JSON parse still handle the full payload.
The shared fixture sets a 10 s `RenderTimeout` so `-race` and loaded hosts can
finish the 1,000-item render; steady-state profiling remains far below the
default 3 s limit.

## Running the profile

From the repository root:

```sh
GOTOOLCHAIN=go1.27.4 ./pbssr/scripts/profile-1000-items.sh
```

The script requires the fixture build toolchain (Node 24 and pnpm 11.9.0) if
the bundle or dependencies are missing. It sets `PBSSR_PROFILE_ITEMS=1` and
runs with `-cpu=4` by default. Override defaults with environment variables:

| Variable | Default | Effect |
| --- | --- | --- |
| `PBSSR_PROFILE_DIR` | `pbssr/.profiles/items-1000` | Output directory (gitignored) |
| `PBSSR_PROFILE_CPU` | `4` | `-cpu` / `GOMAXPROCS` value |
| `PBSSR_PROFILE_ITERS` | `30` | Measured iterations per stage/variant in reports |
| `PBSSR_PROFILE_WARMUP` | `3` | Warmup iterations per stage/variant |
| `PBSSR_PROFILE_BENCHTIME` | `500ms` | `go test -benchtime` |
| `PBSSR_PROFILE_BENCH_COUNT` | `3` | `go test -bench -count` |
| `PBSSR_PROFILE_CPU_RUNS` | `20` | Iterations in the CPU profile run |
| `PBSSR_PROFILE_MEM_RUNS` | `10` | Iterations in allocation profile runs |
| `PBSSR_PROFILE_MEM_RATE` | `65536` | `runtime.MemProfileRate` for allocation profiles |
| `PBSSR_PROFILE_REBUILD` | `0` | Set to `1` to rebuild the fixture bundle before running |

The script writes under the profile directory:

- `report.txt`: phase medians/p95s and wall times by stage, cached-hit and
  cached-Site wall times/cache stats, render-variant phases, streaming TTFB,
  payload sizes, runtime stats, and post-GC heap delta.
- `benchmarks.txt`: `BenchmarkItems1000FullPooled`,
  `BenchmarkItems1000FullFresh`, `BenchmarkItems1000FullParallel`,
  `BenchmarkItems1000FullCachedHit`, `BenchmarkItems1000FullCachedHitParallel`,
  `BenchmarkItems1000FullCachedMissPooled`, `BenchmarkItems1000FullCachedMissFresh`,
  `BenchmarkItems1000SiteCachedHit*`,
  `BenchmarkItems1000RenderVariants/{react,preact,plain,react-limit-100}`,
  `BenchmarkItems1000StreamServeFetch`,
  and `BenchmarkItems1000StagesPooled/{fetch,text,parse,render}` with `-benchmem`.
- `cpu.pprof` and `cpu-top.txt` / `cpu-cum.txt`: CPU profile of the pooled full
  page and pprof flat/cumulative tops.
- `mem.pprof` and `alloc-space.txt` / `alloc-objects.txt`: allocation profile
  by bytes and object count for the React baseline, plus
  `mem-{preact,plain,react-limit-100,stream}.pprof` and matching
  `alloc-space-*.txt` / `alloc-objects-*.txt` for the variants.
- `ssrfixtures-items1000.test`: the compiled test binary used for pprof.

For a quick run without profiles, or to inspect one piece directly:

```sh
cd pbssr/examples/ssr-fixtures
PBSSR_PROFILE_ITEMS=1 go test -count=1 -cpu=4 -run '^TestProfileItems1000' -v .
go test -run '^$' -cpu=4 -bench '^BenchmarkItems1000' -benchmem -benchtime=500ms -count=3 .
```

`TestItems1000Page` verifies the rendered page contains 1,000 item markers, the
bootstrap script, and all expected `Server-Timing` phases.
`TestItems1000CachedPath` verifies pooled and fresh renderer modes store a miss
and serve an identical `CacheHit` with the expected `CacheStats`.
`TestItems1000SiteCachedLifecycle`, `TestItems1000SiteCachePrivacyAndBypass`,
`TestItems1000SiteCacheCoalescesConcurrentMisses`, and
`TestItems1000SiteCacheStaleWhileRevalidate` verify the public `Site` cache
path; `TestItems1000RenderVariants` and `TestItems1000StreamingTTFB` verify the
alternative renderers and streamed document.

## Indicators to watch

Use these signals when evaluating an optimization:

| Indicator | Where | Why it matters |
| --- | --- | --- |
| `ns/op`, report wall p50/p95 | Benchmarks, `report.txt` | End-to-end render latency including Go overhead and body draining |
| `fetch`, `text`, `parse`, `render`, `serialize`, `total` | `Server-Timing`, `report.txt` | Attributes time to pipeline stages without guesswork |
| `json-B`, `page-B` / `body-B` | Benchmarks | Tracks input/output size and amplification as fixtures change |
| `B/op`, `allocs/op` (`-benchmem`) | Benchmarks | Allocation pressure is a first-class SSR cost in Goja; it drives GC and parallel contention |
| `alloc_space`, `alloc_objects` pprof tops | `mem.pprof`, `mem-*.pprof` | Finds the Goja/JS operations responsible for allocation churn |
| `cpu` flat/cumulative pprof tops | `cpu.pprof` | Separates JS interpreter work from Go runtime/GC and adapter overhead |
| Parallel `ns/op` throughput vs sequential | `FullParallel`, `SiteCachedHitParallel` | Shows render-slot scaling and cached-hit lock contention |
| Cached hit `ns/op`, report `cached-hit`/`site-cache-hit`, cached/uncached ratio | `FullCachedHit`, `SiteCachedHit*`, `report.txt` | Measures warm `ResponseCache` hits with and without the `Site` HTTP path |
| Site cached writer throughput/allocations | `SiteCachedHit`, `SiteCachedHitRecorded` | Separates handler/cache cost from response-body copy cost |
| `CacheHit`/`CacheMiss`/`CacheStale`/`CacheCoalesced`, `Hits`/`Misses`/`StaleHits`/`Coalesced`/`Bypasses`/`Entries`/`Bytes` | `TestItems1000SiteCache*`, `CacheStats` | Verifies cache policy, invalidation, SWR, coalescing, privacy bypass, and retained bytes |
| Cached miss vs uncached `ns/op`, `B/op`, `allocs/op` | `FullCachedMiss*` vs `Full*` | Isolates cache store/read overhead on misses |
| Fresh vs pooled `ns/op`, `B/op`, `allocs/op` | `FullFresh` vs `FullPooled` | Shows VM lifecycle cost at this page size |
| Variant wall/phase p50s, body bytes, TTFB | `TestProfileItems1000RenderVariants`, `StreamServeFetch` | Compares React, Preact, plain template, pagination, and streaming |
| `heap-delta-B`, `VMCreations`, `VMRecycles`, `IdleVMs` | `report.txt`, `Renderer.Stats()` | Detects retained heap growth and recycling behavior |
| `err` / `ErrBusy` / timeout counts | Host load tests | Admission pressure is separate from render cost |

## Measured baseline (2026-12-15)

Environment: Apple M3, 8 physical and 8 logical CPUs, macOS 14.6.1 (Darwin
23.6.0), Go `go1.27.4 darwin/arm64`, benchmark/report `GOMAXPROCS` 4 via
`-cpu=4`. Fixture built with Node 24.18.0 and pnpm 11.9.0. The shared host had
load averages of 3.03, 2.77, and 2.65 during the final run and Paseo, Firefox,
WindowServer, and an editor process were active; treat run-to-run variation as
part of the measurement. Host and fixture compilation happen before the timed
loops.

### Phase report (`TestProfileItems1000`, 30 iterations per stage, 3 warmups, plus 30 cached hits)

| Stage | Wall p50 (ms) | Wall p95 (ms) | fetch p50 | text p50 | parse p50 | render p50 | serialize p50 | JS total p50 |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| `fetch` | 0.132 | 0.311 | 0.062 | — | — | — | — | 0.062 |
| `text` | 0.812 | 1.834 | 0.053 | 0.642 | — | — | — | 0.694 |
| `parse` | 1.823 | 2.516 | 0.054 | 0.640 | 1.062 | — | — | 1.754 |
| `render` | 163.025 | 166.694 | 0.120 | 0.650 | 1.084 | 158.758 | — | 160.715 |
| `full` | 166.884 | 185.321 | 0.113 | 0.649 | 1.096 | 159.340 | 5.575 | 166.533 |

The full stage's wall mean was 169.130 ms, min 164.470 ms, p95 185.321 ms, and
max 189.440 ms. The report ran 165 measured renders on 4 warm pooled VMs:
`VMCreations=0`, `VMRecycles=0`, `IdleVMs=4`, and post-GC `HeapAlloc` delta was
`+91,480 B` (~89 KiB, process-wide noise included). The direct cache entry was
warmed before the heap/stats baseline and retained its 497,929-byte body
throughout.

Cached-hit report line (direct `ResponseCache`, warm entry, 30 iterations):

| Path | Wall p50 | Wall p95 | Body | Cache stats | Full vs cached p50 |
| --- | ---: | ---: | ---: | --- | ---: |
| `cached-hit` | 0.0034 ms (3.4 µs) | 0.0040 ms (4.0 µs) | 497,929 B | 30 hits, 1 miss, 1 entry, 497,929 B | 48,853.5x |

Cached-hit wall mean was 0.0042 ms, min 0.0030 ms, max 0.0255 ms. The report
values include `time.Now`/status/body-drain overhead; the benchmarks below are
the cleaner `ns/op` comparison.

### Benchmarks (median of 3 runs, `-benchtime=500ms`, `-cpu=4`)

| Benchmark | Median ns/op | B/op | allocs/op | `json-B` | `page-B` / `body-B` |
| --- | ---: | ---: | ---: | ---: | ---: |
| `BenchmarkItems1000FullPooled` | 168,389,792 (168.39 ms) | 96,844,184 | 2,130,180 | 198,668 | 497,929 |
| `BenchmarkItems1000FullFresh` | 167,474,389 (167.47 ms) | 98,326,372 | 2,148,233 | 198,668 | 497,929 |
| `BenchmarkItems1000FullParallel` | 63,815,964 (63.82 ms/op) | 96,802,561 | 2,129,911 | — | — |
| `BenchmarkItems1000FullCachedHit` | 3,488 (0.003488 ms) | 7,088 | 36 | 198,668 | 497,929 |
| `BenchmarkItems1000FullCachedHitParallel` | 3,990 (0.003990 ms/op) | 7,088 | 36 | 198,668 | 497,929 |
| `BenchmarkItems1000FullCachedMissPooled` | 177,567,028 (177.57 ms) | 97,890,341 | 2,130,239 | 198,668 | 497,929 |
| `BenchmarkItems1000FullCachedMissFresh` | 175,610,805 (175.61 ms) | 99,365,992 | 2,148,268 | 198,668 | 497,929 |
| `BenchmarkItems1000StagesPooled/fetch` | 179,144 (0.179 ms) | 764,460 | 2,142 | 198,668 | 2 |
| `BenchmarkItems1000StagesPooled/text` | 956,236 (0.956 ms) | 975,869 | 2,275 | 198,668 | 6 |
| `BenchmarkItems1000StagesPooled/parse` | 2,131,046 (2.131 ms) | 2,183,500 | 39,970 | 198,668 | 4 |
| `BenchmarkItems1000StagesPooled/render` | 166,286,240 (166.29 ms) | 90,444,360 | 2,097,205 | 198,668 | 299,045 |

Parallel uncached `ns/op` is throughput-normalized: 15.67 renders/s versus
5.94 renders/s sequential, a 2.64x throughput gain on 4 slots/4 logical CPUs.
Direct cached hits run at 286,697 hits/s sequential (3.488 µs/op) and 250,627
hits/s in the 4-way parallel benchmark (3.990 µs/op): ~48,300x faster than the
uncached pooled render sequentially and ~16,000x higher throughput than uncached
parallel renders. Direct cached allocations drop from 96.8 MB to 7.1 KB per
response and from 2.13M to 36 allocations.

Cached misses add about 1.05 MB/op for reading/copying the response body into
the cache entry (pooled: 97,890,341 vs 96,844,184 B/op; fresh: 99,365,992 vs
98,326,372 B/op). Miss latency remained render-dominated and noisy on the
shared host (pooled 177.57 vs 168.39 ms; fresh 175.61 vs 167.47 ms in this run;
earlier runs were within noise). Site-hosted cached-path measurements follow
below.

### Profile hotspots

`cpu.pprof` from the 20-iteration pooled full-page run (3.73 s wall, 3.87 s
sampled CPU):

- `goja.(*vm).run` is the largest application frame: 12.40% flat and 49.35%
  cumulative CPU. `Renderer.Fetch` accounts for 49.10% cumulative CPU.
- Most remaining samples are Go runtime memory and scheduler work rather than
  adapter code: `runtime.madvise` 19.90% flat, `runtime.pthread_cond_wait`
  9.82%, `runtime.pthread_cond_signal` 9.30%, `runtime.kevent` 4.13%,
  `runtime.mapaccess2_faststr` 3.36%, followed by `mallocgc`, GC scanning, and
  `usleep`. The profile is consistent with ~97 MB of allocations per render
  driving GC/reclamation work.
- Direct `pbssr` HTTP/fetch adapter frames do not appear in the top flat CPU
  list; their total wall contribution is also under 1% in the phase report.

`mem.pprof` from the 10-iteration pooled run includes fixture compilation and
VM warmup, so its absolute total (1,069.29 MB allocated across setup + renders)
exceeds `10 × 96.8 MB`; the per-op figures above come from `-benchmem`.
Allocation attribution is concentrated in Goja's object, property, array, and
string machinery (top 30 nodes are 93.91% of sampled allocation space):

| Allocation site | Flat space share | Flat allocation count share |
| --- | ---: | ---: |
| `goja.(*baseObject)._put` | 26.79% | 11.79% |
| `goja.(*recursivePropIter).next` | 11.26% | 12.23% |
| `goja.(*arrayObject).expand` | 8.16% | — |
| `goja.newBaseObjectObj` | 6.35% | 3.17% |
| `goja.asciiString.utf16Runes` | 4.64% | — |
| `goja.(*concatString).writeTo` | 4.38% | — |
| `goja.(*Runtime).newArray` | 4.01% | 2.04% |
| `goja.(*baseObject).init` | 3.73% | 4.34% |
| `goja.(*objectPropIter).next` | 2.86% | 10.00% |
| `goja.(*concatString).Concat` | 2.77% | 3.23% |
| `goja.stringValueFromRaw` | 2.75% | 9.61% |
| `goja.intToValue` | 2.67% | 9.31% |

Cumulatively, property enumeration paths are especially expensive:
`enumerableIter.next` is 17.96% of allocation space and 33.94% of allocation
count, and `recursivePropIter.next` cumulatively accounts for 17.72% of space
and 33.08% of allocations. React's element/component rendering during
`renderToString` exercises this Goja machinery for every item: the `render`
stage alone allocates about 90.4 MB and 2.097 million Go allocations for 1,000
items (~2,097 allocations per item).

## Cached public Site hosting (follow-up item 1)

The public 1000-item page is also hosted through `pbssr.Site` with explicit
public classification, `ResponseCache`, and lifecycle tests. Direct cache
benchmarks wrap `ResponseCache` around a renderer; `Site` hosting adds route
resolution, `Options`, page-template context, header/body writing, and the
prepared cache key.

```go
site, err := pbssr.NewSite(pbssr.SiteConfig{
    PublicFS: files, // or PublicDir
    Origin:   "https://items.example",
    Handler:  apiHandler,
    Cache: &pbssr.CacheConfig{
        TTL:                  10 * time.Second,
        StaleWhileRevalidate: 2 * time.Minute,
    },
    Renderer: pbssr.Config{
        Runtime: runtime.Config{PoolSize: 4, MaxConcurrent: 4},
        Fetch:   fetch.Config{AllowFetch: allowItemsAPI},
    },
    // Explicit classification for this public, stateless page. Credential
    // headers, Cache-Control: no-cache, and other mandatory checks still
    // bypass the shared cache.
    Options: func(*http.Request) (pbssr.FetchOptions, error) {
        return pbssr.FetchOptions{Policy: pbssr.RenderPolicy{Visibility: pbssr.Public, Isolation: pbssr.IsolationAllowPooled}}, nil
    },
})
```

A data-change hook invalidates the prepared Site key:

```go
opts := pbssr.FetchOptions{Policy: pbssr.RenderPolicy{Visibility: pbssr.Public, Isolation: pbssr.IsolationAllowPooled}}
prepared, _ := site.PreparePageOptions(req, opts)
if key, ok := site.Cache().Key(req, prepared); ok {
    site.Cache().Invalidate(key)
}
```

### Lifecycle tests (all passing)

| Behavior | Verified result |
| --- | --- |
| Miss → hit | First `GET /items` returns 200 with 1,000 items and calls `/api/items` once; second request returns identical bytes, calls API zero additional times, `CacheStats{Hits:1, Misses:1, Entries:1, Bytes:497929}` |
| Invalidation hook | After changing payload and calling `Cache.Invalidate(key)`, the next request renders the new `data-generated-at`, API calls become 2, and the following request hits the refreshed entry (`Hits:2, Misses:2, Entries:1`) |
| Privacy bypass | A request with `Cookie: session=secret` bypasses the cache, adds `Cache-Control: private, no-store`, renders fresh (API calls 1→2), and leaves the public entry intact (`Hits:1, Misses:1, Bypasses:1, Entries:1`) |
| Coalesced misses | Four concurrent cold requests produce one API call/render and identical responses: `Misses:1, Coalesced:3, Hits:0, Entries:1` |
| Stale-while-revalidate | With a fake clock advanced past TTL, a request returns the old body with `StaleHits:1` while one background render refreshes it; subsequent requests converge to the new timestamp with API calls exactly 2 and `Misses:1, Entries:1` |

### Site cached-path measurements

Report (`TestProfileItems1000SiteCache`, 30 iterations, after one warmup miss;
60 hits total because each iteration measures both writers):

| Writer | Wall p50 | Wall p95 | Mean | Max | Notes |
| --- | ---: | ---: | ---: | ---: | --- |
| Discard/counting `http.ResponseWriter` | 0.0058 ms (5.8 µs) | 0.0304 ms | 0.0109 ms | 0.0639 ms | Site handler + cache clone + writer calls, no body copy |
| `httptest.ResponseRecorder` | 0.0259 ms (25.9 µs) | 0.1714 ms | 0.0599 ms | 0.4536 ms | Includes 497,929-byte copy into recorder buffer |

Cache stats after the run: 60 hits, 1 miss, 1 entry, 497,929 bytes (a 98.4%
hit ratio including the warmup miss; 100% steady-state thereafter).

Benchmarks (medians of 3 runs, `-benchtime=500ms`, `-cpu=4`):

| Benchmark | Median ns/op | Throughput | B/op | allocs/op |
| --- | ---: | ---: | ---: | ---: |
| `BenchmarkItems1000SiteCachedHit` | 3,666 (3.67 µs) | 272,777 req/s | 7,681 | 49 |
| `BenchmarkItems1000SiteCachedHitParallel` | 1,688 (1.69 µs/op) | 592,417 req/s | 7,681 | 49 |
| `BenchmarkItems1000SiteCachedHitRecorded` | 40,890 (40.9 µs) | 24,456 req/s | 507,992 | 54 |
| `BenchmarkItems1000FullPooled` (uncached baseline) | 168,389,792 (168.39 ms) | 5.94 req/s | 96,844,184 | 2,130,180 |
| `BenchmarkItems1000FullCachedHit` (direct cache, no Site) | 3,488 (3.49 µs) | 286,697 req/s | 7,088 | 36 |

The Site path adds about 178 ns, 593 B, and 13 allocations over calling
`ResponseCache.FetchWithStatus` directly. Against the uncached pooled render,
the Site cached hit is ~45,900x faster in the discard writer benchmark. The
recorded writer shows the expected body-copy cost (~508 KB/op): even there it
serves ~24,500 responses/s in-process, far above the uncached render rate.

### Lock-contention decision

`BenchmarkItems1000SiteCachedHitParallel` (4 parallel workers on 4 logical
CPUs) improves throughput from 272,777 to 592,417 req/s (2.17x) with no
throughput collapse. The gap from ideal 4x scaling may reflect shared
`ResponseCache`/runtime revision locks plus scheduler/host overhead, but the
cached path is already at microsecond latency and the recorder/writer copy
dominates realistic response serving; no cache lock splitting was added.
Revisit only if a real network writer or consumer load test shows lock
contention as the limiting metric.

## Render alternatives (follow-up item 2)

### Render-variant report

`TestProfileItems1000RenderVariants`, 30 iterations per variant, 3 warmups,
`-cpu=4` (all phases in milliseconds p50; all variants fetch the same full
198,668-byte JSON payload):

| Variant | Wall p50 | Wall p95 | fetch | text | parse | render | serialize | JS total | Body bytes |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| React 19 `renderToString` | 166.880 | 168.857 | 0.115 | 0.648 | 1.083 | 159.417 | 5.159 | 166.325 | 497,929 |
| Preact 10 | 86.745 | 91.339 | 0.139 | 0.659 | 1.130 | 79.761 | 3.618 | 86.333 | 489,913 |
| Plain string template | 14.415 | 14.927 | 0.100 | 0.646 | 1.061 | 8.680 | 3.187 | 13.709 | 489,913 |
| React `?limit=100` | 19.130 | 20.595 | 0.106 | 0.653 | 1.091 | 16.087 | 0.389 | 18.885 | 49,841 |

Streaming (React 19 `renderToReadableStream` behind `Suspense`, measured
through `Renderer.ServeFetch` with a flushing writer):

| Path | TTFB p50 | TTFB p95 | Total p50 | Total p95 | Body | Writes / flushes |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| Streamed React page | 0.591 ms | 1.214 ms | 251.365 ms | 254.721 ms | 498,973 B | 151 / 151 |
| Non-streaming React (`full` report) | — | — | 166.880 ms | 168.857 ms | 497,929 B | — |

Streaming moves time-to-first-byte below 1 ms (~282x lower than the
non-streaming wall p50 in the report; the benchmark averages 0.584 ms TTFB
against 251.300 ms total) by flushing the head, Suspense fallback, and then
incremental content chunks. Total compute is ~1.5x slower than non-streaming
React because the streaming renderer and 151 chunk/flush cycles add overhead.

### Render-variant benchmarks (median of 3, `-benchtime=500ms`, `-cpu=4`)

| Benchmark | Median ns/op | B/op | allocs/op | Body bytes |
| --- | ---: | ---: | ---: | ---: |
| `BenchmarkItems1000RenderVariants/react` | 169,737,653 (169.74 ms) | 96,844,234 | 2,130,166 | 497,929 |
| `BenchmarkItems1000RenderVariants/preact` | 87,485,806 (87.49 ms) | 89,480,998 | 1,414,776 | 489,913 |
| `BenchmarkItems1000RenderVariants/plain` | 15,569,183 (15.57 ms) | 24,730,646 | 298,860 | 489,913 |
| `BenchmarkItems1000RenderVariants/react-limit-100` | 19,680,468 (19.68 ms) | 11,619,014 | 247,858 | 49,841 |
| `BenchmarkItems1000StreamServeFetch` | 251,300,271 (251.30 ms) + 0.584 ms TTFB | 160,746,520 | 5,338,023 | 498,973 |

Relative to React at 1,000 items:

| Variant | Wall time | Render p50 | B/op | allocs/op | Output |
| --- | ---: | ---: | ---: | ---: | ---: |
| Preact | 1.94x faster | 2.00x lower | 7.6% lower | 33.6% lower | 1.6% smaller |
| Plain template | 10.9x faster | 18.4x lower | 3.9x lower | 7.1x lower | 1.6% smaller |
| React `?limit=100` | 8.6x faster | 9.9x lower | 8.3x lower | 8.6x lower | 10.0x smaller |
| Streaming | 1.48x slower total | — | 1.66x higher | 2.51x higher | +1,044 B |

Notes:

- Preact and the plain template produce 489,913-byte responses versus
  497,929 bytes for React. The 8,016-byte difference is React's `<!-- -->`
  text-node separators (one per item price plus two in the page heading); all
  variants render the same 1,000 item markers, title, bootstrap JSON, and
  `Server-Timing` phases.
- `?limit=100` slices the parsed payload before rendering and truncates the
  hydration bootstrap to the rendered slice while keeping `data-total="1000"`.
  The API fetch and JSON parse still handle the full 198.7 KB payload (parse
  phase stays ~1.06 ms); pushing the limit into the API query would reduce
  those phases too, at the cost of changing the loader contract.
- The plain template's remaining allocation profile still shows its escaping
  helper: `goja.stringproto_replace` / `newRegexpObject` account for ~30-34%
  of cumulative allocation space in the plain profile because `escapeHTML`
  runs three regex replacements per string field. A manual single-pass escaper
  is a clear next step if plain templating is adopted.
- The streaming profile is more allocation-heavy than non-streaming React:
  top sites include Goja string-to-number conversion error paths
  (`strconv.syntaxError` cum ~29%), `baseObject._put` (~16.6% flat),
  `recursivePropIter` (~11.2% cum), string cloning, and typed-array/chunk
  buffers. The 151 chunk/flush cycles are visible both in the report and in
  allocations.
- Allocation profiles for all variants are written by the profile script as
  `alloc-space-{preact,plain,react-limit-100,stream}.txt` (and matching
  `mem-*.pprof`); profiles include bundle compile/VM warmup overhead, so use
  `-benchmem` for per-op rates and the profiles for relative hotspots.

## Request-scoped application factory (2026-12-16)

`examples/ssr-fixtures/src/items-1000-app.tsx` adds a matched request-scoped app
factory fixture: `createApp(initial)` builds a fresh store, router and query
client per request, exposes locale/route/query markers in the rendered page, and
uses the same `handleItemsRequest` fetch/render/serialize pipeline as the
baseline React fixture. It is built to `dist/items-1000-app.cjs` by
`examples/ssr-fixtures/build.mjs` and exercised by
`examples/ssr-fixtures/request_scope_test.go` (parity test plus fresh/pooled
benchmarks).

Run from `pbssr/` and `pbssr/examples/ssr-fixtures/`:

```sh
cd pbssr
go test -run '^$' -bench '^BenchmarkRequestScoped' -benchmem -benchtime=500ms -count=3 .
cd examples/ssr-fixtures
go test -run '^$' -bench '^BenchmarkItems1000RequestScoped(Fresh|Pooled)$' -benchmem -benchtime=500ms -count=3 .
```

Measured on 2026-12-16 on Apple M3 (8 physical/logical CPUs), Darwin 23.6.0, Go
`go1.27.0` (module toolchain, darwin/arm64), with the shared host heavily loaded
(load averages 31.43, 21.23, 13.11). Medians of three runs:

| Benchmark | Median ns/op (range, b.N) | B/op | allocs/op |
| --- | ---: | ---: | ---: |
| `BenchmarkRequestScopedFactoryFresh` | 1,692,528 (1,691,606–2,147,263; 328–408) | 890,193 | 11,445 |
| `BenchmarkRequestScopedFactoryPooled` | 250,571 (221,275–261,673; 2,396–3,854) | 114,218 | 1,725 |
| `BenchmarkRequestScopedSerializeFresh` | 2,555,141 (2,178,212–3,524,364; 201–380) | 1,050,772 | 14,378 |
| `BenchmarkRequestScopedSerializePooled` | 603,877 (566,698–805,662; 1,224–1,453) | 267,144 | 4,639 |
| `BenchmarkRequestScopedCacheHit` | 11,001 (8,009–11,668; 51,321–66,220) | 6,870 | 40 |
| `BenchmarkRequestScopedCacheMissFresh` | 1,991,932 (1,518,755–2,118,719; 301–370) | 893,267 | 11,475 |
| `BenchmarkRequestScopedCacheMissPooled` | 261,389 (256,474–319,225; 1,712–3,170) | 117,453 | 1,755 |
| `BenchmarkRequestScopedColdInit` | 1,941,508 (1,654,067–1,991,368; 316–387) | 855,301 | 11,264 |
| `BenchmarkItems1000RequestScopedFresh` | 307,513,646 (291,992,729–318,567,666; 2) | 99,814,200 | 2,149,159 |
| `BenchmarkItems1000RequestScopedPooled` | 304,683,834 (297,791,938–313,153,333; 2) | 98,328,764 | 2,131,082 |

The minimal factory still pays app construction, prepared-context snapshotting
and response reading in both modes; pooled execution saves VM init/eval and
roughly 776 KB / 9.7k allocations per minimal render. The cache-hit path skips
VM acquisition and app construction completely. The 1,000-item page is
dominated by React render and payload allocation (~98–100 MB per page), so the
fresh/pooled wall delta is within shared-host noise despite pooled saving
~1.5 MB / ~18k allocations; `BenchmarkRequestScopedColdInit` shows compile +
VM init + bundle eval is about 1.9 ms, far below a ~300 ms large-page render.
These are local noisy samples; no fixed speedup is promised. The existing
1,000-item fixture stage/profile workflow above remains the reference for
render-pipeline hotspot analysis.

## Bottleneck findings

1. **React `renderToString` inside Goja is the wall-clock and allocation
   bottleneck.** The `render` stage takes 159.340 ms p50 of the full stage's
   166.533 ms JS total (95.7%), and accounts for ~90.4 MB of the ~96.8 MB
   allocated per full page. Parallel throughput reaches only 2.64x of
   sequential across 4 slots, consistent with CPU plus GC/allocator pressure
   rather than render-slot saturation alone. Any meaningful single-render
   improvement must reduce JS/Goja work or avoid re-rendering this page for
   cacheable requests; micro-optimizing Go glue alone has <1% headroom at this
   page size.
2. **Caching removes the render bottleneck for repeatable public requests.**
   A direct `ResponseCache` hit is 3.488 µs/op and 7,088 B/op / 36 allocs/op
   versus 168.39 ms/op and 96.8 MB / 2.13M allocs/op for the pooled uncached
   page: ~48,300x faster in the benchmark (report p50 comparison 48,853.5x;
   3.4 µs vs 166.9 ms). The hit path does not touch a VM. Cache misses still
   pay the full render plus about 1.05 MB/op to copy the response into the
   cache entry. The Site-hosted path adds ~178 ns and 593 B over a direct cache
   hit, passes lifecycle/privacy/coalescing/SWR tests, and scales to 592k
   requests/s on 4 parallel workers with no lock-collapse regression; lock
   splitting was not needed at this stage.
3. **Render alternatives change the cost profile substantially.** Plain string
   markup is ~10.9x faster than React for this listing and uses ~3.9x fewer
   allocation bytes; Preact is ~1.9x faster with ~7.6% fewer allocation bytes;
   paginating the React slice to 100 items is ~8.6x faster with ~10x smaller
   HTML and ~8.3x fewer allocation bytes while keeping React component code.
   Streaming cuts TTFB to ~0.6 ms but increases total wall time ~1.5x and
   allocations ~1.66x because of streaming renderer and chunk/flush overhead.
4. **Bootstrap serialization and document assembly are the second render
   cost.** `serialize` takes 5.575 ms p50 (~3.3% of JS time) and grows the
   response from 299 KB of React markup to 498 KB because the full 1,000-item
   payload is re-stringified and escaped into the hydration script. This is
   small next to rendering today, but scales with payload size and affects
   HTML transfer; pagination reduces it to 0.389 ms.
5. **The in-process data path is fast but allocation-heavy.** `fetch` + `text`
   + `parse` totals ~1.86 ms p50 (~1.1% of JS time) for 198.7 KB of JSON, so
   the subrequest and JSON path is not the primary 1000-item bottleneck.
   Still, `parse` allocates ~2.18 MB and 39,970 Go allocations per render, and
   the `fetch` stage allocates ~0.76 MB and 2,142 allocations for a 198.7 KB
   response (~3.8x the response size), pointing to repeated body copies and
   response construction in the JS/Go fetch bridge. That matters more for
   larger payloads or API-heavy pages (and remains unchanged by `?limit=100`
   because slicing happens after JSON parse).
6. **Fresh vs pooled VMs are indistinguishable at this page size.** Both are
   ~167-168 ms/op; the ~160 ms render dominates VM setup/disposal. Pooling
   still saves about 1.48 MB and ~18,053 allocations per render in this fixture
   (`FullPooled` vs `FullFresh`) and avoids unnecessary VM churn. Pooled
   steady-state heap stayed flat within noise (+89 KiB after 165 renders,
   excluding the retained cache entry warmed before the baseline).
7. **The Go HTTP/SSR envelope is not the bottleneck.** Wall time minus
   JS-observed total is ~0.35 ms p50 on the full stage (response
   read/extraction and request/VM bookkeeping), and adapter functions are
   absent from the top CPU and allocation profiles. Admission/queueing and
   overload behavior should still be evaluated with concurrent sustained-load
   tests separately.

## Candidate improvements and follow-up outcomes

The original candidates were updated by the two follow-up sections above:

1. **Wire the cached path into public 1000-item page hosting — done.** See
   [Cached public Site hosting](#cached-public-site-hosting-follow-up-item-1).
   Warm Site hits take ~3.7 µs (discard writer) and ~40.9 µs (buffered
   recorder), with explicit public policy, privacy bypasses, invalidation,
   coalescing, SWR, and hit-ratio accounting. No cache lock splitting is
   warranted yet. Remaining production work: exercise multi-entry eviction/
   invalidation-during-in-flight races and PocketBase adapter hooks under real
   traffic, and measure real network writer throughput.
2. **Reduce React render work for large lists — done.** See
   [Render alternatives](#render-alternatives-follow-up-item-2). Pagination
   (`?limit=100`) and plain markup give the largest wins; Preact is a moderate
   component-preserving option; streaming optimizes TTFB but adds total cost.
   Next step if plain templating is adopted: replace per-field regex escaping
   with a single-pass escaper (the plain profile attributes ~30-34% of
   cumulative allocation space to `stringproto_replace`/`newRegexpObject`), and
   consider pushing the page limit into the API loader to cut parse/transfer
   cost too.
3. **Investigate Goja allocation sources in the render path.** The pprof
   hotspots point at property writes (`baseObject._put`), property iteration
   (`recursivePropIter.next`, `objectPropIter.next`, `enumerateRecursive`),
   array growth (`arrayObject.expand`), and string concatenation. Isolate which
   JSX/React patterns create those operations (object spreads, props cloning,
   iteration helpers) or evaluate a narrower renderer; track B/op, allocs/op,
   and 4-slot parallel scaling efficiency.
4. **Shrink or reuse the hydration bootstrap.** Reuse the already-fetched raw
   JSON or avoid a second full `JSON.stringify` + multi-pass escaping when
   possible, or serialize only hydration-critical fields. Target the
   `serialize` phase and page bytes without changing client hydration.
5. **Trim copies and allocations in the fetch response bridge.** The fetch
   stage's allocation-to-payload ratio is ~3.8x for a buffered subresponse;
   profile `fetch`/`text`/`parse` stages directly and reduce redundant
   `ArrayBuffer`/`Uint8Array` conversion and cloning. This is secondary for a
   single 199 KB fetch but helps larger or multi-fetch pages.
6. **Revisit parallel/GC tuning after allocation work.** Re-measure
   `FullParallel` throughput, heap delta, `VMCreations`/`VMRecycles`, and
   cached-site scaling; assess GC and pool settings only after reducing
   allocation pressure, since tuning around ~97 MB/op allocations is treating
   the symptom.

## Limitations

- This is a synthetic, deterministic fixture without database, network, or
  authentication work. The API handler writes pre-serialized JSON.
- Measurements are completion times to discard/buffer writers, not real network
  clients, browser hydration, or sustained production traffic. The shared host
  adds run-to-run variation.
- The Site cache tests use one warm entry, a fake clock for SWR, a held first
  render for deterministic coalescing, and exact-key invalidation. They do not
  cover multi-entry eviction pressure, invalidation during an in-flight render,
  or PocketBase adapter hooks; those remain covered by the core cache and
  adapter tests.
- Streaming correctness is checked for complete item count, bootstrap markup,
  Suspense fallback presence, multiple writes, and flushes; no browser
  hydration test is run for the streaming variant.
- Preact/plain variants intentionally share the payload/document contract but
  their markup is not byte-identical to React (489,913 vs 497,929 bytes).
- `mem.pprof` and variant allocation profiles include bundle compilation and VM
  warmup; use the `-benchmem` figures for per-render allocation rates and pprof
  shares for attribution. The direct cache report warms the cache before its
  heap/stats baseline, so the retained 497,929-byte cached body is included in
  both before and after heap samples; cached-miss benchmarks use unique URLs and
  retain their few entries until cleanup.
- The full-page profile does not exercise outbound network fetch or sustained
  overload (`ErrBusy`/timeout) paths; pair it with `PERFORMANCE-BASELINE.md`
  and consumer burst tests for those concerns.
