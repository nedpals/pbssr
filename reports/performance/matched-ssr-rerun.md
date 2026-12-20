# Matched Goja and Node SSR rerun after #288, #289, and #290 (2026-12-20)

This report records the post-merge rerun for #278 against the unchanged baseline
in [matched-ssr-baseline.md](matched-ssr-baseline.md). It uses the same harness
method on current master `d903c924`, which includes PRs #285 through #290:
#290 shares the fast bootstrap helpers across the SSR fixtures and makes
plain-fast re-export plain, #288 fixes Redis generation and corrupt-record
recovery, and #289 adds the isolated Unicode experiment package without
changing production runtime code.

Raw outputs and summaries are in
[`matched-ssr-rerun/raw/`](matched-ssr-rerun/raw/) and the gap-filling runs in
[`matched-ssr-rerun/raw-gaps/`](matched-ssr-rerun/raw-gaps/). The baseline raw
evidence remains in [`matched-ssr-baseline/raw/`](matched-ssr-baseline/raw/);
these are separate measurement windows.

## Environment and run

| Field | Value |
| --- | --- |
| Measurement window | 2026-12-20T02:52:05Z to 03:08:03Z |
| Production source | master `d903c924` with harness revision `49b418a7`; baseline was `bb9ba6b6` with pre-rebase harness `bbdf4f93` |
| Host | Apple M3, 8 logical CPUs, macOS 14.6.1 (Darwin 23.6.0), arm64 |
| Host load | 1.92 / 2.36 / 2.56 before; 3.15 / 2.85 / 2.62 after; shared host with Paseo, Firefox, and WindowServer active; baseline started at load 4.06 |
| Runtime versions | Go `go1.27.0 darwin/arm64`; Goja `v0.0.0-20261217183848-33019b5bd0fd`; Node `v24.18.0`; pnpm `11.9.0`; Redis server `8.10.1` |
| Lockfile hashes | Same as baseline: fixtures `pnpm-lock.yaml` `33118fe6f0ddc9fa175e469142215b60a80f878dc1cfe9fcc3c907c006e048af`, fixtures `go.sum` `be022d8e8a14f03960dccb473917db4971a2e0b5f5994d5c44b8baeaffb100cd`, Redis `go.sum` `b24ca23912757dd2b5b2dc1691b7559db81009198775d304ea1b10d9b3b72422` |
| Fixture bundles | Rebuilt from current sources and hashed in `raw/environment.txt`; total 1,820,199 bytes versus 1,769,579 at baseline |

Verification passed again: `all_equivalent=true`, 90/90 byte, DOM, and bootstrap
matches, with all response byte counts unchanged from baseline. The shared
harness rebuilds fixture bundles before measuring and now records their SHA-256
hashes. Run-to-run differences on this shared host belong to the result.

## In-process engine comparison

The in-process definition is unchanged from the baseline: shared bundle fetch
with in-process or preloaded API payloads, render, bootstrap and document
assembly, and full body drain. Go p50 comes from the phase profile; Node p50 is
the median of repeated runs. Go allocations are reported for Go only.

#### 1,000 ASCII items

