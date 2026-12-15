# Profiling a 1000-item page

This page describes a repeatable profiling setup for a large SSR page: a React
19 listing page that fetches 1,000 items from a Go API, parses the JSON, renders
the list with `renderToString`, and returns a document with a hydration
bootstrap. It records phase timings, Go allocations, CPU profiles, VM lifecycle
counts, cached-path responses, and parallel throughput so render-pipeline
bottlenecks can be compared before and after future changes.

The setup is a measurement harness for follow-up optimization work. It does not
change renderer behavior or claim production capacity.

## Workload and files

- `examples/ssr-fixtures/src/items-1000.tsx`: React 19 fixture built as
  `dist/items-1000.cjs` by `examples/ssr-fixtures/build.mjs`.
- `examples/ssr-fixtures/items_1000_test.go`: correctness tests,
  `BenchmarkItems1000*` benchmarks, and the `TestProfileItems1000` report.
- `scripts/profile-1000-items.sh`: builds the fixture if needed, runs the
  report and benchmarks, collects CPU/allocation profiles, and writes pprof top
  reports.

The API returns 1,000 deterministic items with seven fields each. The payload
is 198,668 bytes of JSON. The full response is 497,929 bytes of HTML (a 2.50x
output amplification): 299,045 bytes of React markup plus a
`__PB_SSR_DATA__` hydration script containing the serialized payload.

The fixture supports a `?stage=` query parameter so the same bundle can isolate
pipeline work. Each response includes a standard `Server-Timing` header with
the JavaScript-observed durations:

| Stage | Work performed | Response body |
| --- | --- | --- |
| `fetch` | In-process `fetch('/api/items')`, including Go handler and JS `Response` construction | `ok` |
| `text` | `fetch` plus `await res.text()` (UTF-8 decoding) | text length |
| `parse` | `text` plus `JSON.parse` | item count |
| `render` | `parse` plus React `renderToString` | React markup |
| `full` | `render` plus bootstrap JSON serialization, escaping, and document assembly | complete page |

`Server-Timing` phases are `fetch`, `text`, `parse`, `render`, `serialize`
(full stage only), and `total`. All durations are in milliseconds and come from
`performance.now()` inside the Goja VM. They exclude Go VM checkout/reset and
response draining, which are visible in the benchmark and report wall times.

Cached comparisons wrap the same renderer in `pbssr.ResponseCache` with a
one-hour TTL, warm one full-page entry, and then measure `CacheHit` responses
through `FetchWithStatus`. Cache-miss benchmarks use unique request URLs to
force `CacheMiss` through both pooled and fresh renderer modes. The correctness
test verifies that cached responses match rendered bytes and that cache stats
record one miss followed by one hit for both modes. The fixture sets a 10 s
`RenderTimeout` so `-race` and loaded hosts can still finish the 1,000-item
render; steady-state profiling remains far below the default 3 s limit.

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
| `PBSSR_PROFILE_ITERS` | `30` | Measured iterations per stage in the report |
| `PBSSR_PROFILE_WARMUP` | `3` | Warmup iterations per stage |
| `PBSSR_PROFILE_BENCHTIME` | `500ms` | `go test -benchtime` |
| `PBSSR_PROFILE_BENCH_COUNT` | `3` | `go test -bench -count` |
| `PBSSR_PROFILE_CPU_RUNS` | `20` | Iterations in the CPU profile run |
| `PBSSR_PROFILE_MEM_RUNS` | `10` | Iterations in the allocation profile run |
| `PBSSR_PROFILE_MEM_RATE` | `65536` | `runtime.MemProfileRate` for the allocation profile |
| `PBSSR_PROFILE_REBUILD` | `0` | Set to `1` to rebuild the fixture bundle before running |

The script writes under the profile directory:

- `report.txt`: phase medians/p95s and wall times by stage, cached-hit wall
  times and cache stats, payload sizes, runtime stats, and post-GC heap delta.
- `benchmarks.txt`: `BenchmarkItems1000FullPooled`,
  `BenchmarkItems1000FullFresh`, `BenchmarkItems1000FullParallel`,
  `BenchmarkItems1000FullCachedHit`, `BenchmarkItems1000FullCachedHitParallel`,
  `BenchmarkItems1000FullCachedMissPooled`, `BenchmarkItems1000FullCachedMissFresh`,
  and `BenchmarkItems1000StagesPooled/{fetch,text,parse,render}` with `-benchmem`.
