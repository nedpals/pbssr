# Node.js SSR sidecar vs PBSSR (Goja)

Measured 2026-12-18 on an Apple M3 host. This report records a reproducible
local benchmark comparing a single Go PBSSR binary with a Go JSON API plus a
Node.js HTTP SSR sidecar. Both paths use the same deterministic item payloads
and render React 19 (`renderToString`), Preact 10
(`preact-render-to-string`), and a plain JavaScript string template.

## Environment and reproduction

- Hardware: Apple M3, 8 physical CPUs and 8 logical CPUs.
- OS and architecture: macOS 14.6.1 (Darwin 23.6.0), arm64.
- Go: `go1.27.0 darwin/arm64` (module-selected toolchain), `GOMAXPROCS=4`.
- Node: `v24.18.0`. pnpm: `11.9.0`.
- Git base SHA: `f08206fabd0c68ab585011ae80248b89cce0f41d`.
- Fixture payloads: 20 items (3,991 bytes JSON) and 1,000 items (198,668 bytes
  JSON). Rendered HTML sizes:
  - 20 items: React 10,257 bytes, Preact and plain 10,081 bytes.
  - 1,000 items: React 497,929 bytes, Preact and plain 489,913 bytes.
- Workload settings: 5 warmup iterations and 30 measured iterations per cell.
  The allocation benchmark uses `-benchtime=10x`.
- Dates and host: this is a single run on a shared host; load averages observed
  immediately after the run were 1.93, 2.23, and 2.52. Treat run-to-run
  variation as part of the measurement.

From the repository root:

```sh
cd pbssr
./scripts/bench-node-vs-goja.sh
```

The script accepts these environment overrides:

| Variable | Default | Effect |
| --- | --- | --- |
| `PBSSR_BENCH_ITERS` | `30` | Measured iterations per cell |
| `PBSSR_BENCH_WARMUP` | `5` | Warmup iterations per cell |
| `PBSSR_BENCH_ALLOC_TIME` | `10x` | `go test -benchmem` benchtime |
| `PBSSR_BENCH_GOMAXPROCS` | `4` | `GOMAXPROCS` for Go processes |
| `PBSSR_BENCH_REBUILD` | `0` | Set to `1` to rebuild fixture bundles |
| `PBSSR_BENCH_OUT` | `pbssr/.profiles/node-vs-goja` | Output directory |

The harness builds three `CGO_ENABLED=0` binaries from
`pbssr/examples/ssr-fixtures/`:

- `cmd/bench-pbssr-server`: one Go process serving both `/api/items` in-process
  and `/render` through PBSSR. `-mode` selects fresh VMs, a warmed
  `pbssr.PoolConfig{MaxIdle: 4, Warmup: 2}` pool, or a warmed
  `pbssr.ResponseCache` hit path.
- `cmd/bench-go-api`: a Go process serving only the JSON API for the Node
  sidecar.
- `cmd/bench-node-vs-goja`: the HTTP benchmark client and process orchestrator.

The Node sidecar (`examples/ssr-fixtures/bench-node-sidecar.mjs`) is a real
`http.createServer` process. It receives each HTTP request from the Go
benchmark client and fetches `/api/items` from the Go API process over
`127.0.0.1` loopback. For every renderer and page size, the harness compares
the response body byte-for-byte against the PBSSR fresh-VM response and fails
on any mismatch. Cache measurements also require the `X-Bench-Cache: HIT`
header on every measured request.

Latency includes localhost HTTP for all modes. The Node path also includes the
loopback API fetch from the sidecar to the Go API process. PBSSR fetches the
JSON API in process through its Go handler. Go allocations come from the
in-process `BenchmarkNodeVsGojaAllocs` subtests in
`examples/ssr-fixtures/node_vs_goja_bench_test.go`, run with `-benchmem`.
Process RSS uses `ps -o rss= -p PID` on macOS and Linux. Idle RSS is sampled
after all warmup cells and a 100 ms settle. Active/peak RSS is the highest
sample taken after each measured cell and after the loop. The Node stack RSS
is the sum of the Go API process and the Node sidecar process.

## 20-item workload