| Variant | Go p50 ms before to after | Delta | Node p50 ms before to after | Delta | Go B/op before to after | Delta | Go allocs/op before to after | Delta |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| react | 152.378 to 155.039 | +1.7% | 3.469 to 3.340 | -3.7% | 64,257,382 to 61,105,668 | -4.9% | 1,565,892 to 1,559,801 | -0.4% |
| preact | 90.601 to 85.361 | -5.8% | 2.707 to 2.504 | -7.5% | 83,920,981 to 80,772,158 | -3.8% | 1,348,644 to 1,342,559 | -0.5% |
| preact-precompiled | 20.408 to 21.033 | +3.1% | 1.592 to 1.442 | -9.4% | 22,910,558 to 19,749,442 | -13.8% | 227,248 to 221,158 | -2.7% |
| vue-sfc | 8.676 to 9.387 | +8.2% | 1.484 to 1.352 | -8.9% | 11,655,386 to 8,501,924 | -27.1% | 115,347 to 109,240 | -5.3% |
| svelte | 9.959 to 10.352 | +3.9% | 1.553 to 1.450 | -6.6% | 12,101,077 to 8,946,950 | -26.1% | 138,205 to 132,088 | -4.4% |
| solid | 13.928 to 14.481 | +4.0% | 1.611 to 1.406 | -12.7% | 15,049,154 to 11,891,054 | -21.0% | 215,957 to 209,868 | -2.8% |
| plain | 12.794 to 6.920 | -45.9% | 1.764 to 1.265 | -28.3% | 25,063,421 to 9,469,199 | -62.2% | 282,264 to 87,001 | -69.2% |
| plain-fast | 3.974 to 6.767 | +70.3% | 1.161 to 1.243 | +7.1% | 7,971,725 to 9,469,338 | +18.8% | 62,172 to 87,002 | +39.9% |

#### 1,000 escaping-heavy items

| Variant | Go p50 ms before to after | Delta | Node p50 ms before to after | Delta | Go B/op before to after | Delta | Go allocs/op before to after | Delta |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| react | 208.327 to 199.480 | -4.2% | 8.405 to 8.102 | -3.6% | 113,196,298 to 100,837,338 | -10.9% | 1,801,203 to 1,808,057 | +0.4% |
| preact | 164.960 to 139.794 | -15.3% | 6.826 to 6.365 | -6.8% | 133,204,954 to 120,835,004 | -9.3% | 1,692,944 to 1,699,764 | +0.4% |
| preact-precompiled | 97.798 to 68.795 | -29.7% | 5.763 to 5.198 | -9.8% | 67,908,380 to 55,542,677 | -18.2% | 389,535 to 396,408 | +1.8% |
| vue-sfc | 73.169 to 58.177 | -20.5% | 5.861 to 5.536 | -5.5% | 61,783,776 to 49,424,865 | -20.0% | 353,688 to 360,560 | +1.9% |
| svelte | 37.806 to 24.598 | -34.9% | 5.316 to 5.131 | -3.5% | 57,037,334 to 44,679,910 | -21.7% | 295,529 to 302,403 | +2.3% |
| solid | 31.737 to 29.060 | -8.4% | 5.241 to 4.871 | -7.1% | 59,579,421 to 47,217,206 | -20.7% | 364,248 to 371,120 | +1.9% |
| plain | 45.745 to 25.800 | -43.6% | 7.038 to 5.784 | -17.8% | 84,206,932 to 57,033,804 | -32.3% | 563,689 to 312,299 | -44.6% |
| plain-fast | 21.442 to 25.401 | +18.5% | 5.861 to 5.807 | -0.9% | 55,055,341 to 57,033,877 | +3.6% | 287,485 to 312,299 | +8.6% |

The fixture change in #290 dominates the engine results. plain-fast now
re-exports the plain fixture, so both variants exercise the same shared handler
and finish within a few percent of each other (`plain` 6.920 ms and `plain-fast`
6.767 ms ASCII; 25.800 ms and 25.401 ms escape). Relative to baseline, plain
became much faster and allocates far less, while plain-fast lost its previous
specialized path: 1,000 ASCII p50 rose from 3.974 to 6.767 ms and escape from
21.442 to 25.401 ms. The other renderers show lower allocations in ASCII (3.8%
to 27.1%) and lower p50 and B/op on the escaping payload (p50 -4.2% to -34.9%,
B/op -9.3% to -21.7%). ASCII p50 changes for those renderers range from -5.8%
to +8.2% and are mixed.

## HTTP open-arrival comparison

All 240 main-load records again had 0 errors and 0 timeouts, with matching body
bytes. Rates and durations match the baseline.

#### 1,000 ASCII items (15 rps)