- `cpu.pprof` and `cpu-top.txt` / `cpu-cum.txt`: CPU profile of the pooled full
  page and pprof flat/cumulative tops.
- `mem.pprof` and `alloc-space.txt` / `alloc-objects.txt`: allocation profile
  by bytes and object count.
- `ssrfixtures-items1000.test`: the compiled test binary used for pprof.

For a quick run without profiles, or to inspect one piece directly:

```sh
cd pbssr/examples/ssr-fixtures
PBSSR_PROFILE_ITEMS=1 go test -count=1 -cpu=4 -run '^TestProfileItems1000$' -v .
go test -run '^$' -cpu=4 -bench '^BenchmarkItems1000' -benchmem -benchtime=500ms -count=3 .
```

`TestItems1000Page` is the regular correctness check; it verifies the rendered
page contains 1,000 item markers, the bootstrap script, and all expected
`Server-Timing` phases. `TestItems1000CachedPath` verifies both pooled and fresh
renderer modes store a miss and serve an identical `CacheHit` on the second
request with the expected `CacheStats`.

## Indicators to watch

Use these signals when evaluating a future optimization:

| Indicator | Where | Why it matters |
| --- | --- | --- |
| `ns/op`, report wall p50/p95 | Benchmarks, `report.txt` | End-to-end render latency including Go overhead and body draining |
| `fetch`, `text`, `parse`, `render`, `serialize`, `total` | `Server-Timing`, `report.txt` | Attributes time to pipeline stages without guesswork |
| `json-B`, `page-B` / `body-B` | Benchmarks | Tracks input/output size and amplification as fixtures change |
| `B/op`, `allocs/op` (`-benchmem`) | Benchmarks | Allocation pressure is a first-class SSR cost in Goja; it drives GC and parallel contention |
| `alloc_space`, `alloc_objects` pprof tops | `mem.pprof` | Finds the Goja/JS operations responsible for allocation churn |
| `cpu` flat/cumulative pprof tops | `cpu.pprof` | Separates JS interpreter work from Go runtime/GC and adapter overhead |
| Parallel `ns/op` throughput vs sequential | `FullParallel` vs `FullPooled` | Shows scaling efficiency across render slots |
| Cached hit `ns/op`, report `cached-hit` wall, cached/uncached ratio | `FullCachedHit`, `report.txt` | Measures the warm `ResponseCache` path and how much of the render cost caching removes |
| Cached hit parallel throughput | `FullCachedHitParallel` | Shows whether shared-cache hits scale under concurrent readers or serialize on cache state |
| Cache `CacheHit`/`CacheMiss` status, `Hits`/`Misses`/`Entries`/`Bytes` | `TestItems1000CachedPath`, `report.txt`, `CacheStats` | Verifies the cached path actually hits and tracks retained cache body bytes |
| Cached miss vs uncached `ns/op`, `B/op`, `allocs/op` | `FullCachedMissPooled`/`Fresh` vs `FullPooled`/`Fresh` | Isolates cache store/read overhead on misses |
| Fresh vs pooled `ns/op`, `B/op`, `allocs/op` | `FullFresh` vs `FullPooled` | Shows VM lifecycle cost at this page size |
| `heap-delta-B`, `VMCreations`, `VMRecycles`, `IdleVMs` | `report.txt`, `Renderer.Stats()` | Detects retained heap growth and recycling behavior |
| `err` / `ErrBusy` / timeout counts | Host load tests | Admission pressure is separate from render cost |

## Measured baseline (2026-12-15)

Environment: Apple M3, 8 physical and 8 logical CPUs, macOS 14.6.1 (Darwin
23.6.0), Go `go1.27.4 darwin/arm64`, benchmark/report `GOMAXPROCS` 4 via
`-cpu=4`. Fixture built with Node 24.18.0 and pnpm 11.9.0. The shared host had
load averages of 2.84, 2.74, and 2.69 during the cached-path run and Paseo,
Firefox, WindowServer, and an editor process were active; treat run-to-run
variation as part of the measurement. Host and fixture compilation happen
before the timed loops.

### Phase report (`TestProfileItems1000`, 30 iterations per stage, 3 warmups, plus 30 cached hits)

