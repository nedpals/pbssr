# Compiled SSR and Go runtime tuning benchmarks (2026-12-18)

This report records local measurements for the 1,000-item and 20-item SSR
catalog fixtures on top of PR A (`pbssr/goja-upgrade-and-fast-paths`). It
covers the Goja `33019b5bd0fd` and streaming coalescing rebaseline, compiled
framework variants (Preact precompiled JSX, Svelte 5, SolidJS, Vue 3 compiled
SFC, and a plain fast-escape variant), an escaping-heavy Unicode payload, and
Go PGO, `GOGC`, and `GOMEMLIMIT` experiments.

All numbers below were measured on this machine. No values are estimated or
carried over from the earlier 2026-12-15 profile. That profile remains the
historical reference for the pre-PR-A baseline in
[profiling-1000-items.md](profiling-1000-items.md).

## Environment and reproduction

- Date: 2026-12-18.
- Hardware: Apple M3, 8 physical CPUs and 8 logical CPUs, arm64.
- OS: macOS 14.6.1 (Darwin 23.6.0).
- Go: `go1.27.0 darwin/arm64` (module-selected toolchain). Benchmarks used
  `-cpu=4`.
- Goja: `github.com/dop251/goja v0.0.0-20261217183848-33019b5bd0fd` on the
  measured branch. The pre-PR-A rebaseline checkout used
  `v0.0.0-20261117132507-c18a77e471d9`.
- Node: `v24.18.0`. pnpm: `11.9.0`.
- Fixture packages: React 19.3.1, react-dom 19.3.1, Preact 10.29.8,
  preact-render-to-string 6.8.3, Svelte 5.61.1,
  `@sveltejs/vite-plugin-svelte` 6.2.4, SolidJS 1.9.21, vite-plugin-solid
  2.11.10, Vue 3.5.47, `@vue/server-renderer` 3.5.47, Vite 6.4.6, esbuild
  0.25.12, TypeScript 5.9.3.
- Host conditions: shared machine, with reported load averages around 2.2 to
  2.6 during the measurements. Treat run-to-run variation as part of the
  result.

From the repository root:

```sh
pnpm install --frozen-lockfile && pnpm run build
cd examples/ssr-fixtures
pnpm install --frozen-lockfile && pnpm run build
PBSSR_REQUIRE_FIXTURES=1 go vet ./...
PBSSR_REQUIRE_FIXTURES=1 go test -race -count=1 ./...
```

Variant benchmarks and phase reports:

```sh
cd examples/ssr-fixtures

go test -run '^$' -bench '^BenchmarkItems1000RenderVariants$' \
  -benchmem -benchtime=500ms -count=5 -cpu=4 .

PBSSR_PROFILE_ITEMS=1 PBSSR_PROFILE_ITERS=20 PBSSR_PROFILE_WARMUP=3 \
  go test -count=1 -cpu=4 -run '^TestProfileItems1000RenderVariants$' -v .

PBSSR_PROFILE_ITEMS=1 PBSSR_PROFILE_ITERS=20 PBSSR_PROFILE_WARMUP=3 \
  go test -count=1 -cpu=4 -run '^TestProfileItems1000$' -v .
```

The variant benchmark runs 33 subbenchmarks: 8 base renderers at 1,000 items
and `?limit=20`, each on the standard ASCII payload and on `?charset=escape`,
plus the existing `react-limit-100` case. Each table row uses the median of 5
benchmark runs for `ns/op`, `B/op`, and `allocs/op`. The profile wall p50 uses
the separate 20-iteration report with 3 warmups.

