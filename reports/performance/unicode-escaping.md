# Controlled Unicode escaping profile and native prototype (2026-12-20)

**Status:** experimental local investigation at `bb9ba6b6`; production helpers
and runtime behavior are current and unchanged.

This report documents the investigation in #275. It separates ASCII and Unicode
inputs from escaping frequency with a controlled 1,000-item grid, shows where
the time and allocations go, and evaluates a test-only native escaping
prototype. The production JavaScript helpers in `js/server.ts` are unchanged.

The controlled grid is distinct from the 2026-12-18 escaping-heavy fixture in
[compiled-ssr-and-tuning.md](compiled-ssr-and-tuning.md). That fixture combined
more Unicode bytes, different field lengths and frequent escaping in one
workload. Its 22.035 ms `plain-fast` figure is historical evidence for that
fixture, not a measurement of the cost of Unicode by itself.

## Outcome

Escaping frequency caused most of the added render and serialization cost.
Adding the same 17,336 special code units at matching positions raised JS-mode
full-page p50 from 4.296 ms to 13.207 ms for ASCII and from 12.331 ms to
22.492 ms for Unicode. Markup render grew by 6.09 ms and 6.41 ms, and bootstrap
serialization by 2.13 ms and 2.45 ms.

Unicode without escaping still cost about 8.0 ms more than ASCII at this size.
The equal code-unit inputs produced 1.7x to 1.8x more UTF-8 JSON and HTML bytes.
JSON parsing, text decoding, string concatenation and the response body UTF-8
boundary accounted for the difference; 3.49 ms of the 12.331 ms `unicode-clean`
page was `new Response(html)`, compared with 0.028 ms for `ascii-clean`.

The test-only native prototype preserved behavior and reduced escape costs. It
matched an independent UTF-16 code-unit reference, the existing JS helpers,
astral pairs, lone surrogates, script-context escapes and the portable
fallback. Pooled HTTP full-page benchmarks improved by 54.6% on
`ascii-escape` and 26.0% on `unicode-escape`, with 71% fewer allocation
objects on both. Clean-page gains were small and noisy: 12.5% ASCII and 3.4%
Unicode pooled, 14.4% and 4.6% fresh.

Production keeps the original JS helpers. The prototype lives in
`experiments/unicodeescaping/native_escape_test.go` and binds private globals
through `runtime.ModuleFunc` in the experiment runtime. Remaining Unicode costs
in JSON parsing and `Response` encoding would still dominate after wiring the
escape prototype, so integration needs its own interface and security review.

## Controlled workload

`experiments/unicodeescaping` contains its own bundle entry, payload generator,
tests, benchmarks and profile script. It does not modify the shared SSR fixture
or benchmark harness files owned by #276 and #278.

Each case has 1,000 items with a 36-unit title, 96-unit summary, 24-unit category
and 32-unit `generatedAt`, totaling 156,032 UTF-16 code units of string fields
(plus the same JSON keys, numbers and punctuation in every case). Unicode cases
replace ASCII filler with BMP characters and astral pairs. Escape cases replace
the same positions with the same `& < > " '` characters in both alphabets.
Unicode escape counts therefore match ASCII escape counts exactly per field:
17,336 special code units in total (`"` 3,467, `&` 3,468, `'` 3,464, `<` 3,468,
`>` 3,469). Raw JSON has literal `<`, `>`, `&` because the Go encoder disables
HTML escaping; `"` is JSON-escaped as `\"` in all cases. U+2028 and U+2029 are
absent from this grid and are covered by the adversarial tests and boundary
probe instead.