| Stage | Wall p50 (ms) | Wall p95 (ms) | fetch p50 | text p50 | parse p50 | render p50 | serialize p50 | JS total p50 |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| `fetch` | 0.129 | 0.303 | 0.061 | — | — | — | — | 0.061 |
| `text` | 0.762 | 1.846 | 0.052 | 0.587 | — | — | — | 0.638 |
| `parse` | 1.778 | 2.765 | 0.053 | 0.585 | 1.055 | — | — | 1.702 |
| `render` | 163.795 | 165.854 | 0.113 | 0.596 | 1.079 | 159.682 | — | 161.623 |
| `full` | 168.760 | 175.840 | 0.113 | 0.596 | 1.099 | 160.991 | 5.494 | 168.419 |

The full stage's wall mean was 170.030 ms, min 165.865 ms, p95 175.840 ms, and
max 187.839 ms. The report ran 165 measured renders on 4 warm pooled VMs:
`VMCreations=0`, `VMRecycles=0`, `IdleVMs=4`, and post-GC `HeapAlloc` delta was
`+91,800 B` (~90 KiB, process-wide noise included). The cache entry was warmed
before the heap/stats baseline and retained its 497,929-byte body throughout.

Cached-hit report line (warm entry, 30 iterations):

| Path | Wall p50 | Wall p95 | Body | Cache stats | Full vs cached p50 |
| --- | ---: | ---: | ---: | --- | ---: |
| `cached-hit` | 0.0053 ms (5.3 µs) | 0.0123 ms (12.3 µs) | 497,929 B | 30 hits, 1 miss, 1 entry, 497,929 B | 31,644.5x |

The cached-hit report values include `time.Now`/status/body-drain overhead in
the report loop; the benchmark below is the cleaner `ns/op` comparison. Cached
hit wall mean was 0.0079 ms, min 0.0037 ms, max 0.0439 ms.

### Benchmarks (median of 3 runs, `-benchtime=500ms`, `-cpu=4`)

| Benchmark | Median ns/op | B/op | allocs/op | `json-B` | `page-B` / `body-B` |
| --- | ---: | ---: | ---: | ---: | ---: |
| `BenchmarkItems1000FullPooled` | 167,903,805 (167.90 ms) | 96,834,296 | 2,130,089 | 198,668 | 497,929 |
| `BenchmarkItems1000FullFresh` | 167,228,403 (167.23 ms) | 98,313,573 | 2,148,114 | 198,668 | 497,929 |
| `BenchmarkItems1000FullParallel` | 65,791,828 (65.79 ms/op) | 96,797,188 | 2,129,835 | — | — |
| `BenchmarkItems1000FullCachedHit` | 3,272 (0.003272 ms) | 7,088 | 36 | 198,668 | 497,929 |
| `BenchmarkItems1000FullCachedHitParallel` | 3,924 (0.003924 ms/op) | 7,088 | 36 | 198,668 | 497,929 |
| `BenchmarkItems1000FullCachedMissPooled` | 167,982,208 (167.98 ms) | 97,881,669 | 2,130,155 | 198,668 | 497,929 |
| `BenchmarkItems1000FullCachedMissFresh` | 179,630,306 (179.63 ms) | 99,355,797 | 2,148,159 | 198,668 | 497,929 |
| `BenchmarkItems1000StagesPooled/fetch` | 181,690 (0.182 ms) | 758,558 | 2,058 | 198,668 | 2 |
| `BenchmarkItems1000StagesPooled/text` | 1,007,197 (1.007 ms) | 970,057 | 2,193 | 198,668 | 6 |
| `BenchmarkItems1000StagesPooled/parse` | 2,056,318 (2.056 ms) | 2,177,911 | 39,889 | 198,668 | 4 |
| `BenchmarkItems1000StagesPooled/render` | 181,028,764 (181.03 ms) | 90,438,269 | 2,097,130 | 198,668 | 299,045 |

Parallel uncached `ns/op` is throughput-normalized: 15.20 renders/s versus
5.96 renders/s sequential, a 2.55x throughput gain on 4 slots/4 logical CPUs.
Cached hits run at 305,623 hits/s sequential (3.272 µs/op) and 254,842 hits/s
in the 4-way parallel benchmark (3.924 µs/op): ~51,315x faster than the
uncached pooled render sequentially and ~16,766x higher throughput than uncached
parallel renders. Cached allocations drop from 96.8 MB to 7.1 KB per response
and from 2.13M to 36 allocations. Parallel cached hits are slightly slower than
sequential in this discard-sink benchmark, consistent with contention on the
shared cache lock/header clone around a very short critical section.

