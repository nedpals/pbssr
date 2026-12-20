# Matched Goja and Node SSR baseline (2026-12-20)

This report records the unchanged baseline for #278, measured before the
#276/#275/#284 changes at production source `bb9ba6b6` (`feat(pbssr):
pluggable CacheStore and independent pbssr/cache/redis module`). It covers the
matched shared-bundle SSR workload on Goja and Node.js.

The measurements used harness revision `bbdf4f93`, recorded in
[`matched-ssr-baseline/raw/environment.txt`](matched-ssr-baseline/raw/environment.txt).
That harness change touches fixture, benchmark, and report files only. The
branch was later rebased onto master after PRs #285 through #290 merged; the
equivalent harness commit on the rebased branch is `4c7ba0a9`. Running the
harness on current master measures the merged optimization code and does not
reproduce the historical numbers in this report. No production bootstrap or
escaping logic changed before the measured run. The post-merge rerun after PRs
#288 through #290 is recorded in [matched-ssr-rerun.md](matched-ssr-rerun.md).

Raw outputs and summaries are under
[`matched-ssr-baseline/raw/`](matched-ssr-baseline/raw/). Measurements were
taken in one window on a shared host. Another agent's #275 profiling window ran
before the sustained load started; load averages are recorded in
`environment.txt`. Run-to-run variation is part of the result.

## Environment and provenance

| Field | Value |
| --- | --- |
| Measurement window | 2026-12-20T01:48:59Z to 02:05:35Z |
| Production source | `bb9ba6b6`; pre-rebase harness `bbdf4f93`; rebased equivalent `4c7ba0a9` |
| Host | Apple M3, 8 logical CPUs, macOS 14.6.1 (Darwin 23.6.0), arm64 |
| Host load | 4.06 / 3.65 / 3.31 before; 2.36 / 2.97 / 3.40 after; shared host with Paseo, Firefox, WindowServer, and #275 profiling work in an adjacent window |
| Runtime versions | Go `go1.27.0 darwin/arm64`; Goja `v0.0.0-20261217183848-33019b5bd0fd`; Node `v24.18.0`; pnpm `11.9.0`; Redis server `8.10.1` |
| Lockfile hashes | `examples/ssr-fixtures/pnpm-lock.yaml` `33118fe6f0ddc9fa175e469142215b60a80f878dc1cfe9fcc3c907c006e048af`; fixtures `go.sum` `be022d8e8a14f03960dccb473917db4971a2e0b5f5994d5c44b8baeaffb100cd`; Redis `go.sum` `b24ca23912757dd2b5b2dc1691b7559db81009198775d304ea1b10d9b3b72422` |
| Production settings | Bundle define `process.env.NODE_ENV = "production"`; Node entry points require runtime `NODE_ENV=production`; Go server processes use `GOMAXPROCS=4` |

| Fixture package | Version |
| --- | --- |
| React / react-dom | 19.3.1 / 19.3.1 |
| Preact / preact-render-to-string | 10.29.8 / 6.8.3 |
| Svelte / @sveltejs/vite-plugin-svelte | 5.61.1 / 6.2.4 |
| SolidJS / vite-plugin-solid | 1.9.21 / 2.11.10 |
| Vue / @vue/server-renderer | 3.5.47 / 3.5.47 |
| Vite / esbuild / TypeScript | 6.4.6 / 0.25.12 / 5.9.3 |

## Method

### Shared sources, builds, and production settings

Both runtimes execute the same compiled fixture bundles produced by
`examples/ssr-fixtures/build.mjs`: esbuild browser-platform IIFE bundles for
React, Preact, precompiled Preact, Vue, plain, plain-fast, and streaming React,
and Vite SSR bundles for Svelte 5 and SolidJS. The Node sidecar loads each
built bundle directly, so app sources, component trees, build transforms,
framework versions, and bootstrap/escaping code are identical across runtimes.
`process.env.NODE_ENV` is defined as `"production"` at build time and both Node
entry points refuse to start unless the runtime environment sets
`NODE_ENV=production`. React, Preact,
preact-render-to-string, Svelte, Solid, Vue, Vite, esbuild, TypeScript, and Vite
plugin versions come from the committed lockfile and are listed in
`environment.txt`.

The Go API fixture and the PBSSR in-process Fetch handler share the same
`internal/benchfixture` payload builder. The Node sidecar fetches those exact
JSON bytes from the Go API process over loopback; the Node engine runner
preloads the same responses from the Go API once and serves them in memory.
Go and Node input tables are checked for matching byte counts and SHA-256
digests in the summary.

### Page cases and charsets

| Case | API `items` | Renderer `limit` | Rendered items | `data-total` | Purpose |
| --- | ---: | ---: | ---: | ---: | --- |
| `genuine-20` | 20 | none | 20 | 20 | Genuinely small input |
| `genuine-100` | 100 | none | 100 | 100 | Medium genuine input |
| `genuine-1000` | 1000 | none | 1000 | 1000 | Full catalog input |
| `limit-20` | 1000 | 20 | 20 | 1000 | Limited output after loading and parsing all 1,000 items |
| `limit-100` | 1000 | 100 | 100 | 1000 | Limited output after loading and parsing all 1,000 items |

`ascii` uses the standard deterministic catalog payload; `escape` uses the
existing deterministic escaping-heavy payload with literal `<`, `>`, `&`,
`</script><img ...>`, quotes, emoji, CJK, and accented UTF-8 in the API JSON.
Payload sizes are 3,991 / 19,768 / 198,668 bytes for 20 / 100 / 1,000 ASCII
items and 5,821 / 28,837 / 289,187 bytes for the escaping payload.

### Workload separation

- In-process engine: PBSSR `Renderer.Fetch` with the in-process API handler
  versus a direct Node call to the bundle's `fetch` entry with preloaded API
  responses. This includes fetch, text decode, JSON parse, render, bootstrap
  and document assembly, and full body drain without an HTTP listener or
  socket. Bundle `Server-Timing` phases separate fetch/text/parse, render, and
  serialize; Go `-benchmem` reports `B/op` and `allocs/op`. Node allocation
  counters are not compared.
- Real HTTP full response: one PBSSR server process with its in-process API
  versus a Go API process plus a Node HTTP sidecar. PBSSR avoids the extra
  loopback API hop; that deployment difference is inherent to the compared
  shapes and is discussed in the interpretation. Requests use fixed open-arrival
  rates (100 rps for 20-item cases, 50 rps for 100-item cases, 15 rps for
  1,000-item cases), a 2 s offered window, five sequential warmup requests, and
  three repeated runs. Every response is fully read; status, body byte count,
  and cache headers are checked. Errors and timeouts are counted. Latency and
  TTFB percentiles are nearest-rank over successful responses combined across
  runs; p99 for the 1,000-item 15 rps case is based on about 90 samples per
  mode and is coarse. CPU time and RSS are sampled every 50 ms with `ps` for the
  server stack (PBSSR process, or Go API plus Node process). Go processes use
  `GOMAXPROCS=4`. Server processes are restarted per variant, mode, and run;
  mode order reverses on even runs and variant order rotates to reduce drift.
- Warm cache hits: PBSSR `ResponseCache` in memory versus a Node sidecar
  response map, on the 1,000-item page at 100 rps for a 1 s window, three runs,
  five warmup requests (the first is a miss and later requests must return
  `X-Bench-Cache: HIT`). Cache bodies and HTTP transfer are fully drained.
- Streaming: React `renderToReadableStream` bundle served through PBSSR
  `ServeFetch` versus Node streaming response chunks. TTFB is measured at the
  first non-empty body read; the full streamed body is drained and compared
  with the buffered-page output. Cases cover genuine and limited pages.
- Large cache benchmark: Go benchmarks call `ResponseCache` with a
  deterministic 487,677-byte rendered catalog document and drain every body
  with `io.Copy(io.Discard)`. The Redis case warms an entry on replica A and
  measures hits on replica B through a real local Redis 8.10.1 server. This is
  a normal-path baseline only; it predates #288 and does not exercise
  corrupt-record recovery or generation-loss behavior.

### Output and semantic equivalence

The verification phase runs all nine variants (eight buffered plus `stream`),
five page cases, and two charsets, giving 90 paired requests. Each runtime
output is checked for the expected normalized catalog DOM projection
(`data-total`, `data-generated-at`, heading, item IDs, title, summary, and
`dl` label/value pairs), safe bootstrap script and decoded `__PB_SSR_DATA__`
payload, escaping safety on the escaping payload, and response size. Go and
Node outputs are then compared for byte equality, normalized DOM hash, and raw
bootstrap hash.

All 90 paired outputs passed every check: `bytes_equal`, `dom_equal`, and
`bootstrap_equal` were 90/90, each variant's DOM hash matched the expected
projection hash, and the phase took 3.93 s. For each case and charset all nine
variants produced one normalized DOM projection hash and one raw bootstrap
hash. Body bytes differ between frameworks because of hydration markers,
whitespace, and comments; `stream` uses the React Suspense shell and hidden
content segment. The streaming fixture renders `<title>Items</title>` rather
than `Items (N)`, which is the only intentional title difference.

| Variant | 20 ASCII | 100 ASCII | 1,000 ASCII | 20 escape | 100 escape | 1,000 escape | 20 limited | 100 limited |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| react | 10,257 | 49,839 | 497,929 | 17,500 | 85,720 | 856,010 | 10,261 | 49,841 |
| preact | 10,081 | 49,023 | 489,913 | 16,351 | 80,091 | 799,981 | 10,085 | 49,025 |
| preact-precompiled | 10,081 | 49,023 | 489,913 | 16,351 | 80,091 | 799,981 | 10,085 | 49,025 |
| vue-sfc | 10,097 | 49,039 | 489,929 | 17,218 | 84,318 | 842,008 | 10,101 | 49,041 |
| svelte | 10,294 | 49,956 | 498,946 | 15,964 | 78,024 | 779,014 | 10,298 | 49,958 |
| solid | 10,732 | 52,235 | 522,826 | 16,399 | 80,300 | 802,891 | 10,736 | 52,237 |
| plain | 10,081 | 49,023 | 489,913 | 17,202 | 84,302 | 841,992 | 10,085 | 49,025 |
| plain-fast | 10,081 | 49,023 | 489,913 | 17,202 | 84,302 | 841,992 | 10,085 | 49,025 |
| stream | 11,303 | 50,884 | 498,973 | 18,546 | 86,765 | 857,054 | 11,307 | 50,886 |

## Results

### In-process engine (Goja vs Node)

Node completed every in-process shared-bundle cell faster than Goja. At 1,000
ASCII items, Node p50 was 1.161 ms to 3.469 ms against 3.974 ms to 152.378 ms
for Goja (`node_to_go` 0.02x to 0.29x). On the 1,000-item escaping payload,
Node p50 was 5.241 ms to 8.405 ms against 21.442 ms to 208.327 ms for Goja.
Goja's bundle render phase accounts for most of the gap on React and Preact;
compiled frameworks reduce it, and plain-fast is closest at 3.974 ms versus
1.161 ms ASCII. At 1,000 ASCII items, Go allocations range from 7,971,725 B/op
and 62,172 allocs/op for plain-fast to 83,920,981 B/op for Preact and
1,565,892 allocs/op for React; the escaping payload raises B/op to the range
55,055,341 to 133,204,954.

#### 1,000 ASCII items

| Variant | Body B | Go p50 ms | Node p50 ms | Node/Go | Go render | Node render | Go serialize | Node serialize | Go B/op | Go allocs/op |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| react | 497,929 | 152.378 | 3.469 | 0.02x | 145.301 | 2.132 | 4.008 | 0.266 | 64,257,382 | 1,565,892 |
| preact | 489,913 | 90.601 | 2.707 | 0.03x | 84.659 | 1.341 | 3.811 | 0.267 | 83,920,981 | 1,348,644 |
| preact-precompiled | 489,913 | 20.408 | 1.592 | 0.08x | 14.985 | 0.363 | 3.309 | 0.266 | 22,910,558 | 227,248 |
| vue-sfc | 489,929 | 8.676 | 1.484 | 0.17x | 3.868 | 0.263 | 2.800 | 0.261 | 11,655,386 | 115,347 |
| svelte | 498,946 | 9.959 | 1.553 | 0.16x | 4.972 | 0.314 | 2.890 | 0.264 | 12,101,077 | 138,205 |
| solid | 522,826 | 13.928 | 1.611 | 0.12x | 8.754 | 0.333 | 3.155 | 0.262 | 15,049,154 | 215,957 |
| plain | 489,913 | 12.794 | 1.764 | 0.14x | 7.576 | 0.581 | 2.838 | 0.262 | 25,063,421 | 282,264 |
| plain-fast | 489,913 | 3.974 | 1.161 | 0.29x | 1.324 | 0.246 | 0.675 | 0.007 | 7,971,725 | 62,172 |

#### 1,000 escaping-heavy items

| Variant | Body B | Go p50 ms | Node p50 ms | Node/Go | Go render | Node render | Go serialize | Node serialize | Go B/op | Go allocs/op |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| react | 856,010 | 208.327 | 8.405 | 0.04x | 181.395 | 2.897 | 11.500 | 1.214 | 113,196,298 | 1,801,203 |
| preact | 799,981 | 164.960 | 6.826 | 0.04x | 141.739 | 1.805 | 13.056 | 1.154 | 133,204,954 | 1,692,944 |
| preact-precompiled | 799,981 | 97.798 | 5.763 | 0.06x | 69.490 | 0.851 | 10.736 | 1.199 | 67,908,380 | 389,535 |
| vue-sfc | 842,008 | 73.169 | 5.861 | 0.08x | 49.939 | 0.868 | 9.269 | 1.172 | 61,783,776 | 353,688 |
| svelte | 779,014 | 37.806 | 5.316 | 0.14x | 14.871 | 0.636 | 9.442 | 1.175 | 57,037,334 | 295,529 |
| solid | 802,891 | 31.737 | 5.241 | 0.17x | 14.774 | 0.578 | 9.675 | 1.134 | 59,579,421 | 364,248 |
| plain | 841,992 | 45.745 | 7.038 | 0.15x | 23.517 | 2.330 | 8.981 | 1.202 | 84,206,932 | 563,689 |
| plain-fast | 841,992 | 21.442 | 5.861 | 0.27x | 10.686 | 1.608 | 4.163 | 0.704 | 55,055,341 | 287,485 |

#### Genuine small inputs versus limited output

Limiting rendered output to 20 or 100 items still loads and parses the
1,000-item API payload. Goja p50 for limited cases rises from genuine-20
0.180 to 3.106 ms to limit-20 1.773 to 4.680 ms, and from genuine-100 0.480 to
14.392 ms to limit-100 2.265 to 16.014 ms. Node shows the same payload-load
cost. The full
20/100/limited engine data is in [raw/summary.txt](matched-ssr-baseline/raw/summary.txt).

| Variant | 20 genuine Go / Node | 20 limited Go / Node | 100 genuine Go / Node | 100 limited Go / Node |
| --- | ---: | ---: | ---: | ---: |
| react | 3.106 / 0.136 | 4.680 / 0.523 | 14.392 / 0.346 | 16.014 / 0.742 |
| preact | 1.664 / 0.074 | 3.219 / 0.522 | 7.636 / 0.275 | 9.060 / 0.682 |
| preact-precompiled | 0.528 / 0.050 | 2.089 / 0.489 | 2.106 / 0.171 | 3.551 / 0.580 |
| vue-sfc | 0.386 / 0.053 | 1.950 / 0.492 | 1.042 / 0.170 | 2.466 / 0.563 |
| svelte | 0.369 / 0.055 | 1.918 / 0.496 | 1.171 / 0.179 | 2.608 / 0.591 |
| solid | 0.421 / 0.051 | 1.981 / 0.484 | 1.483 / 0.180 | 2.975 / 0.576 |
| plain | 0.361 / 0.052 | 1.959 / 0.494 | 1.336 / 0.188 | 2.737 / 0.582 |
| plain-fast | 0.180 / 0.040 | 1.773 / 0.487 | 0.480 / 0.131 | 2.265 / 0.560 |

### Real HTTP open-arrival load

The main open-arrival matrix recorded 0 errors and 0 timeouts across 240
run-level records (80 aggregates). Achieved rates match the 100 / 50 / 15 rps
offered rates, with the final drain tail lowering the 1,000-item achieved rate
slightly. Tables show combined-run nearest-rank p50/p95/p99, median peak RSS
for the process stack, and median average CPU cores active during the cell.

#### 1,000 ASCII items (15 rps)

| Variant | Mode | p50 ms | p95 ms | p99 ms | Max ms | Errors | CPU cores | Peak RSS MB | Body B |
| --- | --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| react | pbssr-pooled | 181.630 | 298.781 | 321.093 | 321.093 | 0 | 2.745 | 64.9 | 497,929 |
| react | node-sidecar | 15.789 | 19.882 | 24.910 | 24.910 | 0 | 0.231 | 177.1 | 497,929 |
| preact | pbssr-pooled | 98.690 | 132.892 | 229.781 | 229.781 | 0 | 2.060 | 51.7 | 489,913 |
| preact | node-sidecar | 14.306 | 18.304 | 20.259 | 20.259 | 0 | 0.190 | 169.6 | 489,913 |
| preact-precompiled | pbssr-pooled | 24.071 | 26.188 | 29.349 | 29.349 | 0 | 0.531 | 47.2 | 489,913 |
| preact-precompiled | node-sidecar | 10.408 | 14.607 | 26.072 | 26.072 | 0 | 0.170 | 158.2 | 489,913 |
| vue-sfc | pbssr-pooled | 22.424 | 27.117 | 62.111 | 62.111 | 0 | 0.434 | 41.8 | 489,929 |
| vue-sfc | node-sidecar | 9.429 | 13.954 | 15.991 | 15.991 | 0 | 0.200 | 173.3 | 489,929 |
| svelte | pbssr-pooled | 22.190 | 26.158 | 27.586 | 27.586 | 0 | 0.434 | 37.5 | 498,946 |
| svelte | node-sidecar | 9.116 | 14.250 | 18.300 | 18.300 | 0 | 0.221 | 234.6 | 498,946 |
| solid | pbssr-pooled | 23.185 | 27.199 | 29.517 | 29.517 | 0 | 0.470 | 40.1 | 522,826 |
| solid | node-sidecar | 11.079 | 14.614 | 20.157 | 20.157 | 0 | 0.226 | 161.1 | 522,826 |
| plain | pbssr-pooled | 23.375 | 24.905 | 25.623 | 25.623 | 0 | 0.541 | 35.1 | 489,913 |
| plain | node-sidecar | 11.995 | 14.820 | 24.406 | 24.406 | 0 | 0.206 | 159.9 | 489,913 |
| plain-fast | pbssr-pooled | 17.952 | 21.794 | 24.213 | 24.213 | 0 | 0.344 | 33.0 | 489,913 |
| plain-fast | node-sidecar | 9.052 | 12.105 | 18.592 | 18.592 | 0 | 0.170 | 164.9 | 489,913 |

#### 100 ASCII items (50 rps)

| Variant | Mode | p50 ms | p95 ms | p99 ms | Max ms | Errors | CPU cores | Peak RSS MB | Body B |
| --- | --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| react | pbssr-pooled | 15.233 | 16.020 | 16.351 | 16.636 | 0 | 0.906 | 36.1 | 49,839 |
| react | node-sidecar | 5.422 | 8.291 | 13.698 | 59.666 | 0 | 0.252 | 137.8 | 49,839 |
| preact | pbssr-pooled | 8.980 | 10.594 | 12.479 | 15.304 | 0 | 0.651 | 29.5 | 49,023 |
| preact | node-sidecar | 4.965 | 7.777 | 9.665 | 11.637 | 0 | 0.227 | 133.1 | 49,023 |
| preact-precompiled | pbssr-pooled | 7.796 | 11.070 | 12.850 | 20.639 | 0 | 0.538 | 28.9 | 49,023 |
| preact-precompiled | node-sidecar | 4.045 | 6.256 | 10.650 | 13.646 | 0 | 0.202 | 134.0 | 49,023 |
| vue-sfc | pbssr-pooled | 6.208 | 9.977 | 13.068 | 16.541 | 0 | 0.398 | 32.8 | 49,039 |
| vue-sfc | node-sidecar | 4.029 | 5.239 | 6.451 | 12.385 | 0 | 0.202 | 139.8 | 49,039 |
| svelte | pbssr-pooled | 6.332 | 9.653 | 13.930 | 54.824 | 0 | 0.392 | 28.0 | 49,956 |
| svelte | node-sidecar | 3.940 | 5.475 | 7.644 | 10.331 | 0 | 0.211 | 152.1 | 49,956 |
| solid | pbssr-pooled | 7.451 | 10.383 | 12.279 | 16.313 | 0 | 0.457 | 29.0 | 52,235 |
| solid | node-sidecar | 3.899 | 5.464 | 7.695 | 9.214 | 0 | 0.191 | 134.4 | 52,235 |
| plain | pbssr-pooled | 7.087 | 9.746 | 15.712 | 34.369 | 0 | 0.493 | 27.1 | 49,023 |
| plain | node-sidecar | 4.456 | 6.616 | 10.195 | 13.880 | 0 | 0.201 | 134.7 | 49,023 |
| plain-fast | pbssr-pooled | 3.807 | 6.256 | 7.235 | 9.083 | 0 | 0.262 | 26.7 | 49,023 |
| plain-fast | node-sidecar | 4.322 | 6.394 | 8.991 | 16.157 | 0 | 0.186 | 137.0 | 49,023 |

#### 20 ASCII items (100 rps)

| Variant | Mode | p50 ms | p95 ms | p99 ms | Max ms | Errors | CPU cores | Peak RSS MB | Body B |
| --- | --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| react | pbssr-pooled | 5.211 | 7.001 | 9.803 | 37.741 | 0 | 0.622 | 35.8 | 10,257 |
| react | node-sidecar | 3.862 | 5.895 | 7.880 | 26.584 | 0 | 0.321 | 124.2 | 10,257 |
| preact | pbssr-pooled | 5.065 | 7.319 | 46.182 | 94.199 | 0 | 0.726 | 28.3 | 10,081 |
| preact | node-sidecar | 3.429 | 5.314 | 6.981 | 52.283 | 0 | 0.276 | 121.8 | 10,081 |
| preact-precompiled | pbssr-pooled | 3.690 | 6.853 | 9.036 | 14.218 | 0 | 0.436 | 27.4 | 10,081 |
| preact-precompiled | node-sidecar | 3.062 | 4.849 | 6.155 | 9.764 | 0 | 0.256 | 118.8 | 10,081 |
| vue-sfc | pbssr-pooled | 3.014 | 5.262 | 7.216 | 9.293 | 0 | 0.361 | 32.1 | 10,097 |
| vue-sfc | node-sidecar | 3.025 | 5.233 | 18.357 | 65.901 | 0 | 0.291 | 123.3 | 10,097 |
| svelte | pbssr-pooled | 2.733 | 4.998 | 6.924 | 14.798 | 0 | 0.346 | 27.6 | 10,294 |
| svelte | node-sidecar | 2.945 | 4.423 | 5.717 | 7.518 | 0 | 0.276 | 126.0 | 10,294 |
| solid | pbssr-pooled | 3.093 | 5.845 | 8.554 | 16.359 | 0 | 0.336 | 28.6 | 10,732 |
| solid | node-sidecar | 2.870 | 4.336 | 5.329 | 14.847 | 0 | 0.256 | 117.8 | 10,732 |
| plain | pbssr-pooled | 3.012 | 5.713 | 7.923 | 13.208 | 0 | 0.386 | 26.4 | 10,081 |
| plain | node-sidecar | 3.478 | 5.574 | 7.458 | 18.773 | 0 | 0.271 | 118.6 | 10,081 |
| plain-fast | pbssr-pooled | 2.147 | 4.639 | 6.110 | 8.766 | 0 | 0.246 | 26.0 | 10,081 |
| plain-fast | node-sidecar | 3.504 | 4.807 | 6.041 | 9.036 | 0 | 0.266 | 118.7 | 10,081 |

#### Limited versus genuine small pages over HTTP

| Variant | Case | Mode | p50 ms | p95 ms | p99 ms | Errors | CPU cores | Peak RSS MB | Body B |
| --- | --- | --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| react | genuine-20 | pbssr-pooled | 5.211 | 7.001 | 9.803 | 0 | 0.622 | 35.8 | 10,257 |
| react | genuine-20 | node-sidecar | 3.862 | 5.895 | 7.880 | 0 | 0.321 | 124.2 | 10,257 |
| react | limit-20 | pbssr-pooled | 5.339 | 6.455 | 6.898 | 0 | 0.691 | 65.0 | 10,261 |
| react | limit-20 | node-sidecar | 4.295 | 6.515 | 8.932 | 0 | 0.411 | 192.5 | 10,261 |
| react | genuine-100 | pbssr-pooled | 15.233 | 16.020 | 16.351 | 0 | 0.906 | 36.1 | 49,839 |
| react | genuine-100 | node-sidecar | 5.422 | 8.291 | 13.698 | 0 | 0.252 | 137.8 | 49,839 |
| react | limit-100 | pbssr-pooled | 16.950 | 17.911 | 20.437 | 0 | 1.011 | 65.0 | 49,841 |
| react | limit-100 | node-sidecar | 5.889 | 7.706 | 9.302 | 0 | 0.267 | 193.0 | 49,841 |
| plain-fast | genuine-20 | pbssr-pooled | 2.147 | 4.639 | 6.110 | 0 | 0.246 | 26.0 | 10,081 |
| plain-fast | genuine-20 | node-sidecar | 3.504 | 4.807 | 6.041 | 0 | 0.266 | 118.7 | 10,081 |
| plain-fast | limit-20 | pbssr-pooled | 5.359 | 6.598 | 7.569 | 0 | 0.737 | 33.1 | 10,085 |
| plain-fast | limit-20 | node-sidecar | 4.519 | 7.533 | 17.781 | 0 | 0.421 | 169.3 | 10,085 |
| plain-fast | genuine-100 | pbssr-pooled | 3.807 | 6.256 | 7.235 | 0 | 0.262 | 26.7 | 49,023 |
| plain-fast | genuine-100 | node-sidecar | 4.322 | 6.394 | 8.991 | 0 | 0.186 | 137.0 | 49,023 |
| plain-fast | limit-100 | pbssr-pooled | 7.766 | 10.009 | 14.466 | 0 | 0.523 | 33.2 | 49,025 |
| plain-fast | limit-100 | node-sidecar | 5.122 | 7.813 | 13.443 | 0 | 0.237 | 178.3 | 49,025 |

### Pooled versus fresh Goja VMs

| Variant | Case | Mode | p50 ms | p95 ms | p99 ms | Errors | CPU cores | Peak RSS MB |
| --- | --- | --- | ---: | ---: | ---: | ---: | ---: | ---: |
| react | genuine-20 | pbssr-fresh | 5.344 | 6.373 | 6.855 | 0 | 0.676 | 35.5 |
| react | genuine-20 | pbssr-pooled | 5.283 | 7.055 | 23.133 | 0 | 0.621 | 34.6 |
| react | genuine-100 | pbssr-fresh | 16.299 | 57.557 | 76.270 | 0 | 1.007 | 36.1 |
| react | genuine-100 | pbssr-pooled | 15.336 | 16.951 | 17.437 | 0 | 0.897 | 35.7 |
| react | genuine-1000 | pbssr-fresh | 184.056 | 251.132 | 271.596 | 0 | 2.760 | 65.9 |
| react | genuine-1000 | pbssr-pooled | 182.504 | 206.268 | 261.474 | 0 | 2.776 | 66.3 |
| plain-fast | genuine-20 | pbssr-fresh | 3.572 | 5.927 | 7.548 | 0 | 0.491 | 25.2 |
| plain-fast | genuine-20 | pbssr-pooled | 1.901 | 3.712 | 5.067 | 0 | 0.221 | 26.0 |
| plain-fast | genuine-100 | pbssr-fresh | 5.790 | 9.359 | 13.336 | 0 | 0.383 | 26.2 |
| plain-fast | genuine-100 | pbssr-pooled | 3.798 | 6.174 | 34.098 | 0 | 0.267 | 27.1 |
| plain-fast | genuine-1000 | pbssr-fresh | 18.900 | 23.048 | 27.153 | 0 | 0.389 | 32.4 |
| plain-fast | genuine-1000 | pbssr-pooled | 16.618 | 20.700 | 22.006 | 0 | 0.354 | 33.3 |

### Warm cache hits over HTTP (1,000 ASCII items, 100 rps)

| Variant | Mode | p50 ms | p95 ms | p99 ms | Max ms | Errors | CPU cores | Peak RSS MB | Body B |
| --- | --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| react | pbssr-cache | 1.099 | 3.218 | 5.140 | 6.480 | 0 | 0.201 | 49.9 | 497,929 |
| react | node-cache | 0.957 | 2.211 | 3.061 | 5.020 | 0 | 0.111 | 88.8 | 497,929 |
| preact | pbssr-cache | 0.923 | 2.981 | 6.704 | 30.985 | 0 | 0.212 | 41.8 | 489,913 |
| preact | node-cache | 0.878 | 2.346 | 7.338 | 44.620 | 0 | 0.111 | 86.8 | 489,913 |
| preact-precompiled | pbssr-cache | 0.982 | 3.155 | 5.325 | 12.461 | 0 | 0.242 | 40.5 | 489,913 |
| preact-precompiled | node-cache | 0.606 | 1.734 | 3.375 | 20.380 | 0 | 0.071 | 78.3 | 489,913 |
| vue-sfc | pbssr-cache | 0.807 | 2.822 | 4.232 | 22.887 | 0 | 0.222 | 39.4 | 489,929 |
| vue-sfc | node-cache | 0.659 | 1.850 | 2.708 | 3.960 | 0 | 0.091 | 76.5 | 489,929 |
| svelte | pbssr-cache | 0.829 | 3.076 | 4.949 | 5.971 | 0 | 0.232 | 33.5 | 498,946 |
| svelte | node-cache | 0.373 | 1.710 | 2.431 | 5.227 | 0 | 0.040 | 75.1 | 498,946 |
| solid | pbssr-cache | 1.062 | 3.542 | 5.301 | 6.000 | 0 | 0.222 | 35.9 | 522,826 |
| solid | node-cache | 0.346 | 1.301 | 1.872 | 3.606 | 0 | 0.020 | 76.6 | 522,826 |
| plain | pbssr-cache | 1.034 | 2.848 | 8.455 | 19.548 | 0 | 0.171 | 32.2 | 489,913 |
| plain | node-cache | 0.745 | 2.122 | 2.838 | 3.625 | 0 | 0.101 | 75.4 | 489,913 |
| plain-fast | pbssr-cache | 1.104 | 2.915 | 4.452 | 5.480 | 0 | 0.191 | 29.5 | 489,913 |
| plain-fast | node-cache | 0.383 | 1.407 | 4.701 | 13.682 | 0 | 0.040 | 74.5 | 489,913 |

### Streaming TTFB and full-response tail

All streaming records had 0 errors, 0 timeouts, and matching body bytes
between runtimes. TTFB is measured at the first non-empty body read. PBSSR
flushes the shell in about 0.6 to 0.7 ms p50 on 20/100-item cases and limits; at
1,000 items under 15 rps its 4-core pool is near saturation (3.62 active cores)
and TTFB rises to 11.941 ms p50 / 58.533 ms p95, while Node streams the same
body in 17.763 ms total p50.

| Case | Mode | TTFB p50 | TTFB p95 | TTFB p99 | Total p50 | Total p95 | Total p99 | Errors | CPU cores | Peak RSS MB | Body B |
| --- | --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| genuine-20 | pbssr-pooled | 0.642 | 1.520 | 2.331 | 5.323 | 6.863 | 10.936 | 0 | 0.646 | 35.6 | 11,303 |
| genuine-20 | node-sidecar | 1.190 | 2.399 | 5.387 | 3.285 | 5.099 | 7.588 | 0 | 0.361 | 128.3 | 11,303 |
| genuine-100 | pbssr-pooled | 0.615 | 1.675 | 3.076 | 21.157 | 26.005 | 63.313 | 0 | 1.239 | 36.8 | 50,884 |
| genuine-100 | node-sidecar | 1.435 | 2.790 | 5.253 | 5.567 | 7.615 | 12.809 | 0 | 0.302 | 140.2 | 50,884 |
| genuine-1000 | pbssr-pooled | 11.941 | 58.533 | 66.090 | 285.456 | 325.864 | 332.088 | 0 | 3.624 | 90.8 | 498,973 |
| genuine-1000 | node-sidecar | 1.067 | 2.321 | 2.998 | 17.763 | 21.162 | 22.548 | 0 | 0.323 | 172.0 | 498,973 |
| limit-20 | pbssr-pooled | 0.651 | 1.618 | 5.145 | 7.121 | 9.086 | 20.125 | 0 | 0.880 | 91.0 | 11,307 |
| limit-20 | node-sidecar | 1.025 | 2.313 | 3.411 | 4.034 | 6.213 | 10.128 | 0 | 0.547 | 193.2 | 11,307 |
| limit-100 | pbssr-pooled | 0.732 | 2.343 | 10.753 | 24.302 | 27.078 | 65.696 | 0 | 1.417 | 91.0 | 50,886 |
| limit-100 | node-sidecar | 1.325 | 2.084 | 2.777 | 6.192 | 7.766 | 9.060 | 0 | 0.348 | 192.0 | 50,886 |

### Fully drained large cache hits

| Benchmark | Runs | Body B | Median ns/op | Median ms/op | Median B/op | Median allocs/op |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| local `ResponseCache` | 5 | 487,677 | 1,131 | 0.0011 | 1,240 | 19 |
| Redis replica `ResponseCache` | 5 | 487,677 | 961,744 | 0.9617 | 1,971,203 | 82 |

The local hit reads the full 487,677-byte body from the in-memory cache in
about 1.1 µs with 1,240 B/op and 19 allocs/op. The Redis replica hit takes
about 0.96 ms and allocates about 1.97 MB/op and 82 allocs/op. The Redis path
includes loopback RESP transfer, record decode with a body clone, core
validation with another body clone, and the response reader; the body itself is
fully drained in both cases. The 487,677-byte document is a synthetic
benchmark bundle in each cache test module, not the shared fixture bundle. This
normal-path baseline predates #288 and does not exercise generation-loss or
corrupt-record paths.

### Footprint and interpretation

| Deployment component | Bytes | MiB |
| --- | ---: | ---: |
| PBSSR server binary | 24,584,786 | 23.45 |
| Go API binary | 9,396,178 | 8.96 |
| Node executable | 120,965,360 | 115.36 |
| Shared fixture bundles (all 9) | 1,769,579 | 1.69 |

The PBSSR path runs as one Go process with its binary plus the same external
fixture bundles the Node path loads. The Node path runs a Go API process plus
the Node executable; because the sidecar executes the self-contained shared
bundles, it needs no `node_modules` at runtime in this harness. A conventional
Node application would still ship its framework dependencies; the footprint
comparison here covers the measured deployment shape with identical bundles.

Node is faster for every uncached in-process render and for all 1,000-item HTTP
open-arrival cells (p50 9.1 to 15.8 ms versus 18.0 to 181.6 ms for PBSSR pooled).
At 20 items the HTTP comparison is mixed because the Node sidecar adds a second
loopback API hop: PBSSR is ahead for svelte, plain, plain-fast, and slightly on
vue, while Node is ahead for React, Preact, precompiled Preact, and solid. At 100
items plain-fast PBSSR is also slightly ahead in p50. These deployment results
support Node for high-churn uncached large pages. PBSSR's measured advantages
are one process and lower RSS (peak medians 26 to 65 MB across main cells
versus 118 to 235 MB for the Go API plus Node stack). PBSSR used more CPU: its
active cores and cumulative CPU time were higher in the main HTTP cells and
cache cells. For the 1,000-item React cell PBSSR used 2.745 cores and 5,770 ms
CPU against 0.231 cores and 450 ms for the Go API plus Node; cache hits used
0.17 to 0.24 core versus 0.02 to 0.11 core. Cached responses remove most
JS-render cost on both runtimes (PBSSR HTTP cache hits 0.8 to 1.1 ms p50, Node
map hits 0.35 to 0.96 ms p50), and Goja's local in-memory hit takes about 1.1 µs for a
large body; sharing a large body through Redis costs about 0.96 ms and
1.97 MB/op. These matched results do not show
Goja beating Node on unmatched workloads.

## Gaps and follow-up coverage

- The sustained HTTP matrix covers ASCII payloads; escaping-heavy payloads are
  covered by the full verification matrix and in-process engine measurements.
- The Node sidecar performs a real loopback fetch to the Go API while PBSSR
  uses an in-process handler; the in-process engine measurements remove that
  difference but still use each engine's own Fetch Response implementation.
- Node runs the same browser-platform bundles as Goja for equivalence; this is
  not a tuned Node-native build.
- `limit-20` and `limit-100` sustainability is reported in the raw summary; the
  focused comparison table shows React and plain-fast, and all 80 main
  aggregate rows are in [raw/load-main.tsv](matched-ssr-baseline/raw/load-main.tsv).
- The 1,000-item 15 rps cells contain about 90 samples per mode across three
  runs; p99 is coarse. RSS is sampled every 50 ms and CPU time uses `ps`
  cumulative time with 10 ms resolution.
- Raw load JSON omits per-request sample arrays by default; rerun with
  `-include-samples` to retain them. The post-merge rerun after #288, #289,
  and #290 is recorded in [matched-ssr-rerun.md](matched-ssr-rerun.md).
- This baseline did not include a native Go `html/template` reference. A
  reference fixture, raw chunked streaming checks, Node per-request fresh VM
  mode, and a shared-document cache allocation split were added in the follow-up
  pass; see [matched-ssr-rerun.md](matched-ssr-rerun.md) and
  `matched-ssr-rerun/raw-gaps/`.
- This baseline's cache benchmarks used a synthetic 487,677-byte document with
  combined allocations. The follow-up uses the 489,913-byte shared fixture
  capture and a direct Redis `Store.Get` measurement to separate transport and
  codec costs from core validation copies.

## Reproducing

To rerun on current master for the post-#288/#289/#290 comparison, run these
commands from the PBSSR repository root (`pbssr/` in this monorepo; the
standalone repository root has the same layout):

```sh
./scripts/bench-matched-ssr.sh
```

The script rebuilds the fixture bundles before measuring and records their
SHA-256 hashes in `environment.txt`; the baseline raw file predates this hash
field and records bundle sizes only. The baseline numbers in this report are
historical measurements from production source `bb9ba6b6`; reproducing those
numbers requires that source revision with the pre-rebase harness changes.

The script uses defaults recorded in `environment.txt`: three runs, 2 s main
load windows, 1 s cache windows, 5 warmups, `GOMAXPROCS=4`, Node engine runs
with 30 iterations and 3 repetitions, Go engine benchmark `-benchtime=500ms
-count=3`, Go phase profile 20 iterations, and Redis/local cache benchmarks
`-benchtime=500ms -count=5`. Override `PBSSR_MATCHED_OUT` to write results to a
different directory.

The main underlying commands for a manual rerun are:

```sh
(cd examples/ssr-fixtures && GOMAXPROCS=4 \
  PBSSR_MATCHED_PROFILE_OUT="$PWD/../../.profiles/matched-ssr/engine-go-profile.json" \
  PBSSR_MATCHED_PROFILE_ITERS=20 PBSSR_MATCHED_PROFILE_WARMUP=2 \
  go test -count=1 -run '^TestProfileMatchedEngine$' -v .)