| Case | Field UTF-16 units | Special code units | Raw JSON UTF-8 bytes | Raw JSON UTF-16 units | HTML response UTF-8 bytes | HTML response UTF-16 units |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| `ascii-clean` | 156,032 | 0 | 243,173 | 243,173 | 578,923 | 578,923 |
| `ascii-escape` | 156,032 | 17,336 | 246,640 | 246,640 | 700,289 | 700,289 |
| `unicode-clean` | 156,032 | 0 | 449,120 | 243,173 | 990,817 | 578,923 |
| `unicode-escape` | 156,032 | 17,336 | 431,855 | 246,640 | 1,070,719 | 700,289 |

The escape cases have 3,467 more JSON code units because quotes gain a
backslash. Escape cases have larger HTML code-unit counts because entities are
longer than their source characters. `unicode-escape` JSON is smaller in UTF-8
bytes than `unicode-clean` because ASCII special characters replace multi-byte
Unicode code points. HTML response bytes are larger than code units when text
is non-ASCII because UTF-8 uses two to four bytes per code point.

The experiment has two modes. `js` calls the existing `escapeHtml`,
`escapeRawBootstrapJson` and `serializeBootstrap` helpers from `js/server.ts`.
`native` uses experiment wrapper functions that call the private runtime
globals when present and fall back to those same JS helpers when absent. Both
modes produce byte-identical controlled responses and matching DOM projections.

## Commands and versions

Measured on 2026-12-20 on a shared Apple M3 host (8 physical and 8 logical CPUs),
macOS 14.6.1 (Darwin 23.6.0), Go `go1.27.0 darwin/arm64` (module-selected
toolchain), Node `v24.18.0`, pnpm `11.9.0`, Vite `6.4.6` and pinned Goja
`v0.0.0-20261217183848-33019b5bd0fd`. Host load averages observed around the run
window were 2.8 to 4.9 with other local work active. Benchmarks use `-cpu=4`.
Raw benchmark samples include run-to-run variation from the shared host; the
package's benchmark and profile outputs are saved verbatim under
[unicode-escaping-raw/](unicode-escaping-raw/). Raw outputs keep the current
`bb9ba6b6` module import path.

Run these commands from the repository root (the PBSSR module root containing
`go.mod` and `package.json`):

```sh
pnpm install --frozen-lockfile
pnpm run typecheck
pnpm --filter ./js/test exec vitest run escaping-unicode.test.ts --root ../..
node experiments/unicodeescaping/build.mjs
go test ./experiments/unicodeescaping
./experiments/unicodeescaping/profile.sh
```

`profile.sh` defaults to 30 profile iterations, 5 warmups, `-cpu=4`,
`-benchtime=500ms`, `-count=5` and a 2 s benchmark window for CPU and allocation
profiles. It writes `.profiles/unicode-escaping/` and runs pprof top reports
for the JS and native `unicode-escape` cases. The committed
`experiments/unicodeescaping/testdata/controlled.cjs` is generated by
`build.mjs` from `experiments/unicodeescaping/src/entry.ts` and is required for
`go test` without Node.

The experiment uses its own 1,000-item renderer around the existing helper
module. The `fetch` entry adds a `response` phase around `new Response(html)`
and includes it in `total`; the existing shared fixture's `Server-Timing` omits
that eager `TextEncoder.encode` step. Stage timing is JS `performance.now()`.
`measureEscapeStages` isolates field escaping, raw bootstrap escaping and
`JSON.stringify` plus escaping; `measureIdentityMarkup` renders the same markup
with an identity escape function to measure concatenation and `Array.map`/`join`
cost without escaping.

## Full-page stage timings

30 measured iterations and 5 warmups per cell, pooled renderer, p50 in
milliseconds unless noted. `bytes` is the final UTF-8 response length.
`parse`, `render`, `serialize` and `response` are JS-observed phases; `wall` is
Go wall time including renderer overhead.

