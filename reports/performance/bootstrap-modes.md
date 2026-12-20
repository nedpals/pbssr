# Shared bootstrap mode benchmarks across SSR renderers (2026-12-20)

This report completes the per-mode benchmark criterion in #276. It measures the
four fixture bootstrap controls (`legacy`, `escape`, `raw`, `combined`) on the
same 1,000-item ASCII and escaping-heavy inputs across React, Preact,
precompiled Preact, Vue SFC, Svelte, Solid, and plain rendering on Goja and
Node.js. Production source is master `7c021b7e`; benchmark support is commit
`6f82e232`. Production code is unchanged.

Raw outputs are under [`bootstrap-modes/raw/`](bootstrap-modes/raw/). The earlier
combined-only matched measurements are in
[matched-ssr-rerun.md](matched-ssr-rerun.md) and
[matched-ssr-baseline.md](matched-ssr-baseline.md).

## Outcome

All four modes produced byte-identical responses for each renderer and input.
Goja verified every cell with `matched.Verify`, and all 168 Node cells matched
the Goja body bytes and SHA-256. The two benchmark inputs meet the fixture raw
reuse conditions, so `raw` and `combined` use the pre-serialized API JSON while
`legacy` and `escape` reserialize the parsed snapshot.

For the six framework renderers, the render phase changes little across modes
because each framework escapes item markup itself. The serialize phase falls in
every cell as escaping or raw reuse is enabled. Combined gives the lowest
serialize time and the lowest `B/op`. Whole-page gains depend on how much of
the page time belongs to rendering: React escape wall p50 falls 2.9% in Goja
(211.052 to 204.966 ms) while its serialize p50 falls 34.2% (12.890 to 8.485
ms); compiled renderers gain more wall time because serialization is a larger
share.

The plain fixture also uses `escapeHtml` for field markup. Its render phase
falls from 8.492 to 1.288 ms on ASCII and from 18.991 to 10.697 ms on escape
payloads between legacy and combined. Combined plain wall p50 is 7.506 ms ASCII
and 25.239 ms escape, against 16.848 and 37.714 ms for legacy. The plain gains
come from both controls; the framework rows do not use the plain field-escaping
path.

## Environment and run

| Field | Value |
| --- | --- |
| Measurement window | 2026-12-20T04:19:53Z to 04:26:07Z |
| Source | Master `7c021b7e` with harness commit `6f82e232`; branch `bench/pbssr-bootstrap-mode-comparison` |
| Host | Apple M3, 8 logical CPUs, macOS 14.6.1 (Darwin 23.6.0), arm64 |
| Host load | 2.00 / 1.96 / 2.10 before; 3.36 / 2.73 / 2.40 after; shared host with other local work |
| Runtime versions | Go `go1.27.0 darwin/arm64`; Goja `v0.0.0-20261217183848-33019b5bd0fd`; Node `v24.18.0`; pnpm `11.9.0` |
| Fixture packages | React / react-dom 19.3.1; Preact 10.29.8; preact-render-to-string 6.8.3; Vue / @vue/server-renderer 3.5.47; Svelte 5.61.1; SolidJS 1.9.21; Vite 6.4.6; esbuild 0.25.12; TypeScript 5.9.3 |
| Lockfiles | Unchanged from the baseline: fixtures `pnpm-lock.yaml` SHA-256 `33118fe6f0ddc9fa175e469142215b60a80f878dc1cfe9fcc3c907c006e048af`; fixtures `go.sum` SHA-256 `be022d8e8a14f03960dccb473917db4971a2e0b5f5994d5c44b8baeaffb100cd` |
| Fixture bundles | Rebuilt from current sources; seven bundle sizes and SHA-256 hashes are in [`raw/environment.txt`](bootstrap-modes/raw/environment.txt) |

## Method

### Bootstrap controls

The shared fixture handler resolves `?bootstrap=` in
`examples/ssr-fixtures/src/items-1000-shared.ts`. The control names map to these
paths:

| Mode | HTML escaping | Bootstrap serialization |
| --- | --- | --- |
| `legacy` | Hand-written `escapeLegacyHtml` | `JSON.stringify` plus hand-written script-context escaping |
| `escape` | Public `escapeHtml` | Public `serializeBootstrap` via `createBootstrapScript` on the parsed snapshot |
| `raw` | Hand-written `escapeLegacyHtml` | Reuse `rawText` when eligible with `escapeLegacyRawJson`; fall back to legacy reserialization |
| `combined` | Public `escapeHtml` | Public `createRawBootstrapScript` on `rawText` when eligible; fall back to `createBootstrapScript` |