| Renderer | Mode | p50 (ms) | p95 (ms) | B/op | allocs/op |
| --- | --- | ---: | ---: | ---: | ---: |
| React 19 | PBSSR fresh | 4.762 | 6.168 | 3,643,303 | 63,288 |
| React 19 | PBSSR pooled | 3.545 | 5.539 | 2,099,028 | 44,073 |
| React 19 | PBSSR cache hit | 0.083 | 0.149 | 1,776 | 24 |
| React 19 | Node sidecar | 2.128 | 2.377 | n/a | n/a |
| Preact 10 | PBSSR fresh | 2.551 | 2.964 | 2,923,814 | 42,605 |
| Preact 10 | PBSSR pooled | 1.749 | 2.856 | 2,026,246 | 31,234 |
| Preact 10 | PBSSR cache hit | 0.075 | 0.121 | 1,776 | 24 |
| Preact 10 | Node sidecar | 1.739 | 1.803 | n/a | n/a |
| Plain JS | PBSSR fresh | 0.920 | 1.385 | 1,498,300 | 19,380 |
| Plain JS | PBSSR pooled | 0.457 | 0.812 | 667,472 | 8,549 |
| Plain JS | PBSSR cache hit | 0.068 | 0.113 | 1,776 | 24 |
| Plain JS | Node sidecar | 1.858 | 3.206 | n/a | n/a |

## 1,000-item workload

| Renderer | Mode | p50 (ms) | p95 (ms) | B/op | allocs/op |
| --- | --- | ---: | ---: | ---: | ---: |
| React 19 | PBSSR fresh | 165.347 | 172.417 | 98,347,044 | 2,149,034 |
| React 19 | PBSSR pooled | 168.097 | 175.055 | 96,810,560 | 2,129,841 |
| React 19 | PBSSR cache hit | 0.296 | 0.506 | 1,784 | 24 |
| React 19 | Node sidecar | 16.358 | 29.627 | n/a | n/a |
| Preact 10 | PBSSR fresh | 85.612 | 92.360 | 90,397,931 | 1,426,302 |
| Preact 10 | PBSSR pooled | 86.323 | 93.381 | 89,473,326 | 1,414,832 |
| Preact 10 | PBSSR cache hit | 0.265 | 0.634 | 1,784 | 24 |
| Preact 10 | Node sidecar | 4.279 | 4.587 | n/a | n/a |
| Plain JS | PBSSR fresh | 14.689 | 15.237 | 25,563,225 | 309,728 |
| Plain JS | PBSSR pooled | 14.786 | 16.633 | 24,733,128 | 298,898 |
| Plain JS | PBSSR cache hit | 0.270 | 0.425 | 1,784 | 24 |
| Plain JS | Node sidecar | 3.152 | 3.421 | n/a | n/a |

The allocation benchmark reports Go allocations only for PBSSR modes. Node
sidecar rows show `n/a` because the sidecar runs in V8 and the measurement is
not a Go allocation metric. Cached hits allocate 1,776 to 1,784 bytes and 24
objects per response for every renderer and page size because the cache serves
the buffered response without acquiring a VM.

## Process RSS

These are process-level samples from the single run. Each PBSSR mode ran in its
own process across all six renderer and page-size cells. The Node stack ran as
one Go API process plus one Node sidecar process across the same cells.

| Mode | Process(es) | Idle RSS (KB) | Idle RSS (MB) | Active/peak RSS (KB) | Active/peak RSS (MB) |
| --- | --- | ---: | ---: | ---: | ---: |
| PBSSR fresh | `bench-pbssr-server` | 54,864 | 53.58 | 58,096 | 56.73 |
| PBSSR pooled | `bench-pbssr-server` | 71,952 | 70.27 | 72,736 | 71.03 |
| PBSSR cache hit | `bench-pbssr-server` | 65,856 | 64.31 | 73,296 | 71.58 |
| Node sidecar | `bench-go-api` + `node` | 173,600 | 169.53 | 269,872 | 263.55 |

Node stack components in the same run:

| Component | Idle RSS (KB) | Active/peak RSS (KB) |
| --- | ---: | ---: |
| `bench-go-api` | 9,824 | 10,336 |
| `node` sidecar | 163,776 | 259,536 |

The single PBSSR binary keeps idle RSS between 53.58 MB and 70.27 MB across
modes. The combined Go API and Node stack starts at 169.53 MB idle and reaches
263.55 MB active/peak. The pooled and cache processes include warmed Goja VMs,
which explains their higher idle RSS than the fresh-VM process.

## Deployable footprint