| Variant | Mode | p50 ms before to after | Delta | p99 ms before to after | Delta | CPU cores before to after | Peak RSS MB before to after |
| --- | --- | ---: | ---: | ---: | ---: | ---: | ---: |
| react | pbssr-pooled | 181.630 to 177.022 | -2.5% | 321.093 to 184.368 | -42.6% | 2.745 to 2.695 | 64.9 to 62.2 |
| react | node-sidecar | 15.789 to 17.030 | +7.9% | 24.910 to 21.384 | -14.2% | 0.231 to 0.251 | 177.1 to 170.8 |
| preact | pbssr-pooled | 98.690 to 97.775 | -0.9% | 229.781 to 104.258 | -54.6% | 2.060 to 1.927 | 51.7 to 48.1 |
| preact | node-sidecar | 14.306 to 15.281 | +6.8% | 20.259 to 22.629 | +11.7% | 0.190 to 0.246 | 169.6 to 167.2 |
| preact-precompiled | pbssr-pooled | 24.071 to 23.846 | -0.9% | 29.349 to 25.773 | -12.2% | 0.531 to 0.500 | 47.2 to 43.6 |
| preact-precompiled | node-sidecar | 10.408 to 10.281 | -1.2% | 26.072 to 13.315 | -48.9% | 0.170 to 0.154 | 158.2 to 153.0 |
| vue-sfc | pbssr-pooled | 22.424 to 22.902 | +2.1% | 62.111 to 28.074 | -54.8% | 0.434 to 0.413 | 41.8 to 39.9 |
| vue-sfc | node-sidecar | 9.429 to 11.006 | +16.7% | 15.991 to 14.100 | -11.8% | 0.200 to 0.226 | 173.3 to 165.8 |
| svelte | pbssr-pooled | 22.190 to 22.972 | +3.5% | 27.586 to 24.977 | -9.5% | 0.434 to 0.429 | 37.5 to 34.3 |
| svelte | node-sidecar | 9.116 to 11.492 | +26.1% | 18.300 to 14.778 | -19.2% | 0.221 to 0.236 | 234.6 to 190.5 |
| solid | pbssr-pooled | 23.185 to 23.313 | +0.6% | 29.517 to 25.301 | -14.3% | 0.470 to 0.439 | 40.1 to 37.5 |
| solid | node-sidecar | 11.079 to 11.143 | +0.6% | 20.157 to 14.850 | -26.3% | 0.226 to 0.195 | 161.1 to 162.5 |
| plain | pbssr-pooled | 23.375 to 22.101 | -5.5% | 25.623 to 25.866 | +0.9% | 0.541 to 0.429 | 35.1 to 34.0 |
| plain | node-sidecar | 11.995 to 9.789 | -18.4% | 24.406 to 15.663 | -35.8% | 0.206 to 0.191 | 159.9 to 157.5 |
| plain-fast | pbssr-pooled | 17.952 to 22.236 | +23.9% | 24.213 to 26.244 | +8.4% | 0.344 to 0.424 | 33.0 to 33.7 |
| plain-fast | node-sidecar | 9.052 to 10.176 | +12.4% | 18.592 to 15.454 | -16.9% | 0.170 to 0.195 | 164.9 to 157.4 |

Node remains faster in every 1,000-item HTTP cell. PBSSR pooled shows modest
p50 changes for most renderers (-2.5% to +3.5%) and lower p99 on six of eight
rows, while plain-fast p50 regressed 23.9%. Node sidecar p50 moved +6.8% to
+26.1% on five 1,000-item rows; p99 was lower on seven of eight rows. The shared
host started less loaded than the baseline window, so small shifts should be
read alongside the raw repeated runs.

For smaller and limited pages, plain improved in the pooled path: genuine-20
p50 3.012 to 2.054 ms (-31.8%) and genuine-100 7.087 to 5.669 ms (-20.0%).
plain-fast pooled rose at genuine-100 (3.807 to 5.401 ms, +41.9%) and
genuine-1,000 (17.952 to 22.236 ms, +23.9%). Pooled limited-page p50 was higher
in several rows (for example React limit-20 5.339 to 8.310 ms and limit-100
16.950 to 19.682 ms), while Node limited rows changed less. All small, limited,
and fresh/pooled rows are in `raw/load-main.tsv` and `raw/load-fresh.tsv`.