| Mode | Case | Wall p50 | Wall p95 | `parse` | `text` | `render` | `serialize` | `response` | JS total | Bytes |
| --- | --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| `js` | `ascii-clean` | 4.296 | 4.415 | 1.010 | 0.714 | 1.394 | 0.970 | 0.028 | 4.184 | 578,923 |
| `js` | `ascii-escape` | 13.207 | 15.017 | 1.242 | 0.753 | 7.480 | 3.102 | 0.060 | 12.968 | 700,289 |
| `js` | `unicode-clean` | 12.331 | 14.836 | 2.976 | 1.333 | 2.186 | 1.723 | 3.513 | 11.990 | 990,817 |
| `js` | `unicode-escape` | 22.492 | 26.635 | 2.987 | 1.660 | 8.595 | 4.176 | 4.342 | 22.121 | 1,070,719 |
| `native` | `ascii-clean` | 4.511 | 5.072 | 1.100 | 0.738 | 1.353 | 0.656 | 0.051 | 4.294 | 578,923 |
| `native` | `ascii-escape` | 6.079 | 6.551 | 1.270 | 0.754 | 1.984 | 1.357 | 0.058 | 5.800 | 700,289 |
| `native` | `unicode-clean` | 11.242 | 11.776 | 2.883 | 1.321 | 1.688 | 1.390 | 3.250 | 10.915 | 990,817 |
| `native` | `unicode-escape` | 13.531 | 15.021 | 2.906 | 1.384 | 2.532 | 2.141 | 4.082 | 13.285 | 1,070,719 |

The `ascii-clean` native wall p50 is higher than JS in this profile run while
the benchmark median below is lower; the cell is within shared-host noise. The
escape cells and the large `response` phase are consistent across runs. Fetch
time stays between 0.059 ms and 0.204 ms for all cells.

Render-only stage requests show the same split: JS `render` p50 is 1.385 ms for
`ascii-clean`, 7.168 ms for `ascii-escape`, 1.834 ms for `unicode-clean` and
7.944 ms for `unicode-escape`. Native `render` p50 is 1.269, 2.054, 1.790 and
2.809 ms. Parsing and text decoding account for the remaining Unicode baseline
before any escaping happens.

### Direct JS pipeline and escape-stage isolation

Direct runtime calls without HTTP or `Response` construction, p50 milliseconds,
30 measured iterations and 5 warmups:

| Mode | Case | `parse` | `markup` (escape and concat) | `bootstrap escape` | Total |
| --- | --- | ---: | ---: | ---: | ---: |
| `js` | `ascii-clean` | 1.051 | 1.413 | 0.892 | 3.385 |
| `js` | `ascii-escape` | 1.277 | 7.439 | 3.099 | 11.809 |
| `js` | `unicode-clean` | 2.943 | 1.761 | 1.505 | 6.432 |
| `js` | `unicode-escape` | 2.843 | 8.137 | 3.715 | 14.755 |
| `native` | `ascii-clean` | 1.042 | 1.233 | 0.626 | 3.012 |
| `native` | `ascii-escape` | 1.212 | 1.843 | 1.274 | 4.479 |
| `native` | `unicode-clean` | 2.858 | 1.744 | 1.344 | 5.955 |
| `native` | `unicode-escape` | 3.083 | 2.290 | 1.927 | 7.490 |

Escape-only isolation (`measureEscapeStages`) reports p50 milliseconds for
3,001 field escape calls (titles, summaries, categories and `generatedAt`), one
raw bootstrap escape over the full JSON and one `serializeBootstrap` call over
the parsed payload:

| Mode | Case | Field escapes | Raw bootstrap escape | `JSON.stringify` + escape |
| --- | --- | ---: | ---: | ---: |
| `js` | `ascii-clean` | 0.902 | 0.805 | 2.473 |
| `js` | `ascii-escape` | 6.786 | 3.139 | 4.555 |
| `js` | `unicode-clean` | 0.969 | 1.567 | 3.594 |
| `js` | `unicode-escape` | 6.390 | 3.865 | 5.985 |
| `native` | `ascii-clean` | 0.830 | 0.617 | 2.177 |
| `native` | `ascii-escape` | 1.401 | 1.269 | 2.727 |
| `native` | `unicode-clean` | 0.831 | 1.236 | 3.185 |
| `native` | `unicode-escape` | 1.594 | 2.098 | 4.578 |