The component implementation and build notes are in
[Compiled SSR variants](#compiled-ssr-variants) below. The Go PGO and GC
experiments use the reproducible script
[`scripts/bench-pgo-gc.sh`](../../scripts/bench-pgo-gc.sh), and the runtime
semantics follow Go's [GC guide](https://go.dev/doc/gc-guide) and
[PGO guide](https://go.dev/doc/pgo).

From the repository root:

```sh
./scripts/bench-pgo-gc.sh
```

The script writes raw runs, `cpu.pprof`, and summaries under the gitignored
`.profiles/pgo-gc/` directory. When overriding `PBSSR_PGO_GC_DIR`, pass an
absolute path because the script changes directories. It always collects a
fresh fixture CPU profile of `BenchmarkItems1000FullPooled` from 20 iterations
by default (`PBSSR_PGO_GC_PROFILE_BENCHTIME=20x`); it has no option to supply
an existing profile. Its defaults are `-cpu=4`, PGO comparison at
`-benchtime=500ms -count=6`, and GC benchmarks of
`BenchmarkItems1000FullParallel` at `-benchtime=750ms -count=3`. The script
runs four GC configurations: `GOGC=100`, `200`, and `400` with `GOMEMLIMIT`
unset, plus `GOGC=200` with `GOMEMLIMIT` set from `PBSSR_PGO_GC_MEMLIMIT`
(default `256MiB`). The GC benchmark uses the fixture's fixed
`MaxConcurrent: 4` render slots; `-cpu` also sets `GOMAXPROCS` and the
parallel benchmark worker count, so raising `PBSSR_PGO_GC_CPU` alone does not
raise render concurrency above four slots. The script reports median `ns/op`,
derived render rates (benchmark rates, not HTTP throughput), `B/op`,
`allocs/op`, and peak process RSS sampled with `ps -o rss=`. It does not
record p95 latency or sustained heap, and its fixture profile is local to this
synthetic workload, not a production profile.

| Variable | Default | Effect |
| --- | --- | --- |
| `PBSSR_PGO_GC_DIR` | `.profiles/pgo-gc` | Output directory; use an absolute path when overriding |
| `GO` | `go` | Go compiler and toolchain command |
| `PBSSR_PGO_GC_CPU` | `4` | `-cpu` value for profile, PGO, and GC runs |
| `PBSSR_PGO_GC_PROFILE_BENCHTIME` | `20x` | Iterations for fixture CPU profile collection |
| `PBSSR_PGO_GC_BENCHTIME` | `500ms` | PGO comparison benchmark duration |
| `PBSSR_PGO_GC_COUNT` | `6` | PGO comparison repetitions |
| `PBSSR_PGO_GC_GC_BENCHTIME` | `750ms` | GC benchmark duration |
| `PBSSR_PGO_GC_GC_COUNT` | `3` | GC benchmark repetitions |
| `PBSSR_PGO_GC_MEMLIMIT` | `256MiB` | `GOMEMLIMIT` for the `gogc-200-memlimit` configuration |
| `PBSSR_PGO_GC_REBUILD` | `0` | Set to `1` to rebuild fixture bundles |

To rerun the GC comparison under a different memory budget, set
`PBSSR_PGO_GC_MEMLIMIT` (it applies only to the `gogc-200-memlimit`
configuration; the other configurations leave `GOMEMLIMIT` unset) and
`PBSSR_PGO_GC_CPU` if needed before invoking the script. For p95 latency and
sustained heap under representative load, collect request latency, throughput,
process RSS, and periodic Go runtime metrics such as `/gc/heap/live:bytes` and
`/memory/classes/heap/objects:bytes` from production telemetry or a sustained
load test. The existing
[`scripts/profile-1000-items.sh`](../../scripts/profile-1000-items.sh) /
`TestProfileItems1000` report is supplementary only: it records sequential
wall p50/p95 (including cached hits) and two post-forced-GC `HeapAlloc`
snapshots, not sustained concurrent p95 or heap. Matched concurrent Goja/Node
p95, throughput, and RSS measurements are recorded in
[matched-ssr-baseline.md](matched-ssr-baseline.md) and
[matched-ssr-rerun.md](matched-ssr-rerun.md).

## Goja PR #925 and streaming coalescing rebaseline

To measure the PR A change on the same host, the pre-PR-A tree at `6ab6a388`
was extracted with `git archive` into a temporary directory, its fixture was
built with the same installed package versions, and the same benchmark
commands were run against both trees:

```sh
go test -run '^$' -bench '^BenchmarkItems1000FullPooled$' \
  -benchmem -benchtime=500ms -count=5 -cpu=4 .
go test -run '^$' -bench '^BenchmarkItems1000RenderVariants$/^react$' \
  -benchmem -benchtime=500ms -count=5 -cpu=4 .
go test -run '^$' -bench '^BenchmarkItems1000StreamServeFetch$' \
  -benchmem -benchtime=500ms -count=5 -cpu=4 .
```

Each row is the median of 5 runs. Allocation bytes are reported as `B/op`;
allocation object counts are reported separately as `allocs/op`.

| Benchmark | Metric | `c18a77e` baseline (`6ab6a388`) | `33019b5bd0fd` (PR A) | Delta |
| --- | --- | ---: | ---: | ---: |
| `BenchmarkItems1000FullPooled` | wall time | 167.940 ms | 150.510 ms | -10.4% |
| `BenchmarkItems1000FullPooled` | `B/op` | 98,252,685 | 64,665,872 | -34.2% |
| `BenchmarkItems1000FullPooled` | `allocs/op` | 2,130,217 | 1,566,247 | -26.5% |
| `BenchmarkItems1000RenderVariants/react` | wall time | 167.005 ms | 150.213 ms | -10.1% |
| `BenchmarkItems1000RenderVariants/react` | `B/op` | 98,252,260 | 64,664,698 | -34.2% |
| `BenchmarkItems1000RenderVariants/react` | `allocs/op` | 2,130,201 | 1,566,232 | -26.5% |
| `BenchmarkItems1000StreamServeFetch` | wall time | 250.468 ms | 202.976 ms | -19.0% |
| `BenchmarkItems1000StreamServeFetch` | `B/op` | 162,157,984 | 82,862,632 | -48.9% |
| `BenchmarkItems1000StreamServeFetch` | `allocs/op` | 5,338,064 | 3,291,240 | -38.3% |
| `BenchmarkItems1000StreamServeFetch` | `writes+flushes` | 302 | 42 | -86.1% |

The streaming row is 302 writes plus flushes in the baseline (151 writes and
151 flushes) versus 42 in the new code. The phase report confirms the split is
21 writes and 21 flushes, with TTFB p50 of 0.851 ms and total wall p50 of
204.160 ms. The benchmark's average TTFB metric moved from 1.153 ms to
1.165 ms, which is within run-to-run noise; coalescing reduced the number of
write and flush round trips without changing the early shell flush. The Goja
upgrade also removed a large share of allocation bytes on the React page
(34.2% lower) and on the streamed page (48.9% lower), while allocation object
counts fell 26.5% and 38.3% respectively.

## Compiled SSR variants

### Mechanisms and implementation notes

- **`preact-precompiled`**: `@pracht/preact-ssr-precompile` 0.2.0 was checked
  before writing a local transform. Its package metadata requires
  `vite ^8.0.0`, and its implementation imports `parseSync` from `vite`. This
  fixture uses Vite 6.4.6, whose exports include `parseAst` and `parseAstAsync`
  but no `parseSync`, so the package was not compatible with the existing
  fixture pipeline and was not added. Instead, `build.mjs` contains a minimal
  build-time TypeScript AST transform for the fixture's intrinsic JSX
  elements. It emits `jsxTemplate([...], ...)` calls using the official
  `jsxTemplate`, `jsxAttr`, and `jsxEscape` exports of `preact/jsx-runtime`
  from Preact 10.29.8, and leaves component elements on esbuild's regular
  automatic Preact JSX runtime. The built bundle contains two template arrays
  (`__pb_tpl_1` and `__pb_tpl_2`) and helper calls. Its output is 489,913 bytes,
  matching standard Preact, and the DOM projection test agrees with standard
  Preact.
- **`svelte`**: `src/items-svelte/Items1000.svelte` is compiled by the existing
  `@sveltejs/vite-plugin-svelte` pipeline in `build.mjs` with the same Goja
  server plugin already used by the Svelte app fixture. The entry uses
  `render` from `svelte/server`. The 498,946-byte response includes Svelte's
  hydration and whitespace markers.
- **`solid`**: `src/items-solid/Items1000.tsx` is compiled by the existing
  `vite-plugin-solid` pipeline with `solid({ ssr: true })` and rendered with
  `renderToString` from `solid-js/web`. Solid adds hydration attributes such
  as `data-hk`, which explains the larger 522,826-byte response; the semantic
  catalog DOM matches the other variants.
- **`vue-sfc`**: `src/items-vue/Items1000.vue` is a real `.vue` single-file
  component compiled at build time with the already installed
  `vue/compiler-sfc` 3.5.47. `compileScript` runs with `inlineTemplate: true`
  and `templateOptions: { ssr: true }`, producing Vue's optimized
  string-concatenation `ssrRender` function that uses `_push`,
  `ssrRenderAttrs`, `ssrInterpolate`, and `ssrRenderList` from
  `vue/server-renderer`. The fixture renders through `createSSRApp` and
  `renderToString`; no handwritten `h()` template is used. The 489,929-byte
  response includes Vue's `v-for` fragment markers.
- **`plain-fast` (pre-#276)**: `src/items-1000-plain-fast.ts` imported the
  production `escapeHtml`, `escapeRawBootstrapJson`, and `serializeBootstrap`
  helpers from `pbssr/js/server.ts` (`../../../js/server.ts` in the fixture).
  When the request was unpaginated, the bootstrap reused the raw JSON text
  returned by `/api/items` and passed it through `escapeRawBootstrapJson`
  without a second `JSON.stringify`. When `?limit=` sliced the payload, it fell
  back to `serializeBootstrap(pagePayload)`. The markup used the same
  `.map(...).join` shape as the legacy plain variant so the escaping and
  bootstrap helpers were the main difference.
- **`plain` (pre-#276)**: the legacy variant, with the 5-regex `escapeHTML`
  helper in `items-1000-shared.ts` and `escapeScriptJSON` for the bootstrap.
- **Fixture bootstrap controls (`#276`)**: every `items-1000-*` fixture accepts
  `?bootstrap=legacy|escape|raw|combined`. `legacy` selects the pre-#276 path,
  `escape` uses the public helpers while reserializing, `raw` reuses eligible
  raw JSON with the legacy escaper, and `combined` uses the public helpers plus
  eligible raw reuse. The measurements in this report used the pre-#276 path,
  except `plain-fast`, which already combined fast escaping with raw reuse;
  fixture requests now default to `combined`. Matched before/after #276
  measurements are not included in this report.
- **Escaping-heavy payload**: the fixture API serves a deterministic payload
  when the request includes `?charset=escape`. The payload embeds `&`, `<`,
  `>`, `"`, `'`, `</script><img src=x onerror=alert(1)>`, emoji, CJK text, and
  accented UTF-8 in item titles, categories, summaries, and `generatedAt`.
  The API handler serializes this payload with `SetEscapeHTML(false)` so the
  raw JSON contains literal `<`, `>`, and `&` characters; renderers and the
  bootstrap path must escape them safely. `TestItems1000CompiledVariants`
  checks all five new variants at 1,000 and 20 items on both payloads,
  validates `__PB_SSR_DATA__` JSON, asserts the semantic DOM structure against
  standard Preact and the expected payload, and verifies escaping safety (one
  `<script` and one `</script>` occurrence, no literal `<img>` element, no
  event handler attributes, and no raw `<`, `>`, or `&` in the bootstrap
  script).
- **20-item cases**: `?limit=20` still fetches and parses the full
  198,668-byte standard API JSON, then slices the rendered items and truncates
  the bootstrap payload while keeping `data-total="1000"`.

### 1,000-item ASCII catalog

| Variant | Profile wall p50 (ms) | Bench median (ms) | `B/op` | `allocs/op` | Body bytes |
| --- | ---: | ---: | ---: | ---: | ---: |
| React 19 | 150.655 | 150.079 | 64,662,234 | 1,566,222 | 497,929 |
| Preact 10 | 85.844 | 85.240 | 83,004,940 | 1,348,674 | 489,913 |
| Preact precompiled | 22.381 | 22.262 | 21,972,175 | 227,227 | 489,913 |
| SolidJS | 14.836 | 14.621 | 14,208,856 | 215,963 | 522,826 |
| Svelte 5 | 10.056 | 10.011 | 11,210,144 | 138,200 | 498,946 |
| Vue 3 compiled SFC | 9.092 | 9.125 | 11,290,016 | 115,365 | 489,929 |
| Plain JS legacy regex | 13.304 | 13.846 | 24,045,202 | 282,243 | 489,913 |
| Plain JS fast escape + raw bootstrap | 4.383 | 4.061 | 6,957,334 | 62,148 | 489,913 |

### 20-item ASCII catalog

| Variant | Profile wall p50 (ms) | Bench median (ms) | `B/op` | `allocs/op` | Body bytes |
| --- | ---: | ---: | ---: | ---: | ---: |
| React 19 | 5.559 | 5.357 | 4,381,393 | 67,685 | 10,261 |
| Preact 10 | 3.826 | 3.682 | 3,565,936 | 67,219 | 10,085 |
| Preact precompiled | 2.158 | 2.401 | 2,310,392 | 44,510 | 10,085 |
| SolidJS | 2.035 | 2.317 | 2,275,934 | 44,325 | 10,736 |
| Svelte 5 | 1.953 | 2.238 | 2,147,166 | 43,010 | 10,298 |
| Vue 3 compiled SFC | 2.111 | 2.407 | 2,699,236 | 43,146 | 10,101 |
| Plain JS legacy regex | 2.170 | 2.182 | 2,252,140 | 45,513 | 10,085 |
| Plain JS fast escape + raw bootstrap | 1.834 | 2.047 | 1,923,823 | 41,538 | 10,085 |

### Escaping-heavy Unicode payload, 1,000 items

| Variant | Profile wall p50 (ms) | Bench median (ms) | `B/op` | `allocs/op` | Body bytes |
| --- | ---: | ---: | ---: | ---: | ---: |
| React 19 | 210.046 | 208.222 | 112,602,677 | 1,801,548 | 856,010 |
| Preact 10 | 141.513 | 140.157 | 131,355,680 | 1,693,034 | 799,981 |
| Preact precompiled | 73.993 | 73.570 | 66,028,440 | 389,539 | 799,981 |
| SolidJS | 32.217 | 32.334 | 57,816,559 | 364,297 | 802,891 |
| Svelte 5 | 28.123 | 27.791 | 55,225,171 | 295,557 | 779,014 |
| Vue 3 compiled SFC | 61.598 | 60.982 | 60,440,192 | 353,870 | 842,008 |
| Plain JS legacy regex | 35.525 | 35.723 | 82,202,896 | 563,709 | 841,992 |
| Plain JS fast escape + raw bootstrap | 22.035 | 22.119 | 53,223,995 | 287,489 | 841,992 |

### Escaping-heavy Unicode payload, 20 items

| Variant | Profile wall p50 (ms) | Bench median (ms) | `B/op` | `allocs/op` | Body bytes |
| --- | ---: | ---: | ---: | ---: | ---: |
| React 19 | 7.682 | 7.712 | 6,272,602 | 78,476 | 17,504 |
| Preact 10 | 5.748 | 5.717 | 5,455,493 | 80,143 | 16,355 |
| Preact precompiled | 4.541 | 4.525 | 4,120,915 | 53,833 | 16,355 |
| SolidJS | 3.616 | 3.872 | 4,084,360 | 53,387 | 16,403 |
| Svelte 5 | 3.734 | 3.696 | 3,954,964 | 52,245 | 15,968 |
| Vue 3 compiled SFC | 4.527 | 4.410 | 4,605,189 | 53,975 | 17,222 |
| Plain JS legacy regex | 3.641 | 3.687 | 4,321,449 | 57,228 | 17,206 |
| Plain JS fast escape + raw bootstrap | 3.427 | 3.465 | 3,781,879 | 51,786 | 17,206 |

### Observations

- At 1,000 items on the ASCII payload, Vue 3 compiled SFC (9.092 ms wall
  p50), Svelte 5 (10.056 ms), and SolidJS (14.836 ms) are 10x to 16x faster
  than React 19 (150.655 ms) and allocate 11.2 MB to 14.2 MB per render versus
  64.7 MB for React. Precompiled Preact reduces the Preact 10 route from
  85.844 ms to 22.381 ms (3.8x faster) and from 83.0 MB to 22.0 MB `B/op`
  (73.5% lower), while staying close to the standard Preact component source
  model.
- The `plain-fast` variant uses `pbssr/js/server.ts` helpers backed by
  Goja-native `RegExp.test()` fast paths and single-pass `replace()` with
  static lookup maps (updated in PR A commit `1a0e631e`). On the 1,000-item
  ASCII payload, `plain-fast` drops to 4.383 ms wall p50 (4.061 ms bench
  median), 6.96 MB `B/op`, and 62,148 `allocs/op`, beating legacy `plain` by
  3.3x on time, 71% on bytes, and 78% on allocations (render 1.357 ms and
  serialize 0.823 ms versus 8.122 ms and 3.080 ms in legacy `plain`). An
  earlier PR A draft used per-character `charCodeAt` JS loops in `server.ts`,
  which regressed `plain-fast` to 72.954 ms ASCII and 120.333 ms escaping-heavy
  because Goja interprets JS character loops whereas `RegExp.test()` and
  `replace()` execute inside compiled Go. Switching to `RegExp.test()` plus a
  static lookup map kept the zero-allocation clean-ASCII fast path while making
  escaping-heavy 1,000-item rendering 22.035 ms p50 (22.119 ms bench median),
  the fastest variant on both payloads.
- The escaping-heavy payload slows every renderer and grows the output as
  expected. `plain-fast` (22.035 ms), Svelte 5 (28.123 ms), and SolidJS
  (32.217 ms) lead the 1,000-item escaping workload, followed by legacy plain
  (35.525 ms), Vue SFC (61.598 ms), precompiled Preact (73.993 ms), Preact 10
  (141.513 ms), and React 19 (210.046 ms). React's markup grows from 497,929 to
  856,010 bytes because entity escaping expands the payload-bearing fields. The
  escaping tests confirm that each variant keeps the injected `</script>` text
  inside escaped text or JSON `\u003c` escapes.
- At 20 items, most compiled variants cluster around 2.0 ms to 2.4 ms bench
  median, with React at 5.357 ms and legacy plain at 2.182 ms. At this small
  size, the fixed fetch, parse, and document overhead is a larger share of
  total time. The escaping 20-item cases show the same ordering trend.

## Go PGO and GOGC / GOMEMLIMIT results

### PGO (`-pgo=off` versus `-pgo=cpu.pprof`)

Go's [PGO guide](https://go.dev/doc/pgo#collecting-profiles) recommends
profiles from representative production behavior and notes that
microbenchmarks are usually poor candidates. The script's default profile
comes from this fixture's pooled benchmark and is only a local experiment;
PBSSR does not commit a profile or enable PGO by default. Go applies PGO only
when a build receives `-pgo=/path/to/profile.pprof` or a `default.pgo` file in
the main package directory, so keep it opt-in until repeated runs on your own
representative profile show a stable gain.

For production evaluation, collect a CPU profile from representative load
(for example with `net/http/pprof`), build with
`go build -pgo=/path/to/cpu.pprof`, and compare repeated `-pgo=off` and
`-pgo=...` runs on the same host. The tuning script always profiles its fixture
benchmark; use it only as a local experiment, not as a source of production
profiles.

The script collects a fresh profile from `BenchmarkItems1000FullPooled` and
then runs each benchmark 6 times with `-benchtime=500ms -cpu=4`. Values are
medians across the 6 runs.

| Benchmark | `-pgo=off` median | `-pgo=profile` median | Delta | `B/op` off / on | `allocs/op` off / on |
| --- | ---: | ---: | ---: | ---: | ---: |
| `BenchmarkItems1000FullPooled` | 149.306 ms | 149.973 ms | +0.45% | 64,666,665 / 64,664,282 | 1,566,250 / 1,566,244 |
| `BenchmarkItems1000RenderVariants/react` | 150.377 ms | 149.536 ms | -0.56% | 64,663,519 / 64,663,664 | 1,566,225 / 1,566,225 |
| `BenchmarkItems1000RenderVariants/svelte` | 10.036 ms | 10.041 ms | +0.05% | 11,211,372 / 11,211,006 | 138,204 / 138,202 |

PGO was not consistent across repeated runs on this shared host. An earlier
run of the same script measured 149.926 ms versus 147.630 ms on `FullPooled`
(-1.53%), 149.447 ms versus 147.362 ms on the React variant (-1.39%), and
10.011 ms versus 9.988 ms on Svelte (-0.23%). A separate alternating A/B run
of the compiled `-pgo=off` and `-pgo=cpu.pprof` test binaries (12 samples each)
measured a median of 150.722 ms off versus 149.861 ms on (-0.57%), with
overlapping ranges (149.728 to 153.168 ms off; 148.180 to 151.150 ms on). In
the final script run the 6-run ranges overlapped for all three benchmarks.
Allocations per operation did not change, as expected because PGO changes
generated code layout, not workload allocation counts. The direction and size
changed between invocations, so these measurements do not show a stable PGO
gain on this workload. These results support keeping PGO opt-in for PBSSR;
they do not show that PGO is ineffective for representative application
profiles, where Go's PGO guide reports 2% to 14% improvements on representative
benchmark programs.

### `GOGC` and `GOMEMLIMIT` on 4-slot parallel React renders

The Go runtime defaults are `GOGC=100` with `GOMEMLIMIT` unset; PBSSR does not
change them. Each configuration in the 2026-12-18 run executed
`BenchmarkItems1000FullParallel` with 4 concurrent render slots
(`MaxConcurrent: 4`) and `-cpu=4`, `-benchtime=750ms -count=3`. Peak RSS is
the highest `ps -o rss=` sample observed for the benchmark process. Go's GC
guide explains the [GOGC](https://go.dev/doc/gc-guide#GOGC) heap target and the
[soft memory limit](https://go.dev/doc/gc-guide#Memory_limit): higher `GOGC`
allows a larger heap target and reduces GC CPU cost at the expense of retained
heap and RSS.

This historical table recorded median ns/op and peak RSS; it did not record
p95 latency or sustained heap. To measure those under representative
concurrency and a memory budget, collect request latency, throughput, process
RSS, and periodic Go runtime metrics such as `/gc/heap/live:bytes` and
`/memory/classes/heap/objects:bytes` from production telemetry or a sustained
load test. The sequential
[`profile-1000-items`](profiling-1000-items.md) report is supplementary only:
it records p50/p95 and two post-forced-GC `HeapAlloc` snapshots. Matched
concurrent p95, throughput, and RSS measurements are recorded in
[matched-ssr-baseline.md](matched-ssr-baseline.md) and
[matched-ssr-rerun.md](matched-ssr-rerun.md). The tuning
script covers only the fixture's four render slots at `-cpu=4`.

| Config | `GOGC` | `GOMEMLIMIT` | Median ns/op (ms) | Renders/s | `B/op` | `allocs/op` | Peak RSS (MiB) |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| `gogc-100` | 100 | unset | 51,588,771 (51.59) | 19.38 | 64,618,151 | 1,565,813 | 98.2 |
| `gogc-200` | 200 | unset | 48,033,718 (48.03) | 20.82 | 64,615,322 | 1,565,798 | 128.7 |
| `gogc-400` | 400 | unset | 42,415,554 (42.42) | 23.58 | 64,609,647 | 1,565,750 | 244.0 |
| `gogc-200-memlimit` | 200 | 256MiB | 48,308,197 (48.31) | 20.70 | 64,613,388 | 1,565,771 | 126.9 |

Relative to default `GOGC=100`, `GOGC=200` raised parallel throughput from
19.38 to 20.82 renders/s (+7.4%) while peak RSS rose from 98.2 to 128.7 MiB.
`GOGC=400` reached 23.58 renders/s (+21.7%) at 244.0 MiB peak RSS (2.48x the
default peak). An earlier run of the same script measured 19.23, 20.73, and
23.61 renders/s for the three settings, with 101.6, 128.0, and 282.3 MiB
peak RSS; throughput gains repeated at about +7% to +8% and +22%, while the
peak RSS samples varied on the shared host. Allocations per operation stayed
effectively constant across settings. Raising `GOGC` trades GC CPU and
throughput against retained heap, RSS, and latency under concurrency; Go's GC
guide notes that doubling `GOGC` roughly doubles heap memory overhead and
halves GC CPU cost. Keep the default `GOGC=100` as the starting point and
choose a higher value only for a measured workload and memory budget.

`GOGC=200` with `GOMEMLIMIT=256MiB` sampled a peak RSS of 126.9 MiB, below
the configured 256 MiB, and its median throughput tracked `GOGC=200` within
noise. The benchmark sampled RSS only; it did not record Go's
`Sys - HeapReleased` or GC limiter activity, so whether the limit bound is
unknown. This run therefore does not demonstrate limit or thrashing behavior,
or a throughput win. `GOMEMLIMIT` itself is a soft limit on the Go runtime's
memory (`Sys - HeapReleased` in `runtime.MemStats`), not a hard process RSS
cap. The runtime may exceed it when live heap grows or when the GC CPU limit
delays collection, and a limit set too low can cause GC thrashing.

### Cached response comparison

The 2026-12-18 fixture used `BundleFile(...).WithDevReload()`, so every cache
hit checked the bundle revision by reading the whole file. In the standalone
`TestProfileItems1000` run, that dev-reload cached hit had wall p50 0.267 ms
versus 150.053 ms for the full render (561.5x faster), and a direct
`ResponseCache` benchmark measured a median 338,845 ns (0.339 ms) per cached
hit with 1,416,117 `B/op` and 65 `allocs/op`. Those figures reflect
dev-reload behavior and predate PR #282's streaming digest fast path.

Issue #274 was closed by PR #282, which separated immutable production bundles
from `WithDevReload()` and streamed the digest on unchanged dev-reload checks.
These `ResponseCache` benchmarks run in-process and fully drain response
bodies to `io.Discard`; they exclude HTTP transport and network. Parallel rows
report amortized `ns/op` with aggregate throughput, not per-request latency,
and derived req/s figures are benchmark rates rather than real HTTP
throughput. Matched medians reported by #282 on Apple M3 (`-count=5`): a
cached hit on an immutable production bundle took 2,221 ns (450,248 req/s)
single and 1,432 ns (698,324 req/s) parallel, with 6,456 `B/op`;
`WithDevReload()` took 244,594 ns (4,088 req/s) single and 250,934 ns
(3,985 req/s) parallel, with 7,219 `B/op` single and 7,272 `B/op` parallel.
The `Site` cache benchmark that records responses into
`httptest.ResponseRecorder` measured 37,731 ns (37.7 µs) per hit and
508,740 `B/op`, reflecting response-recording overhead beyond the in-process
`ResponseCache` path. The historical ~150 ms uncached figure is a separate
`TestProfileItems1000` wall p50 for a full render, not the same measurement
mode as these microbenchmarks. The full table and commands are in the next
section. Serve immutable production bundles without `WithDevReload()`; dev
reload is for development, where bundle changes must be detected on the next
request.

### Revision-check isolation and streaming-digest fix (#274, merged as #282)

Profiling `BenchmarkItems1000FullCachedHit` (`-benchtime=2s -memprofile`)
isolated the ~1.4 MB/op allocation to `Bundle.read()` (`io.ReadAll` up to
16 MiB) inside `Runtime.loadState()`, which accounted for 96.49% of total
allocated space (`8097.69 MB` / `8392.31 MB`). Two changes resolved this:

1. **Separated production vs dev-reload fixture benchmarks**: `itemsForBundle` in
   `examples/ssr-fixtures/items_1000_test.go` now uses an immutable
   production bundle (`BundleFile(bundlePath)`), while
   `BenchmarkItems1000FullCachedHitDevReload*` explicitly exercise
   `.WithDevReload()`.
2. **Streaming SHA-256 digest on unchanged dev-reload checks**: When
   `b.devReload && old != nil`, `Runtime.loadState()` now calls `Bundle.digest()`
   using a pooled 32 KiB buffer and `hash.Hash` (`sync.Pool`), returning `old`
   immediately on digest match without allocating the full bundle buffer. Full
   content-digest validation and `maxBundleBytes` / empty-bundle / I/O error
   semantics are preserved; `Bundle.read()` + `sha256.Sum256(src)` still run on
   changed bytes before compiling.

Matched medians across `-count=5` on Apple M3 (`darwin/arm64`):

| Benchmark | Median ns/op | Throughput | `B/op` | `allocs/op` |
| --- | ---: | ---: | ---: | ---: |
| `BenchmarkItems1000FullCachedHit` (before, `WithDevReload`) | 329,488 | 3,035 req/s | 1,416,203 | 65 |
| `BenchmarkItems1000FullCachedHitParallel` (before, `WithDevReload`) | 339,107 | 2,949 req/s | 1,416,202 | 65 |
| `BenchmarkItems1000FullCachedHit` (after, immutable) | 2,221 | 450,248 req/s | 6,456 | 31 |
| `BenchmarkItems1000FullCachedHitParallel` (after, immutable) | 1,432 | 698,324 req/s | 6,456 | 31 |
| `BenchmarkItems1000FullCachedHitDevReload` (after, `WithDevReload`) | 244,594 | 4,088 req/s | 7,219 | 41 |
| `BenchmarkItems1000FullCachedHitDevReloadParallel` (after, `WithDevReload`) | 250,934 | 3,985 req/s | 7,272 | 41 |
| `BenchmarkItems1000SiteCachedHit` (immutable `MapFS`) | 4,129 | 242,189 req/s | 8,356 | 57 |
| `BenchmarkItems1000SiteCachedHitRecorded` (immutable `MapFS`) | 37,731 | 26,503 req/s | 508,740 | 62 |
| `BenchmarkItems1000SiteCachedHitParallel` (immutable `MapFS`) | 2,104 | 475,285 req/s | 8,355 | 57 |

Isolated `CheckedRevision` and `ResponseCache` microbenchmarks (`-count=5`):

| Benchmark | Median ns/op | `B/op` | `allocs/op` |
| --- | ---: | ---: | ---: |
| `BenchmarkCheckedRevisionImmutable` | 5.022 | 0 | 0 |
| `BenchmarkCheckedRevisionDevReload/small` | 9,383 | 870 | 10 |
| `BenchmarkCheckedRevisionDevReload/600KB` | 251,662 | 865 | 10 |
| `BenchmarkResponseCacheLookupImmutable` | 1,261 | 1,232 | 20 |
| `BenchmarkResponseCacheLookupDevReload` (600 KB) | 252,505 | 2,081 | 30 |
| `BenchmarkResponseCacheInvalidate` | 16.43 | 0 | 0 |
| `BenchmarkResponseCacheInvalidatePrefix` | 505.8 | 0 | 0 |
| `BenchmarkResponseCachePurge` | 11.57 | 0 | 0 |

Commands (from the repository root):
- `cd examples/ssr-fixtures && go test -run=^$ -bench='^BenchmarkItems1000(Full|Site)CachedHit' -benchmem -count=5 .`
- `go test -run=^$ -bench='^BenchmarkCheckedRevision' -benchmem -count=5 ./runtime`
- `go test -run=^$ -bench='^BenchmarkResponseCache' -benchmem -count=5 .`

## Practical recommendations

1. **Use a compiled framework for large SSR listings when the component model
   allows it.** Vue 3 compiled SFC, Svelte 5, and SolidJS all cut the
   1,000-item wall time to roughly 9 to 15 ms and allocation bytes to roughly
   11 to 14 MB, compared with 150 ms and 65 MB for React 19 on this host.
   Vue SFC and Svelte 5 were the fastest and allocated the least in this run;
   SolidJS was close behind with a larger response due to hydration
   attributes. Keep hydration and DOM verification in the build pipeline.
2. **If the application stays on Preact, adopt the precompiled JSX build
   transform.** The local `jsxTemplate` transform cut the 1,000-item Preact
   route from 85.844 ms to 22.381 ms and from 83.0 MB to 22.0 MB `B/op`. The
   npm plugin was not compatible with Vite 6 in this fixture; the minimal
   transform in `build.mjs` preserves the standard component source and
   produces the same 489,913-byte output as standard Preact.
3. **Use `escapeHtml` and `escapeRawBootstrapJson` from `pbssr/server` for
   plain templates or raw Go JSON payloads.** Backed by Goja-native
   `RegExp.test()` fast paths and static lookup maps, `plain-fast` reached
   4.061 ms bench median and 6.96 MB `B/op` on the 1,000-item ASCII catalog
   (3.3x faster and 71% fewer bytes than the 5-regex legacy template) and
   22.119 ms on the escaping-heavy Unicode payload. Avoid hand-written
   per-character JS loops for large strings in Goja.
4. **Keep public, repeatable pages on `ResponseCache`.** In-process,
   fully-drained benchmarks measured an immutable production bundle at about
   2.2 µs per hit single-threaded and about 1.4 µs amortized `ns/op` in the
   parallel benchmark (aggregate throughput, not per-request latency); these
   exclude HTTP transport and network, so derived rates are benchmark rates,
   not real HTTP throughput. `WithDevReload()` took about 0.24-0.25 ms. Keep
   `WithDevReload()` for development and serve immutable production bundles
   without it. The recorded-response `Site` benchmark measured about 37.7 µs
   per hit and 508,740 `B/op`. The separate historical ~150 ms wall p50 for a
   full render used a different measurement mode. This remains the largest
   single latency reduction for repeatable catalog traffic.
5. **Keep PGO opt-in and verify it with repeated runs.** Go's
   [PGO guide](https://go.dev/doc/pgo#collecting-profiles) recommends
   production profiles over microbenchmarks. The fixture profile showed a
   1.5% median reduction in one script run, a 0.45% regression on
   `FullPooled` in another, and a -0.6% median difference with overlapping
   ranges in an alternating A/B comparison. Allocations did not change.
   Collect a representative profile from your own workload, build with
   `-pgo=...`, and compare repeated A/B runs before adopting it; no fixture
   profile is committed or enabled by default.
6. **Start with default Go runtime settings and tune `GOGC` only with memory
   headroom.** `GOGC=200` gave about 7% to 8% more parallel throughput at
   roughly 30% more peak RSS; `GOGC=400` gave about 22% more throughput at
   about 2.5x to 2.8x the default peak RSS. `GOMEMLIMIT` is a soft Go runtime
   memory limit, not an RSS cap; set it below a container memory budget with
   headroom for memory the runtime does not account for, and watch for GC
   thrashing if live heap approaches it. With `GOMEMLIMIT=256MiB`, sampled
   peak RSS was 126.9 MiB, below the configured 256 MiB, and throughput stayed
   similar to `GOGC=200`; the benchmark did not measure Go runtime memory or
   limiter activity, so limit binding is unknown and the run does not show
   limit behavior or a throughput win. Record throughput, p95 latency, peak
   RSS, sustained heap, and periodic Go runtime metrics such as
   `/gc/heap/live:bytes` and `/memory/classes/heap/objects:bytes` under
   representative load before changing defaults; matched concurrent
   p95/throughput/RSS measurements are recorded in
   [matched-ssr-baseline.md](matched-ssr-baseline.md) and
   [matched-ssr-rerun.md](matched-ssr-rerun.md). See the
   [GC guide](https://go.dev/doc/gc-guide#Memory_limit).

## Limitations

- The workload is synthetic: a pre-serialized in-process API, no database,
  network, authentication, or browser hydration. Measurements include Go
  request handling, in-process Fetch, JSON parsing, render, document assembly,
  and response draining for a single shared host.
- Benchmarks ran on a shared machine with background activity. Profile wall
  p50s and benchmark medians come from separate runs and use different sample
  counts; compare magnitudes and relative ordering rather than exact
  microsecond differences.
- DOM equivalence tests compare a semantic projection of the catalog
  structure: `data-total` and `data-generated-at` values, the heading, every
  item's `data-item-id`, `article`, `h2`, `p`, and `dl` label/value pairs.
  They intentionally ignore comments, whitespace-only text nodes, and extra
  hydration attributes such as Solid's `data-hk`, which explains response byte
  differences between frameworks.
- The escaping payload uses a fixed deterministic stress string. It exercises
  `&`, `<`, `>`, `"`, `'`, `</script><img ...>`, emoji, CJK, and accented
  UTF-8, but it is not a fuzzing result or a substitute for application data.
- The PGO profile was collected from this fixture workload with the
  module-selected Go 1.27.0 toolchain. PGO gains depend on workload and
  binary; re-profile for other bundles. `GOGC` and `GOMEMLIMIT` numbers were
  measured with 4 concurrent slots and 4 logical CPUs; higher concurrency or
  other page sizes can shift both peak RSS and throughput. `GOMEMLIMIT` is a
  soft Go runtime memory limit, not an RSS cap; the 256MiB run sampled RSS
  only and did not record Go runtime memory (`Sys - HeapReleased`) or GC
  limiter activity, so limit binding is unknown. The historical GOGC table
  did not record p95 latency or sustained heap; use production telemetry,
  periodic Go runtime metrics, or the matched concurrent measurements in
  [matched-ssr-baseline.md](matched-ssr-baseline.md) and
  [matched-ssr-rerun.md](matched-ssr-rerun.md) for those under representative
  concurrency and memory budget. The sequential `profile-1000-items` report is
  supplementary only.
- The original cached-hit section above measured the fixture before PR #282
  (issue #274) separated immutable production bundles from `WithDevReload()`;
  see "Revision-check isolation and streaming-digest fix (#274, merged as
  #282)" for both configurations measured side by side.