## Cache comparison

Warm HTTP cache hits stayed sub-millisecond with 0 errors. PBSSR pooled cache
p50 ranges 0.807 to 1.104 ms before and 0.942 to 1.070 ms after. Node cache
p50 ranges 0.346 to 0.957 ms before and 0.731 to 0.920 ms after, with p99
mixed. These sub-millisecond HTTP cells are sensitive to scheduling jitter;
full per-variant rows are in `raw/load-cache.tsv`.

| Fully drained large hit | Body B | Median ns/op before | Median ns/op after | Delta | Median B/op before to after | Median allocs/op before to after |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| Local `ResponseCache` | 487,677 | 1,131 | 1,132 | +0.1% | 1,240 to 1,240 | 19 to 19 |
| Redis replica `ResponseCache` | 487,677 | 961,744 | 1,003,090 | +4.3% | 1,971,203 to 1,971,248 | 82 to 89 |

The local cache path is unchanged. The Redis normal-path replica hit after
#288 is about 4% slower with seven more allocations per hit and nearly the
same allocation bytes; the generation-token and atomic-script changes in #288 are
the code difference between runs.

## Streaming comparison

| Mode | TTFB p50 ms before to after | Delta | TTFB p99 ms before to after | Total p50 ms before to after | Delta | CPU cores before to after | Peak RSS MB before to after |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| pbssr-pooled | 11.941 to 1.679 | -85.9% | 66.090 to 112.982 | 285.456 to 265.754 | -6.9% | 3.624 to 3.608 | 90.8 to 91.4 |
| node-sidecar | 1.067 to 1.203 | +12.7% | 2.998 to 3.012 | 17.763 to 17.982 | +1.2% | 0.323 to 0.323 | 172.0 to 217.8 |

For the 1,000-item stream, PBSSR TTFB p50 fell from 11.941 to 1.679 ms while
p99 rose from 66.090 to 112.982 ms; total p50 fell 6.9%. Node was essentially
unchanged. All streaming rows again had 0 errors and matching body bytes; other
cases are in `raw/load-stream.tsv`.

## Reference and gap-filling measurements

A follow-up harness pass at commit `4aeaaf84` (2026-12-20T03:21:45Z to
03:26:33Z; host load 2.86 before and 4.33 after) filled the four baseline gaps.
Raw outputs are in [`raw-gaps/`](matched-ssr-rerun/raw-gaps/).

### Native Go html/template reference

`internal/gotemplatefixture` renders the same pre-serialized `benchfixture`
payloads with Go's standard `html/template` using the same `items`, `limit`,
and `charset` query semantics; `cmd/bench-go-template` serves `/render` over
HTTP. Verification checked all 10 case and charset pairs: normalized DOM and raw
bootstrap hashes match the JS fixtures, while body hashes differ because of
template escaping and markup formatting. The template emits 835,990 bytes for
1,000 escape items versus 841,992 for JS plain; for 1,000 ASCII both emit
489,913 bytes with different hashes. Template HTTP load recorded 0 errors and 0
timeouts across 30 run-level records. The first table reports in-process engine
results; the second reports open-arrival HTTP load.