Framework renderers own item markup escaping inside their component trees. The
fixture `escapeHtml` function escapes only the document title and the plain
fixture's markup, so framework render timings do not depend on that helper.

### Workloads and checks

All measurements use the `genuine-1000` page case: one `/api/items` response
with 1,000 items, no `limit`, and no pagination. `ascii` is the standard
catalog payload; `escape` is the deterministic escaping-heavy payload with
literal `<`, `>`, `&`, `"`, `'`, `</script><img ...>`, emoji, CJK, and accented
UTF-8. Payload definitions are in
[`internal/benchfixture/fixture.go`](../../examples/ssr-fixtures/internal/benchfixture/fixture.go);
the Go API serves the same bytes that Node preloads in memory.

The Goja profile (`TestProfileMatchedBootstrapModes`) runs the in-process
pipeline (in-process API fetch, text decode, JSON parse, render, bootstrap and
document assembly, full body drain) for 3 repeated runs, 10 measured iterations
per cell, and 2 warmups. The first warmup also verifies output with
`matched.Verify`, and every cell must pass. Stage and wall timings come from the
bundle `Server-Timing` header and Go wall time. The Goja allocation benchmark
(`BenchmarkMatchedBootstrapModes`) runs each cell with `-benchmem` for three
counts of 300 ms and records `B/op`, `allocs/op`, `page-B`, `bootstrap-B`, and
`json-B`. Go processes use `GOMAXPROCS=4`.

The Node engine runner (`bench-node-engine.mjs`) executes the same built
bundles with `NODE_ENV=production`, preloaded API bytes, 3 repeated runs, 20
measured iterations per cell, and 3 warmups. It records the same `Server-Timing`
phases and captures the response body SHA-256 on the first warmup. Node reports
stage timings but no allocation counters.

The run also executes the existing fixture tests
`TestItems1000BootstrapModes` and `TestItems1000BootstrapSnapshotFallbacks`
(including `eligible-raw-reuse`) and writes their output to
[`raw/verify.txt`](bootstrap-modes/raw/verify.txt). The summarizer requires
matching input tables, mode coverage, equal Goja outputs across modes, Goja
verification flags, and Node body hashes matching Goja before it reports success.

### Exact input, output, and raw reuse

Both inputs meet the fixture's raw reuse conditions: the API object has exactly
the keys `generatedAt`, `total`, and `items`; each item has exactly `id`,
`title`, `category`, `price`, `rating`, `stock`, and `summary`; `id`, `stock`,
and `total` are safe integers; `price` and `rating` are finite; the Go encoder
emits compact JSON with unique keys; and `genuine-1000` has no pagination or
projection. The fixture keeps `rawJson` only for that exact selected snapshot.
The existing fallback test confirms pagination, extra private fields, unsafe
integers, null fields, and missing items are rejected or reserialized. The
`eligible-raw-reuse` subtest adds whitespace to the raw JSON and confirms `raw`
and `combined` preserve the supplied raw text while `escape` reserializes. For
the compact benchmark inputs, raw reuse and reserialization produce identical
bootstrap bytes, so the shape check and fixture tests confirm eligibility; the
profile does not count internal reuse hits.

| Input | Bytes | SHA-256 | Raw reuse eligible |
| --- | ---: | --- | --- |
| `ascii` | 198,668 | `984030a82cb6a4f832ab6d6c46a461b41cd835c0d3fcf0f7c5903bb14dcf6fb1` | yes |
| `escape` | 289,187 | `654de860e31540e1ad1344a96de0e123f7c82399b7d3991134f3f613042bc91c` | yes |

The bootstrap script content is identical across all seven renderers and all
four modes for a given input:

| Input | Bootstrap text bytes | Bootstrap text SHA-256 |
| --- | ---: | --- |
| `ascii` | 198,668 | `984030a82cb6a4f832ab6d6c46a461b41cd835c0d3fcf0f7c5903bb14dcf6fb1` |
| `escape` | 364,202 | `8fa62fc9d03c50b28312ae5a24badab2c2976f38288e0bcdc07268b824d92ad4` |