(cd examples/ssr-fixtures && GOMAXPROCS=4 go test -run '^$' \
  -bench '^BenchmarkMatchedEngine$' -benchmem -benchtime=500ms -count=3 .)

(cd examples/ssr-fixtures && NODE_ENV=production node bench-node-engine.mjs \
  --api-bin ../../.profiles/matched-ssr/bin/bench-go-api \
  --out ../../.profiles/matched-ssr/engine-node.json \
  --iterations 30 --warmup 3 --runs 3 --variants all --cases all \
  --charsets ascii,escape)

GOMAXPROCS=4 go test -run '^$' -bench '^BenchmarkResponseCacheLargeLocalHit$' \
  -benchmem -benchtime=500ms -count=5 .

(cd cache/redis && PBSSR_REQUIRE_REDIS=1 GOMAXPROCS=4 go test -run '^$' \
  -bench '^BenchmarkResponseCacheLargeRedisReplicaHit$' \
  -benchmem -benchtime=500ms -count=5 .)
```

The HTTP verification and open-arrival phases are invoked by the script through
`examples/ssr-fixtures/cmd/bench-matched-ssr` with `-phase verify` and
`-phase load`; pass `-include-samples` to keep per-request latency and TTFB
arrays in the load JSON.

## Limitations

- Measurements are local and synthetic: pre-serialized API payloads, no
  database, authentication, browser hydration, or external network.
- Node executes the same browser-platform bundles as Goja to isolate runtime
  and deployment costs. A Node-native optimized build could use different
  framework entry points.
- In HTTP comparisons the Node deployment fetches the API through a second
  loopback HTTP hop while PBSSR uses an in-process handler. The in-process
  engine measurements remove that transport difference and use the same JSON
  bytes, but each engine still materializes its own Fetch Response.
- Process RSS is sampled at 50 ms and CPU time comes from `ps` cumulative CPU
  time; short cells have coarse CPU resolution and peaks between samples may be
  missed.
- The escaping-heavy HTTP workload is covered by verification and engine
  measurements; sustained HTTP load covers ASCII. `limit-20` and `limit-100`
  sustain throughput is reported separately from genuinely small inputs.
- Redis measurements cover normal large-hit paths only. The post-merge rerun
  is in [matched-ssr-rerun.md](matched-ssr-rerun.md).