| Case | Charset | Body B | Wall p50 ms | Bench median ms | B/op | allocs/op |
| --- | --- | ---: | ---: | ---: | ---: | ---: |
| genuine-20 | ascii | 10,081 | 0.099 | 0.095 | 63,432 | 1,275 |
| genuine-100 | ascii | 49,023 | 0.444 | 0.466 | 299,624 | 6,210 |
| genuine-1000 | ascii | 489,913 | 4.355 | 4.554 | 4,319,718 | 62,415 |
| limit-20 | ascii | 10,085 | 0.706 | 0.732 | 269,001 | 3,084 |
| limit-100 | ascii | 49,025 | 1.014 | 1.027 | 488,186 | 7,869 |
| genuine-20 | escape | 17,080 | 0.115 | 0.127 | 112,406 | 1,447 |
| genuine-100 | escape | 83,700 | 0.856 | 0.608 | 548,143 | 7,037 |
| genuine-1000 | escape | 835,990 | 5.467 | 6.040 | 8,489,194 | 70,598 |
| limit-20 | escape | 17,084 | 1.148 | 1.203 | 574,487 | 5,377 |
| limit-100 | escape | 83,702 | 1.486 | 1.551 | 987,107 | 10,645 |

| Case | Charset | p50 ms | p95 ms | p99 ms | Errors | CPU cores | Peak RSS MB | Body B |
| --- | --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| genuine-20 | ascii | 1.017 | 1.894 | 2.317 | 0 | 0.090 | 15.7 | 10,081 |
| genuine-20 | escape | 1.148 | 1.994 | 2.269 | 0 | 0.110 | 16.0 | 17,080 |
| genuine-100 | ascii | 3.073 | 4.148 | 6.507 | 0 | 0.161 | 16.4 | 49,023 |
| genuine-100 | escape | 3.591 | 4.528 | 4.834 | 0 | 0.186 | 16.5 | 83,700 |
| genuine-1000 | ascii | 19.145 | 21.165 | 23.455 | 0 | 0.297 | 17.6 | 489,913 |
| genuine-1000 | escape | 19.577 | 24.448 | 25.356 | 0 | 0.328 | 20.9 | 835,990 |
| limit-20 | ascii | 3.777 | 4.725 | 5.295 | 0 | 0.371 | 21.0 | 10,085 |
| limit-20 | escape | 4.907 | 6.614 | 7.141 | 0 | 0.521 | 21.0 | 17,084 |
| limit-100 | ascii | 5.642 | 6.932 | 7.329 | 0 | 0.287 | 21.0 | 49,025 |
| limit-100 | escape | 7.095 | 9.049 | 9.319 | 0 | 0.377 | 21.0 | 83,702 |

The native reference gives context for the JavaScript results. At 1,000 ASCII
items its in-process p50 is 4.355 ms (4.32 MB, 62,415 allocs) and HTTP p50 is
19.145 ms at 17.6 MB peak RSS, against 6.920 ms / 9.47 MB engine and 22.101 ms
pooled HTTP for Goja plain, and 1.265 ms engine and 9.789 ms HTTP for Node
plain. Node still renders the large page faster; the native template shows the
cost that remains in Go from JSON decode and escaping, with lower memory.

### Raw chunked streaming verification

The verify command now reads streaming responses over raw TCP and parses HTTP
chunk framing. In all 10 stream case and charset pairs, both PBSSR and Node
returned `Transfer-Encoding: chunked` without `Content-Length`; the first chunk
was 295 bytes and contained the `Loading items...` Suspense fallback; drained
bodies matched expected DOM, bootstrap, and byte checks. Chunk counts ranged
from 2 to 33 for PBSSR and 7 to 245 for Node. PBSSR coalesces later chunks while
Node emits finer chunks; both satisfy the same streaming semantics check.

### Node per-request fresh VM

`bench-node-sidecar.mjs --fresh` creates a new `vm.Context` and runs the bundle
source inside it for every request, analogous to PBSSR `Fresh()`; harness mode
`node-fresh` exercises it. All 72 run-level records had 0 errors and 0 timeouts.