The identity markup baseline (parse plus template concatenation without
escaping) has p50 markup time 0.784 ms for ASCII and 1.184 ms for Unicode. The
Unicode concatenation overhead of about 0.4 ms is present even with zero
escaping. Direct JSON parsing rises from 1.051 ms to 2.943 ms for the equal
code-unit Unicode payload. The native wrapper removes most of the field-escape
time and roughly half the raw-bootstrap escape time; `JSON.stringify` remains
Goja work and still takes 3.2 to 4.6 ms, which is why the existing raw-JSON
bootstrap reuse path is measured separately.

## Repeated benchmark results

All rows are medians of 5 runs with `-benchtime=500ms -count=5 -cpu=4`. Full
per-run samples and ranges are in
[unicode-escaping-raw/bench-http-pooled.txt](unicode-escaping-raw/bench-http-pooled.txt),
[bench-http-fresh.txt](unicode-escaping-raw/bench-http-fresh.txt),
[bench-pipeline.txt](unicode-escaping-raw/bench-pipeline.txt) and
[bench-escape-stages.txt](unicode-escaping-raw/bench-escape-stages.txt). One
shared-host outlier raised the fresh JS `unicode-escape` range to 29.06 ms; the
median and the other samples remained near 22 ms.

### Full HTTP renderer, pooled and fresh

| Mode | Case | Pooled ms/op | Pooled B/op | Pooled allocs/op | Fresh ms/op | Fresh B/op | Fresh allocs/op |
| --- | --- | ---: | ---: | ---: | ---: | ---: | ---: |
| `js` | `ascii-clean` | 4.80 | 9,210,641 | 62,254 | 5.07 | 9,744,756 | 70,983 |
| `js` | `ascii-escape` | 12.67 | 23,329,882 | 229,068 | 13.06 | 24,834,462 | 237,798 |
| `js` | `unicode-clean` | 11.41 | 27,725,535 | 68,315 | 12.07 | 28,257,994 | 77,035 |
| `js` | `unicode-escape` | 20.82 | 47,512,970 | 235,454 | 22.08 | 49,004,551 | 244,188 |
| `native` | `ascii-clean` | 4.20 | 7,560,354 | 56,209 | 4.34 | 8,092,114 | 64,961 |
| `native` | `ascii-escape` | 5.75 | 9,448,389 | 65,207 | 6.56 | 9,981,518 | 73,962 |
| `native` | `unicode-clean` | 11.02 | 26,048,870 | 62,291 | 11.51 | 26,580,379 | 71,008 |
| `native` | `unicode-escape` | 15.41 | 31,641,665 | 68,304 | 14.18 | 32,173,231 | 77,021 |

Native compared with JS at the median:

| Case | Pooled time | Pooled B/op | Pooled allocs | Fresh time | Fresh B/op | Fresh allocs |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| `ascii-clean` | -12.5% | -17.9% | -9.7% | -14.4% | -17.0% | -8.5% |
| `ascii-escape` | -54.6% | -59.5% | -71.5% | -49.8% | -59.8% | -68.9% |
| `unicode-clean` | -3.4% | -6.0% | -8.8% | -4.6% | -5.9% | -7.8% |
| `unicode-escape` | -26.0% | -33.4% | -71.0% | -35.8% | -34.3% | -68.5% |

Derived sequential throughput from the same medians (`1000 / ms/op`). These are
single-request completion rates for one worker, not concurrent capacity:

| Case | JS pooled ops/s | Native pooled ops/s | JS fresh ops/s | Native fresh ops/s |
| --- | ---: | ---: | ---: | ---: |
| `ascii-clean` | 208.3 | 238.1 | 197.2 | 230.4 |
| `ascii-escape` | 78.9 | 173.9 | 76.6 | 152.4 |
| `unicode-clean` | 87.6 | 90.7 | 82.9 | 86.9 |
| `unicode-escape` | 48.0 | 64.9 | 45.3 | 70.5 |

Fresh renders add about 0.7 MB and 8,700 allocations for VM initialization and
bundle evaluation compared with pooled renders, consistent with the earlier
1,000-item fixture. The native clean-page allocation reduction comes from
avoiding `RegExp.test` rune slices and the per-call `StringBuilder` growth in
the JS path; time gains on clean pages are smaller than allocation gains and
vary with host load.

### Direct pipeline and escape-stage benchmarks

| Benchmark set | Mode | Case | ms/op | B/op | allocs/op |
| --- | --- | --- | ---: | ---: | ---: |
| Pipeline | `js` | `ascii-clean` | 3.51 | 5,830,465 | 60,697 |
| Pipeline | `js` | `ascii-escape` | 11.34 | 19,556,248 | 227,513 |
| Pipeline | `js` | `unicode-clean` | 6.43 | 10,542,922 | 66,709 |
| Pipeline | `js` | `unicode-escape` | 15.65 | 27,293,478 | 233,857 |
| Pipeline | `native` | `ascii-clean` | 3.07 | 4,179,615 | 54,676 |
| Pipeline | `native` | `ascii-escape` | 5.92 | 5,676,548 | 63,689 |
| Pipeline | `native` | `unicode-clean` | 5.98 | 8,868,800 | 60,693 |
| Pipeline | `native` | `unicode-escape` | 7.49 | 11,429,283 | 66,700 |
| Escape stages | `js` | `ascii-clean` | 5.77 | 5,254,796 | 78,411 |
| Escape stages | `js` | `ascii-escape` | 15.62 | 23,927,055 | 286,337 |
| Escape stages | `js` | `unicode-clean` | 9.39 | 8,207,767 | 84,430 |
| Escape stages | `js` | `unicode-escape` | 19.57 | 30,825,783 | 292,679 |
| Escape stages | `native` | `ascii-clean` | 4.80 | 2,629,384 | 72,390 |
| Escape stages | `native` | `ascii-escape` | 7.28 | 3,745,203 | 81,496 |
| Escape stages | `native` | `unicode-clean` | 9.22 | 5,557,132 | 78,406 |
| Escape stages | `native` | `unicode-escape` | 10.41 | 7,254,153 | 84,514 |

The native escape-stage set reduces allocation bytes by 50% on clean ASCII, 32%
on clean Unicode, 84% on `ascii-escape` and 76% on `unicode-escape`. Pipeline
allocation bytes drop less because JSON parsing, template concatenation and
the HTTP response copy remain. The `native` `ascii-escape` pipeline range was
4.61 ms to 9.25 ms because of a host spike; the median is 5.92 ms and the
escape-stage set is stable near 7.28 ms.

## CPU and allocation profiles

Profiles used the pooled `BenchmarkControlledHTTPFetchPooled` subbenchmarks for
`js/unicode-escape` (100 iterations, 47.5 MB/op) and `native/unicode-escape`
(168 iterations, 31.6 MB/op) with a 2 s benchmark window. Pprof totals include
benchmark calibration and setup; use `-benchmem` above for per-operation rates
and pprof shares for attribution. Top reports are committed under
[unicode-escaping-raw/](unicode-escaping-raw/).

### Allocation space

JS `unicode-escape` flat allocation space (4,730 MB total samples):