ASCII bootstrap text equals the input JSON because it has no script-context
characters. The escaping payload grows from 289,187 to 364,202 bytes because
`<`, `>`, and `&` become `\u003c`, `\u003e`, and `\u0026` inside the script.
`matched.Verify` decoded the script payload back to the expected 1,000-item
snapshot and checked the normalized DOM projection, escaped title, safe
script context, and response structure for every Goja profile cell. The
normalized DOM projection hash is
`4ed15896bb0439cace92b2d0f996a6ff5b66b5380931aa517a82fc3890094818` for
ASCII and
`ed8898d370e79975f1e97166e274804de8f25df488f5b164202652539bb3197b` for
the escaping payload across all renderers and modes.

Response body identity per renderer and input:

| Variant | Charset | Body bytes | Body SHA-256 |
| --- | --- | ---: | --- |
| react | ascii | 497,929 | `eef2936be9e99c52dbf247c54d79d7880fe285d92108c6c7423026e4dbc19d20` |
| react | escape | 856,010 | `2e4526760ee9f58b08ba9d7818ee75a93c7954474c5f2ae4933cc4681e324c34` |
| preact | ascii | 489,913 | `129eed300535ccc3a378c1cb4ce637a51830876311a34949893ad08fcbd488c9` |
| preact | escape | 799,981 | `08993d0121681f7432a3ae8cd382b3966208f2c877a8f15609f4d4ffa81b73ec` |
| preact-precompiled | ascii | 489,913 | `129eed300535ccc3a378c1cb4ce637a51830876311a34949893ad08fcbd488c9` |
| preact-precompiled | escape | 799,981 | `08993d0121681f7432a3ae8cd382b3966208f2c877a8f15609f4d4ffa81b73ec` |
| vue-sfc | ascii | 489,929 | `efa0e28ddd8915126f308a00b857378c778469f9cfa437a5ca7bbac4c08cd3e9` |
| vue-sfc | escape | 842,008 | `1f62893782e8a7195bf51743d71a55c3f25eb1f74274013669a7784dcdcc0acd` |
| svelte | ascii | 498,946 | `ca8cf9f664ba8041681ebd497182cc8eae7ba735feff8b205988f6bf0427687a` |
| svelte | escape | 779,014 | `274970a2f1acfcb166960a15e67d0871aa5fdbd6463c89f0754a33f81c04fe71` |
| solid | ascii | 522,826 | `a04b7806394038d510cf1955c6cc004fd1b4bb7259218db0f6130274a78d507d` |
| solid | escape | 802,891 | `e013e744222b2457b74db89a5441e717dee21e160296bcb71d3d8962b1f55333` |
| plain | ascii | 489,913 | `129eed300535ccc3a378c1cb4ce637a51830876311a34949893ad08fcbd488c9` |
| plain | escape | 841,992 | `a7efbbdaf93c8ce28fd64152ea937e88e0a47df334a0f007c4618a048ab4a8af` |

All 168 Goja profile cells (14 variant and charset groups, four modes, three
runs) passed verification and had one body hash per group. All 168 Node cells
matched the Goja body bytes and SHA-256. `raw/engine-go-profile.json` and
`raw/engine-node.json` retain per-cell hashes, payload hashes, wall samples, and
phase distributions.

## Results

Each timing cell below is `wall p50 / render p50 / serialize p50` in
milliseconds, the median across three repeated runs of per-run p50 values. The
raw files retain all three run values and per-iteration samples.

### Goja stage timings