Cached misses with a pooled renderer are within noise of uncached pooled renders
(167.98 ms vs 167.90 ms) and add about 1.05 MB/op for reading/copying the
response body into the cache entry. The fresh cached-miss benchmark measured
179.63 ms vs 167.23 ms uncached fresh in this run, with the same ~1.04 MB/op
extra allocation; the fresh timing difference varied across runs on the shared
host.

### Profile hotspots

`cpu.pprof` from the 20-iteration pooled full-page run (3.83 s wall, 4.18 s
sampled CPU):

- `goja.(*vm).run` is the largest application frame: 14.83% flat and 53.11%
  cumulative CPU. `Renderer.Fetch` accounts for 52.87% cumulative CPU.
- Most remaining samples are Go runtime memory and scheduler work rather than
  adapter code: `runtime.madvise` 14.11% flat, `runtime.pthread_cond_wait`
  9.33%, `runtime.pthread_cond_signal` 8.85%, `runtime.usleep` 3.83%, followed
  by `mallocgc`, map lookups, GC scanning, and `kevent`. The profile is
  consistent with ~97 MB of allocations per render driving GC/reclamation work.
- Direct `pbssr` HTTP/fetch adapter frames do not appear in the top flat CPU
  list; their total wall contribution is also under 0.5% in the phase report.

`mem.pprof` from the 10-iteration pooled run includes fixture compilation and
VM warmup, so its absolute total (1,068.71 MB allocated across setup + renders)
exceeds `10 × 96.8 MB`; the per-op figures above come from `-benchmem`.
Allocation attribution is concentrated in Goja's object, property, array, and
string machinery (top 30 nodes are 93.28% of sampled allocation space):

| Allocation site | Flat space share | Flat allocation count share |
| --- | ---: | ---: |
| `goja.(*baseObject)._put` | 26.95% | 11.98% |
| `goja.(*recursivePropIter).next` | 11.40% | 12.24% |
| `goja.(*arrayObject).expand` | 8.01% | — |
| `goja.newBaseObjectObj` | 6.73% | 3.32% |
| `goja.asciiString.utf16Runes` | 4.67% | 0.69% |
| `goja.(*concatString).writeTo` | 4.20% | — |
| `goja.(*Runtime).newArray` | 3.79% | 1.89% |
| `goja.(*baseObject).init` | 3.48% | 4.00% |
| `goja.intToValue` | 2.91% | 10.05% |
| `goja.(*concatString).Concat` | 2.68% | 3.08% |
| `goja.stringValueFromRaw` | 2.80% | 9.66% |
| `goja.(*objectPropIter).next` | 2.73% | 9.40% |

Cumulatively, property enumeration paths are especially expensive:
`enumerableIter.next` is 17.91% of allocation space and 33.15% of allocation
count, and `recursivePropIter.next` cumulatively accounts for 17.74% of space
and 32.59% of allocations. React's element/component rendering during
`renderToString` exercises this Goja machinery for every item: the `render`
stage alone allocates about 90.4 MB and 2.097 million Go allocations for 1,000
items (~2,097 allocations per item).

## Bottleneck findings

1. **React `renderToString` inside Goja is the wall-clock and allocation
   bottleneck.** The `render` stage takes 160.991 ms p50 of the full stage's
   168.419 ms JS total (95.6%), and accounts for ~90.4 MB of the ~96.8 MB
   allocated per full page. Parallel throughput reaches only 2.55x of
   sequential across 4 slots, consistent with CPU plus GC/allocator pressure
   rather than render-slot saturation alone. Any meaningful single-render
   improvement must reduce JS/Goja work or avoid re-rendering this page for
   cacheable requests; micro-optimizing Go glue alone has <1% headroom at this
   page size.