| Site | Flat share | Cumulative share |
| --- | ---: | ---: |
| `unicode/utf16.decode` | 27.93% | 30.22% via `unicodeString.String` |
| `regexp2Wrapper.findAllSubmatchIndexUTF16.func1` | 12.33% | 15.98% via `findAllSubmatchIndex` |
| `unicodeStringBuilder.writeUnicodeString` | 8.85% | |
| `StringBuilder.WriteSubstring` | 7.90% | |
| `unicodeStringBuilder.Grow` | 6.39% | |
| `unicodeString.utf16Runes` | 5.13% | |
| `io.ReadAll` | 4.51% | |
| `bytes.Clone` | 3.21% | |
| `runtime.installEncoding.func1.1` | 2.24% | 32.45% |
| `Runtime.stringReplace` | 3.59% | 15.43% |

JS allocation objects show the same escape path: `unicodeString.Substring`
15.24%, `asciiString.toString` 13.15%, `Runtime.stringReplace` 12.15%,
`regexp2Wrapper.findAllSubmatchIndexUTF16.func1` 9.79% and JSON token strings
11.29% combined. `stringproto_replace` cumulative object share is 64.47%
and `stringReplace` is 49.59%.

Native `unicode-escape` flat allocation space (8,341 MB total samples):

| Site | Flat share | Cumulative share |
| --- | ---: | ---: |
| `unicode/utf16.decode` | 41.41% | 44.78% via `unicodeString.String` |
| `unicodeStringBuilder.Grow` | 13.17% | |
| `unicodeStringBuilder.writeUnicodeString` | 13.00% | |
| `io.ReadAll` | 7.24% | |
| `bytes.Clone` | 4.69% | |
| `unicodeString.String` | 3.37% | |
| `runtime.installEncoding.func1.1` | 3.37% | 48.15% |
| `encoding/json` token decoding (`Token` and `Token.String`) | 1.97% | 3.23% via `Decoder.Token` |
| `Runtime.arrayproto_map` / `join` | 0.10% | 13.09% |

After the native escape path removes the `stringproto_replace` and regexp
allocations, two costs remain visible. The first is the response body UTF-8
boundary: `new Response(html)` calls the TextEncoder host function, which calls
`unicodeString.String()` (UTF-16 decode allocation per output byte unit) and
then builds a new Go byte slice. `installEncoding` and `unicodeString.String`
together account for 48.15% cumulative allocation space. The second is Goja's
StringBuilder growth while flattening Unicode template concatenation and
`Array.prototype.join`, at 26.17% flat combined. JSON decoding and response
copying are the smaller remaining shares.

### CPU samples

The JavaScript profile has 2.55 s of CPU samples over a 2.32 s benchmark window.
Runtime memory reclamation and scheduler frames dominate flat samples:
`runtime.madvise` 32.55%, `runtime.pthread_cond_wait` 12.16%,
`runtime.pthread_cond_signal` 11.76% and `runtime.kevent` 10.59%. Among
application frames, `goja.(*vm).run` is 25.88% cumulative, `stringproto_replace`
8.63% cumulative, `builtinJSON_parse` 5.49% cumulative, `installEncoding` 5.49%
cumulative, `runtime.slicerunetostring` 4.31% cumulative and
`regexp2.Regexp.FindRunesMatches` 4.31% cumulative.

The native profile has 4.41 s of CPU samples over a 3.93 s benchmark window
(including GC threads). The same runtime frames dominate: `runtime.madvise`
22.90%, `runtime.kevent` 14.51%, `runtime.pthread_cond_wait` 12.93% and
`runtime.pthread_cond_signal` 11.56%. Application frames include
`nativeEscapeHTML` 2.49% cumulative, `nativeEscapeBootstrapJSON` 4.54%
cumulative, `goja.(*vm).run` 29.02% cumulative, JSON decoding 9.30% cumulative,
and `unicodeString.String` / `installEncoding` 5.22% cumulative. CPU samples on
this shared host are too noisy and too GC-heavy to assign precise escape
percentages; the allocation profile and stage timings carry the attribution.

## Boundary size and cancellation behavior