| Variant | Case | pbssr-fresh p50/p99 | pbssr-pooled p50/p99 | node-fresh p50/p99 | node-sidecar p50/p99 |
| --- | --- | ---: | ---: | ---: | ---: |
| react | genuine-20 | 5.302 / 6.788 | 5.105 / 8.035 | 5.728 / 9.856 | 3.419 / 5.789 |
| react | genuine-100 | 16.316 / 18.195 | 15.316 / 18.174 | 8.707 / 12.769 | 5.081 / 7.517 |
| react | genuine-1000 | 183.782 / 215.889 | 182.352 / 226.480 | 21.108 / 30.185 | 16.275 / 22.789 |
| plain-fast | genuine-20 | 3.840 / 6.960 | 2.221 / 6.647 | 4.430 / 7.016 | 3.287 / 5.180 |
| plain-fast | genuine-100 | 6.545 / 9.106 | 5.130 / 8.302 | 6.106 / 9.091 | 3.891 / 6.344 |
| plain-fast | genuine-1000 | 22.542 / 28.969 | 21.894 / 29.169 | 15.536 / 24.794 | 9.526 / 16.589 |

Node fresh adds clear overhead over the warm sidecar (for example React 1,000
p50 21.108 versus 16.275 ms; React 20 p50 5.728 versus 3.419 ms) but remains
ahead of PBSSR fresh for React and for plain-fast at 100/1,000 items. PBSSR
fresh and pooled differences are smaller on React because pooled VMs are warmed
before measurement.

### Shared-document cache decomposition

The cache benchmarks now use `internal/cachebench`, which embeds a 489,913-byte
capture of the shared plain SSR fixture in `testdata/large-page.html.gz`
(26 KB compressed). Both local and Redis modules use this document, replacing
the duplicated synthetic JS source. `BenchmarkLargeCacheDocumentRedisStoreGet`
measures `Store.Get` plus full body drain directly;
`BenchmarkResponseCacheLargeRedisReplicaHit` adds core validation and policy
copying on top.

| Benchmark | Body B | Runs | Median ns/op | Median ms/op | B/op | allocs/op |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| Local `ResponseCache` | 489,913 | 5 | 1,128 | 0.0011 | 1,240 | 19 |
| Redis `Store.Get` direct | 489,913 | 5 | 857,516 | 0.8575 | 1,476,896 | 54 |
| Redis replica `ResponseCache` | 489,913 | 5 | 840,602 | 0.8406 | 1,971,248 | 89 |

The two Redis medians overlap around 0.84 to 0.86 ms; Redis network transfer
and codec work dominate both paths. The allocation difference, 494,352 bytes and 35 objects
per hit, isolates the core validation and policy copy (including one full body
clone) from Redis transfer, codec decode, and its body clone. The local path
reads the full body at about 1,240 B/op and 19 allocs/op. These measurements use
the 489,913-byte shared document; the earlier baseline and rerun tables used a
487,677-byte synthetic document, so their absolute values are not directly
comparable.

## Interpretation and remaining gaps

The baseline and rerun both show Node faster for uncached 1,000-item HTML and
in-process rendering, while PBSSR keeps one process and lower RSS with higher
CPU use. #290's shared bootstrap path improves `plain` and the escaping-heavy
allocation and latency profile across most renderers, with a measurable
regression for the old `plain-fast` path now that it shares the plain fixture.
#288 adds a small normal-path cost to Redis large hits and leaves the local
cache path unchanged. Verification equivalence and response bytes stayed
identical across both runs.

The follow-up measurements above cover the baseline gaps: the native Go
`html/template` reference, shared-document cache allocation split, raw chunked
streaming verification, and Node per-request fresh VM. Remaining limits are the
shared host, synthetic pre-serialized API inputs, browser-platform Node bundles,
and sub-millisecond timing noise in cache cells. Issue #278 was reviewed and
closed after these before/after results were recorded.

## Reproducing

Run from the PBSSR repository root (`pbssr/` in this monorepo; the standalone
repository root has the same layout):

```sh
PBSSR_MATCHED_OUT=.profiles/matched-ssr-after ./scripts/bench-matched-ssr.sh
```

The script rebuilds fixture bundles, records their SHA-256 hashes in
`environment.txt`, and writes the raw and summary files copied under
`raw/`. The baseline command and historical provenance are in
[matched-ssr-baseline.md](matched-ssr-baseline.md).