| Variant | Charset | legacy | escape | raw | combined |
| --- | --- | --- | --- | --- | --- |
| react | ascii | 155.308 / 144.486 / 5.578 | 153.740 / 144.078 / 4.925 | 152.228 / 142.762 / 4.141 | 151.506 / 143.177 / 3.223 |
| react | escape | 211.052 / 187.477 / 12.890 | 206.971 / 185.943 / 10.168 | 206.563 / 185.903 / 10.448 | 204.966 / 186.412 / 8.485 |
| preact | ascii | 89.988 / 80.589 / 3.483 | 88.705 / 79.816 / 2.834 | 88.025 / 80.673 / 1.983 | 87.253 / 79.318 / 1.304 |
| preact | escape | 140.123 / 117.436 / 12.593 | 137.981 / 117.513 / 9.506 | 138.840 / 118.253 / 10.197 | 136.224 / 117.810 / 7.097 |
| preact-precompiled | ascii | 25.886 / 16.442 / 3.229 | 24.833 / 16.496 / 2.567 | 24.170 / 16.526 / 1.769 | 23.028 / 16.391 / 1.077 |
| preact-precompiled | escape | 73.989 / 52.651 / 10.874 | 72.158 / 52.873 / 8.847 | 73.521 / 52.623 / 8.750 | 71.657 / 54.607 / 5.612 |
| vue-sfc | ascii | 13.107 / 3.986 / 3.586 | 11.504 / 3.814 / 2.239 | 10.659 / 3.839 / 1.505 | 10.335 / 3.857 / 0.767 |
| vue-sfc | escape | 63.280 / 44.289 / 9.189 | 61.354 / 44.290 / 6.984 | 62.587 / 44.457 / 7.588 | 59.576 / 44.471 / 5.111 |
| svelte | ascii | 13.631 / 4.878 / 3.170 | 12.941 / 4.859 / 2.337 | 11.604 / 4.887 / 1.636 | 11.211 / 4.828 / 0.830 |
| svelte | escape | 29.824 / 11.003 / 9.227 | 27.822 / 11.079 / 6.790 | 28.880 / 11.276 / 7.287 | 25.735 / 11.534 / 4.861 |
| solid | ascii | 18.677 / 9.557 / 3.746 | 17.451 / 9.529 / 2.446 | 16.616 / 9.500 / 1.964 | 15.594 / 9.368 / 0.998 |
| solid | escape | 34.056 / 14.902 / 9.646 | 31.125 / 14.018 / 7.345 | 32.381 / 14.917 / 7.778 | 29.464 / 14.072 / 5.550 |
| plain | ascii | 16.848 / 8.492 / 3.128 | 9.306 / 1.670 / 2.379 | 15.287 / 8.516 / 1.645 | 7.506 / 1.288 / 0.888 |
| plain | escape | 37.714 / 18.991 / 8.891 | 27.438 / 10.964 / 6.658 | 35.546 / 18.985 / 6.744 | 25.239 / 10.697 / 4.471 |

### Goja allocations

Each cell is `B/op (allocs/op)`, the median across three benchmark counts at
300 ms each. `engine-go-bench.txt` retains all three counts.

| Variant | Charset | legacy | escape | raw | combined |
| --- | --- | --- | --- | --- | --- |
| react | ascii | 65,755,368 (1,590,706) | 62,527,884 (1,590,560) | 64,339,596 (1,559,962) | 61,108,568 (1,559,815) |
| react | escape | 115,177,172 (1,826,004) | 102,896,072 (1,838,813) | 113,124,848 (1,795,275) | 100,839,352 (1,808,067) |
| preact | ascii | 85,420,070 (1,373,451) | 82,183,570 (1,373,288) | 84,006,592 (1,342,725) | 80,771,660 (1,342,565) |
| preact | escape | 135,191,714 (1,717,764) | 122,894,253 (1,730,526) | 133,132,522 (1,687,018) | 120,834,280 (1,699,772) |
| preact-precompiled | ascii | 24,400,384 (252,059) | 21,168,804 (251,909) | 22,983,178 (221,317) | 19,752,028 (221,170) |
| preact-precompiled | escape | 69,881,176 (414,347) | 57,598,515 (427,148) | 67,825,819 (383,610) | 55,544,971 (396,417) |
| vue-sfc | ascii | 13,154,362 (140,177) | 9,922,069 (140,006) | 11,735,166 (109,427) | 8,503,286 (109,250) |
| vue-sfc | escape | 63,763,264 (378,499) | 51,481,187 (391,302) | 61,707,848 (347,764) | 49,426,364 (360,566) |
| svelte | ascii | 13,600,694 (163,037) | 10,367,097 (162,860) | 12,181,824 (132,283) | 8,947,754 (132,095) |
| svelte | escape | 59,020,636 (320,352) | 46,735,753 (333,145) | 56,965,054 (289,612) | 44,681,530 (302,410) |
| solid | ascii | 16,541,818 (240,772) | 13,310,325 (240,620) | 15,125,393 (210,033) | 11,892,676 (209,880) |
| solid | escape | 61,554,820 (389,060) | 49,273,471 (401,864) | 59,499,404 (358,321) | 47,218,420 (371,128) |
| plain | ascii | 26,558,554 (307,082) | 10,889,005 (117,756) | 25,140,086 (276,336) | 9,471,066 (87,014) |
| plain | escape | 86,188,290 (588,512) | 59,090,878 (343,046) | 84,135,539 (557,782) | 57,035,204 (312,308) |

