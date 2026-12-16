# Pinned Web Platform Tests & Contract Suites

PBSSR verifies its declared Web API surface against a pinned upstream snapshot of
[web-platform-tests at `5cd8e3fa`](https://github.com/web-platform-tests/wpt/tree/5cd8e3fa0a6c4ca11fa565f7c0956802c8e0045d)
and locally authored PBSSR contracts that run in Goja with the pinned WPT harness.
The counts apply to the cases listed below. The harness comes from upstream
`resources/testharness.js`; `rs-utils.js`, `test-utils.js`,
`recording-streams.js`, `rs-test-templates.js`, and Fetch's `resources/utils.js`
come from the same pinned revision and are prepended only where an upstream file's
`// META: script=` header requires them. No upstream test assertions were edited.
The upstream license is in [LICENSE.md](LICENSE.md).

These are scoped compatibility checks for PBSSR's declared server-side URL, Streams,
Abort, and Fetch APIs, not a universal Web Platform or browser compliance claim.
`TestWebPlatform` and `TestFetchWebAPIContracts` enforce exact per-suite and
aggregate expected/executed/passed/expected-failure counts. A dropped, skipped, or
newly failing case fails the check; known expected failures are pinned by name and
status in the Go test tables and fail if their status changes.

## Commands

Run from `pbssr/`:

```sh
go test -race -v ./runtime -run '^(TestWebPlatform|TestDifferentialNodeVsGojaWebCompatibility)$'
go test -race -v ./fetch -run '^(TestFetchWebAPIContracts|TestDifferentialNodeVsGojaFetchWebCompatibility)$'
(cd nodejs && go test -race -v . -run '^TestDifferentialNodeVsGojaNodeModulesCompatibility$')
pnpm test
```

The differential tests always run the Goja half and compare against real Node.js
when `node` is on `PATH`; if Node is absent the comparison is explicitly skipped
(the release evidence must record the Node version when present). JS-native
property checks live in `js-test/web-compat.test.ts`.

## Published Suite Inventory & Expected Counts

### `pbssr/runtime` (`TestWebPlatform`) — 1,548 executed / 1,546 passed / 2 expected failures

| Suite | Origin & pinned source | Expected | Executed | Passed | Expected failures |
| --- | --- | ---: | ---: | ---: | ---: |
| `streams_constructor` | WPT `streams/readable-streams/constructor.any.js` | 1 | 1 | 1 | 0 |
| `streams_reader` | WPT `streams/readable-streams/default-reader.any.js` + `streams/resources/rs-utils.js` | 29 | 29 | 29 | 0 |
| `streams_readable_reentrant_strategies` | WPT `streams/readable-streams/reentrant-strategies.any.js` | 10 | 10 | 10 | 0 |
| `streams_readable_tee` | WPT `streams/readable-streams/tee.any.js` | 26 | 26 | 26 | 0 |
| `streams_transform_backpressure` | WPT `streams/transform-streams/backpressure.any.js` | 14 | 14 | 14 | 0 |
| `streams_transform_errors` | WPT `streams/transform-streams/errors.any.js` | 21 | 21 | 21 | 0 |
| `streams_transform_flush` | WPT `streams/transform-streams/flush.any.js` | 6 | 6 | 6 | 0 |
| `streams_transform_general` | WPT `streams/transform-streams/general.any.js` | 26 | 26 | 26 | 0 |
| `streams_transform_properties` | WPT `streams/transform-streams/properties.any.js` | 6 | 6 | 6 | 0 |
| `streams_writable_aborting` | WPT `streams/writable-streams/aborting.any.js` | 65 | 65 | 65 | 0 |
| `streams_writable_close` | WPT `streams/writable-streams/close.any.js` | 26 | 26 | 26 | 0 |
| `streams_writable_general` | WPT `streams/writable-streams/general.any.js` | 16 | 16 | 15 | 1 |
| `streams_writable_properties` | WPT `streams/writable-streams/properties.any.js` | 8 | 8 | 8 | 0 |
| `streams_writable_write` | WPT `streams/writable-streams/write.any.js` | 13 | 13 | 13 | 0 |
| `url_constructor` | WPT `url/resources/urltestdata.json` (all 896 test objects; comment strings filtered) | 896 | 896 | 896 | 0 |
| `url_searchparams` | WPT `url/url-searchparams.any.js` | 4 | 4 | 4 | 0 |
| `url_searchparams_append` | WPT `url/urlsearchparams-append.any.js` | 4 | 4 | 4 | 0 |
| `url_searchparams_delete` | WPT `url/urlsearchparams-delete.any.js` | 8 | 8 | 8 | 0 |
| `url_searchparams_foreach` | WPT `url/urlsearchparams-foreach.any.js` | 6 | 6 | 6 | 0 |
| `url_searchparams_has` | WPT `url/urlsearchparams-has.any.js` | 4 | 4 | 4 | 0 |
| `url_searchparams_sort` | WPT `url/urlsearchparams-sort.any.js` | 17 | 17 | 17 | 0 |
| `url_searchparams_stringifier` | WPT `url/urlsearchparams-stringifier.any.js` | 14 | 14 | 14 | 0 |
| `url_searchparams_get` | WPT `url/urlsearchparams-get.any.js` | 2 | 2 | 2 | 0 |
| `url_searchparams_getall` | WPT `url/urlsearchparams-getall.any.js` | 2 | 2 | 2 | 0 |
| `url_searchparams_set` | WPT `url/urlsearchparams-set.any.js` | 2 | 2 | 2 | 0 |
| `url_searchparams_size` | WPT `url/urlsearchparams-size.any.js` | 4 | 4 | 4 | 0 |
| `url_statics_canparse` | WPT `url/url-statics-canparse.any.js` | 8 | 8 | 8 | 0 |
| `url_statics_parse` | WPT `url/url-statics-parse.any.js` | 8 | 8 | 8 | 0 |
| `url_tojson` | WPT `url/url-tojson.any.js` | 1 | 1 | 1 | 0 |
| `url_setters_stripping` | WPT `url/url-setters-stripping.any.js` | 260 | 260 | 260 | 0 |
| `abort_event` | WPT `dom/abort/event.any.js` | 16 | 16 | 15 | 1 |
| `url_contract` | Local PBSSR contract | 8 | 8 | 8 | 0 |
| `transform_streams_contract` | Local PBSSR contract | 9 | 9 | 9 | 0 |
| `abort_contract` | Local PBSSR contract | 8 | 8 | 8 | 0 |
| **Total (`pbssr/runtime`)** | **31 upstream suites + 3 local** | **1,548** | **1,548** | **1,546** | **2** |

### `pbssr/fetch` (`TestFetchWebAPIContracts`) — 335 executed / 297 passed / 38 expected failures

Fixtures live in `pbssr/fetch/testdata/wpt/` (local contracts) and
`pbssr/fetch/testdata/wpt/upstream/` (upstream files preserving their pinned
`fetch/api/...` relative paths). They run under the same pinned
`pbssr/runtime/testdata/wpt/testharness.js` harness inside `pbssr/runtime` with
`pbssr/fetch` mounted against an in-process Go `http.Handler`.

| Suite | Origin & pinned source | Expected | Executed | Passed | Expected failures |
| --- | --- | ---: | ---: | ---: | ---: |
| `headers_contract` | Local PBSSR contract | 6 | 6 | 6 | 0 |
| `request_contract` | Local PBSSR contract | 6 | 6 | 6 | 0 |
| `response_contract` | Local PBSSR contract | 6 | 6 | 6 | 0 |
| `fetch_contract` | Local PBSSR contract | 10 | 10 | 10 | 0 |
| `headers_casing` | WPT `fetch/api/headers/headers-casing.any.js` | 4 | 4 | 4 | 0 |
| `headers_combine` | WPT `fetch/api/headers/headers-combine.any.js` | 6 | 6 | 6 | 0 |
| `headers_normalize` | WPT `fetch/api/headers/headers-normalize.any.js` | 3 | 3 | 3 | 0 |
| `headers_structure` | WPT `fetch/api/headers/headers-structure.any.js` | 8 | 8 | 8 | 0 |
| `headers_errors` | WPT `fetch/api/headers/headers-errors.any.js` | 18 | 18 | 15 | 3 |
| `headers_basic` | WPT `fetch/api/headers/headers-basic.any.js` | 23 | 23 | 13 | 10 |
| `request_constructor_init_body_override` | WPT `fetch/api/request/request-constructor-init-body-override.any.js` | 2 | 2 | 2 | 0 |
| `request_consume_empty` | WPT `fetch/api/request/request-consume-empty.any.js` | 14 | 14 | 14 | 0 |
| `request_consume` | WPT `fetch/api/request/request-consume.any.js` + `resources/utils.js` | 45 | 45 | 45 | 0 |
| `request_init_002` | WPT `fetch/api/request/request-init-002.any.js` | 8 | 8 | 7 | 1 |
| `request_init_contenttype` | WPT `fetch/api/request/request-init-contenttype.any.js` | 18 | 18 | 17 | 1 |
| `request_disturbed` | WPT `fetch/api/request/request-disturbed.any.js` + `resources/utils.js` | 9 | 9 | 6 | 3 |
| `response_consume_empty` | WPT `fetch/api/response/response-consume-empty.any.js` | 14 | 14 | 14 | 0 |
| `response_error_from_stream` | WPT `fetch/api/response/response-error-from-stream.any.js` | 14 | 14 | 14 | 0 |
| `response_init_001` | WPT `fetch/api/response/response-init-001.any.js` | 9 | 9 | 9 | 0 |
| `response_init_002` | WPT `fetch/api/response/response-init-002.any.js` + `resources/utils.js` | 8 | 8 | 7 | 1 |
| `response_init_contenttype` | WPT `fetch/api/response/response-init-contenttype.any.js` | 18 | 18 | 17 | 1 |
| `response_static_error` | WPT `fetch/api/response/response-static-error.any.js` | 2 | 2 | 1 | 1 |
| `response_static_json` | WPT `fetch/api/response/response-static-json.any.js` | 16 | 16 | 12 | 4 |
| `response_static_redirect` | WPT `fetch/api/response/response-static-redirect.any.js` | 11 | 11 | 6 | 5 |
| `response_consume_stream` | WPT `fetch/api/response/response-consume-stream.any.js` + `resources/utils.js` | 15 | 15 | 8 | 7 |
| `fetch_request_head` | WPT `fetch/api/basic/request-head.any.js` | 1 | 1 | 1 | 0 |
| `fetch_abort_request` | WPT `fetch/api/abort/request.any.js` | 18 | 18 | 18 | 0 |
| `fetch_body_mime_type` | WPT `fetch/api/body/mime-type.any.js` | 20 | 20 | 20 | 0 |
| `fetch_body_formdata` | WPT `fetch/api/body/formdata.any.js` | 3 | 3 | 2 | 1 |
| **Total (`pbssr/fetch`)** | **25 upstream suites + 4 local** | **335** | **335** | **297** | **38** |

**Combined:** 1,830 upstream WPT cases and 53 local PBSSR cases; **1,883 executed,
1,843 passed, 40 expected failures, 0 skipped**.

### Expected failure baseline

Expected failures are not counted as passes. They are pinned divergences between
the current PBSSR Web API shims and upstream browser/Node WebIDL and Fetch
semantics; exact test names and statuses are enforced in `runtime/wpt_test.go` and
`fetch/wpt_test.go`.

| Area | Count | Current divergence |
| --- | ---: | --- |
| Headers (`headers_errors`, `headers_basic`) | 13 | Non-Latin-1/ByteString header value rejection, constructor coercion/custom iterator, iterator prototype enumerability, and live sorted iteration mutation order are not fully WebIDL-compliant. |
| FormData serialization (`request_init_002`, `request_init_contenttype`, `response_init_002`, `response_init_contenttype`, `fetch_body_formdata`) | 5 | FormData bodies use URL-encoded serialization and do not preserve multipart boundary/part Blob MIME metadata. |
| Request disturbance (`request_disturbed`) | 3 | Constructing a Request from another Request does not mark the source body disturbed in all WebIDL cases. |
| Response static/validation (`response_static_error`, `response_static_json`, `response_static_redirect`) | 10 | Response static helper validation (null-body statuses, unencodable JSON, redirect URL/status checks) and immutable error Headers guards are incomplete. |
| Response streams/BYOB (`response_consume_stream`) | 7 | BYOB byte-stream readers are unsupported and FormData stream metadata differs. |
| Abort event properties (`abort_event`) | 1 | `Event.isTrusted` is not modeled. |
| WritableStream strategy (`streams_writable_general`) | 1 | `strategy.size` is invoked with the strategy as `this` instead of undefined in one case. |
| **Total** | **40** | |

## Intentional Exclusions

The following WPT areas are intentionally excluded from PBSSR's server-side Goja
runtime contract. See [compatibility guide](../../../guides/compatibility.md).

- **Browser DOM, Window/Worker realms, CORS preflight, cookies jar, Service Workers, and `credentials: 'include'` browser storage**: PBSSR executes server-side renders inside Goja with explicit host-owned `AllowFetch` / `AllowOutboundFetch` policies rather than a browser origin sandbox.
- **Legacy non-UTF-8 URL encodings, browser HTML URL interfaces, and IDNA-specific WPT files**: The full pinned `urltestdata.json` matrix (896 rows) and URLSearchParams/static/setter suites run, but `IdnaTestV2`, legacy non-UTF-8 encoding, `percent-encoding.window.js`, and `url-setters.any.js`/`url-origin.any.js` (which load data via browser `fetch()`) are excluded. `urlsearchparams-constructor.any.js` is excluded because WebIDL record/sequence coercion edge cases (unpaired-surrogate/NUL object keys and FormData branding) are not implemented.
- **Long-running wall-clock timer suites**: PBSSR provides bounded execution-scoped timers (`setTimeout` positive delays, `setInterval`, and `AbortSignal.timeout`), covered by local runtime/fetch fixtures with a deterministic internal clock and small real-clock checks. These upstream suites remain excluded from the pinned harness because they depend on longer sleeps or remote fixture timing outside an SSR execution budget: Abort `AbortSignal.any.js`/`timeout.any.js`/`abort-signal-any.any.js` (2000ms/5ms `step_timeout`/`timeout(5)`), Streams `readable-streams/cancel.any.js`/`general.any.js` (`delay(1|5|10)`), and streaming remote fixture tests. Local `abort_contract` verifies `AbortSignal.timeout(0)` and zero-delay drain behavior; `runtime/timers_clock_test.go` and `fetch/fetch_test.go` verify positive-delay timeout behavior, cancellation, and cleanup.
- **Goja ES2020 syntax and Streams byte/BYOB/compression surfaces**: `streams/readable-streams/async-iterator.any.js` and `from.any.js` require async generators; `CompressionStream`/`DecompressionStream` and BYOB byte-stream readers are not part of PBSSR's v0.1.0 Web Streams surface.
- **Streaming HTTP request uploads, HTTP/2 duplex, and forbidden request methods**: `pbssr/fetch` buffers `ReadableStream` request bodies up to `MaxRequestBodyBytes` before dispatch rather than streaming chunked uploads over sockets; `Request` does not model `duplex`, browser request metadata (`destination`/`referrer`/`mode`/`credentials`/`cache`), or the forbidden-method list from `request-init-stream`/`request-structure`/`forbidden-method`. Cross-origin network Fetch suites requiring browser fixtures, server-side headers/CORS, or redirects are outside this in-process harness.
- **Full WebIDL brand/prototype edge cases and browser `Headers` guard modes (`immutable`, `request-no-cors`, `response`)**: `headers-record.any.js` (proxy/overload ordering) is excluded, and guard checks remain expected failures as listed above. `pbssr/fetch` enforces host-side forbidden header stripping (such as stripping `Set-Cookie` from `fetch()` responses and restricting JS credentials by default) instead of browser Fetch CORS guards.
- **Response body-transfer/lock/structuredClone edge cases and newer `textStream()`**: `response-clone.any.js` (remote trickle fixture and `structuredClone` chunk backing-store identity), `response-error.any.js` (constructor status/statusText/body-status validation), `response-from-stream.any.js` (locked/disturbed stream transfer checks), `response/json.any.js` (remote data/XHR fixtures), and `body/textstream.any.js` (`textStream` is not declared) are excluded; the declared response consumption/static/stream error paths run in the suites above.

## Differential Web/Node compatibility and JS-native properties

- `pbssr/testdata/webcompat-contract.cjs` is a deterministic portable contract. `TestDifferentialNodeVsGojaWebCompatibility` runs URL, URLSearchParams, TextEncoder/TextDecoder, atob/btoa, AbortController/AbortSignal, ReadableStream/WritableStream/TransformStream/TextEncoderStream/TextDecoderStream plus 64 seeded URL/URLSearchParams property cases in Goja and Node and compares normalized JSON. `TestDifferentialNodeVsGojaFetchWebCompatibility` does the same for Headers, Request, Response and 64 seeded Headers operation sequences.
- `nodejs/testdata/node-compat-contract.cjs` compares the declared optional `pbssr/nodejs` subset (Buffer from/alloc/concat/write/toString hex/base64/utf8, `util.format` supported specifiers, `node:url` `domainToASCII`/`domainToUnicode` and URL getters) against Node. Differential tests skip only the Node comparison when `node` is absent; the Goja assertions still run.
- `js-test/web-compat.test.ts` runs in Node with Vitest and checks the shared contract deterministically plus seeded URL/URLSearchParams (256 cases), Headers model (128 sequences), and Request/Response clone body (128 cases) properties.
- Differential scope boundaries: Request `signal` object identity (PBSSR preserves the supplied signal; Node wraps it), optional `node:url.URL.origin` explicit-port serialization and searchParams-to-href propagation, `util.format('%%')` collapsing, and Buffer species/slice numeric construction are not asserted by the differential subset. These remain Node compatibility limitations of the current optional modules, not full Node compliance claims.