2. **The cached path removes the render bottleneck for repeatable public
   requests.** A warm `ResponseCache` hit is 3.272 µs/op and 7,088 B/op / 36
   allocs/op versus 167.90 ms/op and 96.8 MB / 2.13M allocs/op for the pooled
   uncached page: ~51,315x faster and ~13,700x less allocation in the benchmark
   (the report's p50 comparison is 31,644.5x; 5.3 µs vs 168.8 ms). The hit path
   does not touch a VM at all. Cache misses still pay the full render plus about
   1.05 MB/op to copy the response into the cache entry, and pooled cached
   misses match uncached pooled timing within noise. Parallel cached hits were
   slightly below sequential throughput (254,842 vs 305,623 hits/s) on the
   discard sink, pointing at shared cache-lock/header-clone contention for very
   short critical sections.
3. **Bootstrap serialization and document assembly are the second render cost.**
   `serialize` takes 5.494 ms p50 (~3.3% of JS time) and grows the response from
   299 KB of React markup to 498 KB because the full 1,000-item payload is
   re-stringified and escaped into the hydration script. This is small next to
   rendering today, but scales with payload size and affects HTML transfer.
4. **The in-process data path is fast but allocation-heavy.** `fetch` + `text`
   + `parse` totals ~1.81 ms p50 (~1.1% of JS time) for 198.7 KB of JSON, so the
   subrequest and JSON path is not the primary 1000-item bottleneck. Still,
   `parse` allocates ~2.18 MB and 39,889 Go allocations per render, and the
   `fetch` stage allocates ~0.76 MB and 2,058 allocations for a 198.7 KB response
   (~3.8x the response size), pointing to repeated body copies/response
   construction in the JS/Go fetch bridge. That matters more for larger
   payloads or API-heavy pages.
5. **Fresh vs pooled VMs are indistinguishable at this page size.** Both are
   ~167 ms/op; the 160 ms render dominates VM setup/disposal. Pooling still
   saves about 1.48 MB and ~18,025 allocations per render in this fixture
   (`FullPooled` vs `FullFresh`) and avoids unnecessary VM churn. Pooled
   steady-state heap stayed flat within noise (+90 KiB after 165 renders,
   excluding the retained cache entry that was warmed before the baseline).
6. **The Go HTTP/SSR envelope is not the bottleneck.** Wall time minus JS-observed
   total is ~0.34 ms p50 on the full stage (response read/extraction and
   request/VM bookkeeping), and adapter functions are absent from the top CPU
   and allocation profiles. Admission/queueing and overload behavior should
   still be evaluated with concurrent sustained-load tests separately.

## Candidate improvements for a follow-up session

Ranked by likely impact on this workload; verify each with the same report,
benchmarks, profiles, and correctness test:

1. **Wire the cached path into public 1000-item page hosting.** This harness
   already measures the mechanism directly: a warm `ResponseCache` hit is
   ~3.3 µs/op versus ~168 ms/op and cuts allocations from 96.8 MB to 7.1 KB.
   Follow up through a `Site`/consumer route with explicit public classification
   and data invalidation, then measure cache hit ratio, stale-while-revalidate,
   coalesced misses, invalidation hooks, and real response-writer throughput.
   Also check shared-cache lock contention under high-QPS concurrent hits before
   deciding whether lock splitting is worthwhile. Keep privacy rules explicit.
2. **Reduce React render work for large lists.** Compare the same 1,000-item
   fixture rendered with Preact or a plain string-template component, test
   paginating SSR to a smaller initial slice, and measure whether streaming
   changes time-to-first-byte independently of total compute. Capture the
   `render` Server-Timing phase and allocation profile before/after.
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
   `FullParallel` throughput, heap delta, and `VMCreations`/`VMRecycles`;
   assess GC and pool settings only after reducing allocation pressure, since
   tuning around ~97 MB/op allocations is treating the symptom.

## Limitations

- This is a synthetic, deterministic fixture without database, network, or
  authentication work. The API handler writes pre-serialized JSON.
- Measurements are completion times to a discard/read loop, not network
  time-to-first-byte, streaming delivery, or real client hydration.
- The host was shared during measurement. Compare changes on the same host with
  comparable load and repeat runs; do not treat these numbers as release gates.
- `mem.pprof` includes bundle compilation and VM warmup; use the `-benchmem`
  figures for per-render allocation rates and pprof shares for attribution.
- The cache comparison uses one warm `ResponseCache` entry with a one-hour TTL
  and benchmarks hits to a discard sink; it does not cover invalidation,
  stale-while-revalidate, coalesced misses, eviction, Site/PocketBase adapters,
  or network/body-write costs. The report warms the cache before its heap/stats
  baseline, so the retained 497,929-byte cached body is included in both before
  and after heap samples; cached-miss benchmarks use unique URLs and retain
  their few entries until cleanup.
- The full-page profile does not exercise outbound network fetch or sustained
  overload (`ErrBusy`/timeout) paths; pair it with `PERFORMANCE-BASELINE.md`
  and consumer burst tests for those concerns.