Sizes use 1 MB = 1,048,576 bytes. Go binaries are built with `CGO_ENABLED=0`.
The Node runtime dependency closure is the set of packages resolved from
`bench-node-sidecar.mjs`: `react`, `react-dom`, `scheduler`, `preact`, and
`preact-render-to-string`. Build and test dependencies in the shared fixture
`node_modules` tree are excluded.

| Deployment | Component | Bytes | MB |
| --- | --- | ---: | ---: |
| PBSSR single binary | `bench-pbssr-server` | 24,353,266 | 23.23 |
| Go API + Node sidecar | `bench-go-api` | 9,378,162 | 8.94 |
| Go API + Node sidecar | `node` executable | 120,965,360 | 115.36 |
| Go API + Node sidecar | Node runtime `node_modules` closure | 11,702,272 | 11.16 |
| Go API + Node sidecar | Combined | 142,045,794 | 135.47 |

The PBSSR single binary is 23.23 MB. The Go API plus Node executable plus
runtime dependencies total 135.47 MB, about 5.8x larger. External fixture
bundle files and the sidecar script are excluded from both binary footprints;
the sidecar script is a few kilobytes, and the PBSSR server reads its compiled
bundle files from `dist/`.

## Interpretation

- Node and V8 are faster per uncached React render. At 1,000 items, the Node
  sidecar serves React in 16.358 ms p50 versus 165.347 ms fresh and 168.097 ms
  pooled for PBSSR. Preact is 4.279 ms in Node versus 85.612 to 86.323 ms in
  PBSSR, and the plain template is 3.152 ms in Node versus 14.689 to 14.786 ms
  in PBSSR. Node wins the React 20-item case too: 2.128 ms versus 4.762 ms
  fresh and 3.545 ms pooled. At 20 items, PBSSR pooled is nearly equal to Node
  for Preact (1.749 versus 1.739 ms p50) and ahead for the plain template
  (0.457 versus 1.858 ms) because Node pays a loopback API fetch and a second
  HTTP hop per request.
- PBSSR wins on operational footprint and cached response cost. One 23.23 MB
  binary replaces a 135.47 MB Go API plus Node deployment, and one process
  replaces two supervised processes. Idle RSS is 53.58 to 70.27 MB versus
  169.53 MB combined, and active/peak RSS is 56.73 to 71.58 MB versus
  263.55 MB. The cache path serves every 1,000-item page in 0.265 to 0.296 ms
  p50 with 24 Go allocations, while the uncached Node React render takes
  16.358 ms p50.
- The in-process fetch model keeps the Go API handler inside the same binary
  and VM process. The Node sidecar models the alternative deployment: an
  external Go API process, a loopback JSON fetch, a separate Node runtime, and
  its own process lifecycle and memory overhead.

## Workload guidance

Use PBSSR for cached public pages, typical 10 to 100 item content and SEO
pages, and single-VPS or PocketBase deployments where one binary and one
process matter. Cached public responses skip Goja completely, and pages that
fit in the moderate uncached range stay within a few milliseconds with Preact
or a plain template. The cache hit path is the strongest PBSSR fit for large
pages that change infrequently.

Use a Node sidecar when the workload is dominated by high-churn uncached
React rendering, especially large personalized trees around 1,000 items and
above. V8 completes the React tree roughly 10x faster in this benchmark, and
the margin grows when that render cost dominates HTTP and data-fetch overhead.
Native Go templates are another fit for simple high-churn markup, since they
avoid both Goja and Node rendering costs; this harness does not measure that
option.

## Scope boundaries

- These are local synthetic measurements on one machine. The harness uses
  deterministic pre-serialized JSON with no database, authentication, browser
  hydration, or external network work.
- Latency is measured sequentially through localhost HTTP. The Node path adds
  a loopback API fetch and a second HTTP hop. The results show single-request
  latency, not multi-user throughput, queueing, or production capacity.
- Allocation numbers come from sequential in-process Go benchmarks with 10
  measured iterations. They measure Go allocations per operation, not retained
  memory or V8 heap behavior.
- RSS is sampled with `ps -o rss=` at startup/warmup and after measured cells.
  It is process-level high-water behavior for this run, not per-request memory
  attribution.
- Deployable footprint counts production runtime components. It excludes build
  tooling, dev dependencies, external application bundles, and operating system
  shared libraries.
- The host was shared during the run. Repeat the script on the same machine
  before comparing code changes, and compare release builds under comparable
  host load.