The native prototype scans and builds from Goja code units (`CharAt` and
`Length`, then `StringBuilder.WriteSubstring` and ASCII replacement strings).
It never converts through UTF-8 for escaping, returns the original `goja.String`
when no trigger is present and pre-sizes the output buffer from the counted
expansion. A direct helper allocation check reports 0 allocs/run for clean
short and long ASCII and Unicode HTML/bootstrap inputs
(`TestNativeEscapeUntouchedFastPathAllocations`).

One-shot prepared-string boundary timings (three runs each, p50 ms; the
`js` probe reuses one prepared target string, so Goja's last-target regexp rune
cache can make repeated clean `RegExp.test` calls look cheaper than a fresh
one-shot call in a full render):

| Pattern | Kind | Mode | Input units | Output units | p50 ms |
| --- | --- | --- | ---: | ---: | ---: |
| ASCII clean | HTML | `js` / `native` | 163,840 | 163,840 | 0.125 / 0.349 |
| ASCII clean | Bootstrap | `js` / `native` | 163,840 | 163,840 | 0.508 / 0.310 |
| ASCII escape-heavy | HTML | `js` / `native` | 96,000 | 324,000 | 12.262 / 0.909 |
| ASCII escape-heavy | Bootstrap | `js` / `native` | 96,000 | 276,000 | 7.273 / 0.645 |
| Unicode clean | HTML | `js` / `native` | 98,304 | 98,304 | 0.093 / 0.187 |
| Unicode clean | Bootstrap | `js` / `native` | 98,304 | 98,304 | 0.374 / 0.188 |
| Unicode escape-heavy | HTML | `js` / `native` | 88,000 | 216,000 | 6.745 / 0.595 |
| Unicode escape-heavy | Bootstrap | `js` / `native` | 88,000 | 248,000 | 7.263 / 0.650 |

The HTML replacement expands up to 6 code units (`&quot;`), and bootstrap
replacement expands every trigger from 1 to 6 code units (`\u003c`, `\u2028`).
The builder pre-sizes for the exact expansion, so worst-case output memory is
bounded by input code units plus 5 per trigger. Native calls occur once per
string field (3,001 calls in this page) rather than per character or per match;
the JS replace callback executes once per matched special character (17,336
matches in the escape grid).

An isolated call-overhead probe ran 10,000 calls on a short clean ASCII string
in five samples per cell (`BenchmarkNativeEscapeCallOverhead`, raw samples in
[call-overhead.txt](unicode-escaping-raw/call-overhead.txt)). The JS-observed
p50 time per call was 101.8 ns for the JS identity function and 96.0 ns for the
native identity binding. A clean HTML escape took 245.2 ns per call in JS and
192.7 ns in native; a clean bootstrap escape took 311.4 ns in JS and 190.9 ns
in native. The 3,001 field calls in a page therefore add roughly 0.3 ms of
call overhead, and calling the native helper once per code unit would cost far
more than the bulk pass.

The native helper reads the run context before scanning and checks it every
4,096 code units in both the count and build passes. The cancellation test
prepares an 8 MiB `&` JS string, runs the native escape with a 5 ms render
timeout and observes `context.DeadlineExceeded` after 5.808 ms, an overshoot
under 1 ms (raw output in
[native-boundary-cancel.txt](unicode-escaping-raw/native-boundary-cancel.txt)).
After the first poll, a long native call aborts within one poll interval of the
render timeout. The check does not cover Goja's own `Length()`/first-
`CharAt` scan of an unscanned `importedString` created from a Go string; that
scan happens before the helper loop and would need separate accounting if a
runtime binding is ever proposed. Cancellation panics with
`vm.NewGoError(context error)`, so the runtime still returns the context
deadline rather than a partial escaped string.

## Correctness and adversarial coverage