Combined has the lowest `B/op` in all 14 rows. Against legacy it reduces
`B/op` by 5.4% (Preact ASCII) to 64.3% (plain ASCII), and by 10.6% (Preact
escape) to 33.8% (plain escape). Escape-only lowers `B/op` in every row but
raises `allocs/op` slightly for the six framework escape rows; raw-only and
combined lower `allocs/op` because they avoid `JSON.stringify` allocations.
Combined lowers both `B/op` and `allocs/op` against legacy in every row.

### Node stage timings

| Variant | Charset | legacy | escape | raw | combined |
| --- | --- | --- | --- | --- | --- |
| react | ascii | 3.863 / 2.292 / 0.290 | 3.508 / 2.126 / 0.262 | 3.282 / 2.119 / 0.012 | 3.248 / 2.117 / 0.008 |
| react | escape | 8.477 / 2.875 / 1.182 | 8.302 / 2.926 / 1.112 | 7.816 / 2.914 / 0.742 | 7.727 / 2.906 / 0.694 |
| preact | ascii | 2.922 / 1.325 / 0.271 | 2.786 / 1.329 / 0.266 | 2.507 / 1.329 / 0.012 | 2.509 / 1.322 / 0.008 |
| preact | escape | 6.878 / 1.793 / 1.153 | 6.794 / 1.791 / 1.102 | 6.438 / 1.792 / 0.749 | 6.359 / 1.795 / 0.698 |
| preact-precompiled | ascii | 1.714 / 0.371 / 0.268 | 1.663 / 0.367 / 0.262 | 1.409 / 0.368 / 0.011 | 1.408 / 0.368 / 0.007 |
| preact-precompiled | escape | 5.632 / 0.827 / 1.163 | 5.542 / 0.825 / 1.096 | 5.200 / 0.829 / 0.746 | 5.144 / 0.822 / 0.692 |
| vue-sfc | ascii | 1.618 / 0.276 / 0.280 | 1.586 / 0.301 / 0.264 | 1.308 / 0.279 / 0.011 | 1.310 / 0.281 / 0.007 |
| vue-sfc | escape | 5.988 / 0.846 / 1.181 | 5.739 / 0.841 / 1.101 | 5.407 / 0.833 / 0.742 | 5.372 / 0.848 / 0.704 |
| svelte | ascii | 1.642 / 0.311 / 0.266 | 1.600 / 0.308 / 0.261 | 1.387 / 0.337 / 0.011 | 1.342 / 0.306 / 0.007 |
| svelte | escape | 5.380 / 0.656 / 1.222 | 5.215 / 0.643 / 1.078 | 4.933 / 0.664 / 0.744 | 4.840 / 0.654 / 0.696 |
| solid | ascii | 1.857 / 0.341 / 0.287 | 1.663 / 0.338 / 0.262 | 1.406 / 0.334 / 0.011 | 1.400 / 0.341 / 0.007 |
| solid | escape | 5.494 / 0.597 / 1.238 | 5.324 / 0.570 / 1.152 | 4.915 / 0.574 / 0.744 | 4.901 / 0.573 / 0.706 |
| plain | ascii | 1.967 / 0.596 / 0.279 | 1.557 / 0.270 / 0.269 | 1.619 / 0.640 / 0.012 | 1.312 / 0.268 / 0.008 |
| plain | escape | 7.126 / 2.305 / 1.222 | 6.144 / 1.598 / 1.087 | 6.485 / 2.262 / 0.744 | 5.783 / 1.591 / 0.692 |

Node shows the same mode pattern with lower absolute times. On the escaping
payload, combined lowers framework serialize p50 by about 40% (for example
React 1.182 to 0.694 ms and Svelte 1.222 to 0.696 ms) and whole-page p50 by
7.5% to 10.8%. On ASCII, raw reuse drives serialize p50 to 0.007 to 0.012 ms
and combined lowers framework wall p50 by 14.1% to 24.6%. On plain, combined
lowers wall p50 from 1.967 to 1.312 ms ASCII and from 7.126 to 5.783 ms escape.

## Limitations

- Host load rose during the run from 2.00 to 3.36 on a shared machine. Values
  are medians over three runs, and small sub-millisecond cells are sensitive to
  scheduling noise. Per-run values and wall-time iteration samples are in the
  raw files.
- Workloads are synthetic and in process: deterministic API payloads, no HTTP
  listener, network, database, authentication, browser hydration, or streaming.
  The 1,000-item `genuine-1000` case is the only page size in this run.
- Node executes the same browser-platform bundles as Goja, not a Node-native
  framework build. Node does not report allocation counters.
- `render` and `serialize` are JavaScript `performance.now()` phases from
  `Server-Timing`. The `serialize` phase builds the document string and
  bootstrap script before `new Response` encodes the body; Go wall time and the
  Go benchmark include response construction and body drain. `B/op` covers the
  whole Goja benchmark operation, not individual stages.
- The seven-variant matrix excludes `plain-fast`, which now re-exports `plain`
  after #290, and excludes the streaming React bundle. It does not establish
  HTTP throughput, sustained load, or production latency.
- Every mode request includes an explicit `?bootstrap=<mode>` query parameter;
  the earlier rerun relied on the fixture default. Values are from a separate
  measurement window and can differ slightly from the combined-only #291 rows
  because of that window and the query string in the API fetch URL.

## Reproducing

Run these commands from the PBSSR repository root (the standalone repository
root with `go.mod`, `package.json`, and `examples/`):

```sh
./scripts/bench-bootstrap-modes.sh
```

The script installs fixture dependencies if `node_modules` is absent, rebuilds
the fixture bundles, builds the Go API binary, records the environment and
bundle hashes, runs the fixture parity and fallback tests, the Goja profile,
the Goja allocation benchmark, the Node engine run, and the summarizer. It writes
to `.profiles/bootstrap-modes/` by default. Override the output directory or
measurement counts with environment variables:

```sh
PBSSR_BOOTSTRAP_MODES_OUT=.profiles/bootstrap-modes-rerun \
PBSSR_BOOTSTRAP_MODES_PROFILE_ITERS=10 \
PBSSR_BOOTSTRAP_MODES_PROFILE_WARMUP=2 \
PBSSR_BOOTSTRAP_MODES_PROFILE_RUNS=3 \
PBSSR_BOOTSTRAP_MODES_NODE_ITERS=20 \
PBSSR_BOOTSTRAP_MODES_NODE_RUNS=3 \
PBSSR_BOOTSTRAP_MODES_BENCHTIME=300ms \
PBSSR_BOOTSTRAP_MODES_BENCH_COUNT=3 \
PBSSR_BOOTSTRAP_MODES_GOMAXPROCS=4 \
./scripts/bench-bootstrap-modes.sh
```

To regenerate the summary from existing raw files:

```sh
python3 scripts/summarize-bootstrap-modes.py reports/performance/bootstrap-modes/raw
```

Committed raw evidence for this run:

- [`raw/environment.txt`](bootstrap-modes/raw/environment.txt): versions,
  settings, lockfile hashes, bundle sizes and hashes, and pre/post load.
- [`raw/verify.txt`](bootstrap-modes/raw/verify.txt): bootstrap mode parity
  and snapshot fallback tests, including `eligible-raw-reuse`.
- [`raw/engine-go-profile.json`](bootstrap-modes/raw/engine-go-profile.json)
  and [`raw/engine-go-profile.txt`](bootstrap-modes/raw/engine-go-profile.txt):
  Goja per-run and per-iteration profile results with input hashes.
- [`raw/engine-go-bench.txt`](bootstrap-modes/raw/engine-go-bench.txt): Goja
  allocation benchmark samples and metrics.
- [`raw/engine-node.json`](bootstrap-modes/raw/engine-node.json) and
  [`raw/engine-node.txt`](bootstrap-modes/raw/engine-node.txt): Node engine
  results and body hashes.
- [`raw/summary.txt`](bootstrap-modes/raw/summary.txt): generated correctness
  checks and complete timing and allocation tables with repeated-run columns.