- `js/test/escaping-unicode.test.ts` (11 tests) adds independent UTF-16
  code-unit references over 512 seeded strings with astral pairs, lone high and
  low surrogates, reversed pairs, U+2028/U+2029, NUL, CR, `</script>`,
  `<!-- -->`, `$&`, `$'` and `$`` tokens. It checks exact HTML and bootstrap
  entities, identity on clean ASCII/Unicode/surrogate strings, non-string
  rejection, JSON round-tripping of lone surrogates, and exact script element
  boundaries plus `id`/`nonce` carriage-return escaping through both
  `createBootstrapScript` and `renderDocument`. Under jsdom, it also parses a
  rendered document with `DOMParser`, hydrates it through `mountDocument`, and
  verifies that the lone-surrogate bootstrap code units and list values arrive
  unchanged with no extra script or image element. Existing helpers pass without
  modification.
- `experiments/unicodeescaping/native_escape_test.go` tests the private
  `runtime.ModuleFunc` binding through the real runtime and bundle seam. It
  compares native and JS outputs code-unit by code-unit against the independent
  reference, including a 5,003-unit string that crosses the 4,096-unit
  cancellation stride with lone surrogates at the stride boundary.
  `serializeBootstrap`, full controlled renders, an adversarial raw JSON render
  with `</script>`, `<img>`, `\ud800`, U+2028/U+2029 and literal `</script>`
  sequences, and the no-module portable fallback all match the existing JS
  helpers. The timeout test above covers cancellation.
- The controlled HTTP test verifies all four cases in both modes: identical
  bytes between JS and native, 1,000 item markers, every item title, summary,
  category, price, rating and stock value under `golang.org/x/net/html`
  parsing, `data-total="1000"`, escaped `generatedAt`, valid bootstrap JSON with
  exact payload equality, no raw `<>&\u2028\u2029` in the bootstrap, and all
  `Server-Timing` phases including `response`.

## Decision and limits

Retain the current JS helpers and do not add a public native helper or fork
Goja. The test-only prototype is reproducible and safe on the tested contracts,
but its integration would need a supported runtime-owned binding, a policy for
portable fallback, and a decision about the remaining `Response` UTF-8 boundary
and JSON parse costs. Byte-identical output means framework renderers receive
the same HTML and bootstrap strings as before, preserving their existing
lone-surrogate handling. The experiment is scoped to one plain renderer and
covers hydration through the jsdom document utility, not a Chromium run;
it makes no claims about React, Preact, Svelte, Solid, Vue or network
throughput.

Limits of the evidence:

- The workload is synthetic and deterministic, with an in-process `/api/items`
  response and no database, network or auth. All cases render the same plain
  template shape as `plain-fast`. Hydration is checked at the helper and jsdom
  document-seam level; no framework fixture or Chromium hydration run is
  included.
- The shared Apple M3 host was active with other work; profile wall p50s and
  benchmark medians come from separate runs with different sample counts and
  can differ by a few tenths of a millisecond. One JS parse sample produced an
  88.7 ms outlier and one fresh benchmark sample produced 29.06 ms; raw samples
  are retained rather than trimmed.
- The controlled grid omits U+2028/U+2029 and lone surrogates; those are tested
  through the JavaScript and real-runtime differential cases and the boundary
  probe instead.
- The `response` phase is an experiment-only addition that exposes the existing
  fetch shim's eager `TextEncoder.encode(new Response)` cost. Comparing its
  phase totals directly with the shared fixture's `Server-Timing` requires
  accounting for that extra phase.
- Profiles include benchmark calibration, setup and Go runtime GC/scheduler
  samples; `-benchmem` figures are the per-operation allocation and time rates.
  The native prototype polls the runtime context every 4,096 code units and
  uses `goja.String`/`StringBuilder`; it does not change Goja or cache parsers.
- `TestProfileControlledEscaping` and the benchmark suite run only on explicit
  invocation or via `profile.sh`; normal package tests are deterministic and
  fast, and the experiment files are independent of the shared fixture and
  matched-baseline harness work in #276 and #278.
