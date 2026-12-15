# Pinned Web Platform Tests & Contract Suites

PBSSR verifies its declared Web API surface against a pinned upstream snapshot of
[web-platform-tests at `5cd8e3fa`](https://github.com/web-platform-tests/wpt/tree/5cd8e3fa0a6c4ca11fa565f7c0956802c8e0045d)
and locally authored PBSSR contracts that run in Goja with the pinned WPT harness.
The counts apply to the cases listed below. The harness comes from upstream
`resources/testharness.js` and `rs-utils.js` comes from `streams/resources/`.
The upstream license is in [LICENSE.md](LICENSE.md). PBSSR registers the 20
selected URL data rows using its own Goja runner.

## Commands

Run from `pbssr/`:

```sh
go test -race -v ./runtime -run '^TestWebPlatform$'
go test -race -v ./fetch -run '^TestFetchWebAPIContracts$'
```

Both runners enforce **exact** per-suite and aggregate executed/passed/failure
counts. A dropped, skipped, or failing case fails the check.

## Published Suite Inventory & Expected Counts

### `pbssr/runtime` (`TestWebPlatform`) — 132 executed / 132 passed / 0 expected failures

| Suite | Origin | Expected / Executed | Passed | Expected Failures |
| --- | --- | ---: | ---: | ---: |
| `streams_constructor` (`constructor.any.js`) | Pinned upstream WPT (`5cd8e3fa`, `streams/readable-streams/`) | 1 | 1 | 0 |
| `streams_reader` (`default-reader.any.js` + `rs-utils.js`) | Pinned upstream WPT (`5cd8e3fa`, `streams/readable-streams/`) | 29 | 29 | 0 |
| `url_constructor` (`urltestdata.json`, 20 pinned rows) | Pinned upstream WPT (`5cd8e3fa`, `url/resources/urltestdata.json` indices 1, 2, 3, 7, 11, 16, 17, 21, 24, 27, 74, 78, 125, 138, 155, 230, 310, 776, 777, 790) | 20 | 20 | 0 |
| `url_searchparams` (`url-searchparams.any.js`) | Pinned upstream WPT (`5cd8e3fa`, `url/`) | 4 | 4 | 0 |
| `url_searchparams_append` (`urlsearchparams-append.any.js`) | Pinned upstream WPT (`5cd8e3fa`, `url/`) | 4 | 4 | 0 |
| `url_searchparams_delete` (`urlsearchparams-delete.any.js`) | Pinned upstream WPT (`5cd8e3fa`, `url/`) | 8 | 8 | 0 |
| `url_searchparams_foreach` (`urlsearchparams-foreach.any.js`) | Pinned upstream WPT (`5cd8e3fa`, `url/`) | 6 | 6 | 0 |
| `url_searchparams_has` (`urlsearchparams-has.any.js`) | Pinned upstream WPT (`5cd8e3fa`, `url/`) | 4 | 4 | 0 |
| `url_searchparams_sort` (`urlsearchparams-sort.any.js`) | Pinned upstream WPT (`5cd8e3fa`, `url/`) | 17 | 17 | 0 |
| `url_searchparams_stringifier` (`urlsearchparams-stringifier.any.js`) | Pinned upstream WPT (`5cd8e3fa`, `url/`) | 14 | 14 | 0 |
| `url_contract` (`url-contract.any.js`) | Local PBSSR contract | 8 | 8 | 0 |
| `transform_streams_contract` (`transform-streams-contract.any.js`) | Local PBSSR contract | 9 | 9 | 0 |
| `abort_contract` (`abort-contract.any.js`) | Local PBSSR contract | 8 | 8 | 0 |
| **Total (`pbssr/runtime`)** | **10 upstream suites + 3 local** | **132** | **132** | **0** |

### `pbssr/fetch` (`TestFetchWebAPIContracts`) — 28 executed / 28 passed / 0 expected failures

Fixtures live in `pbssr/fetch/testdata/wpt/` and run under the same pinned
`pbssr/runtime/testdata/wpt/testharness.js` harness inside `pbssr/runtime` with
`pbssr/fetch` mounted against an in-process Go `http.Handler`.

| Suite | Origin | Expected / Executed | Passed | Expected Failures |
| --- | --- | ---: | ---: | ---: |
| `headers_contract` (`headers-contract.any.js`) | Local PBSSR contract | 6 | 6 | 0 |
| `request_contract` (`request-contract.any.js`) | Local PBSSR contract | 6 | 6 | 0 |
| `response_contract` (`response-contract.any.js`) | Local PBSSR contract | 6 | 6 | 0 |
| `fetch_contract` (`fetch-contract.any.js`) | Local PBSSR contract | 10 | 10 | 0 |
| **Total (`pbssr/fetch`)** | **4 local suites** | **28** | **28** | **0** |

**Combined:** 107 upstream WPT cases and 53 local PBSSR cases, 160 executed and passed.

## Intentional Exclusions

The following WPT areas are intentionally excluded from PBSSR's server-side Goja
runtime contract. See [COMPATIBILITY.md](../../../COMPATIBILITY.md).

- **Browser DOM, Window/Worker realms, CORS preflight, cookies jar, Service Workers, and `credentials: 'include'` browser storage**: PBSSR executes server-side renders inside Goja with explicit host-owned `AllowFetch` / `AllowOutboundFetch` policies rather than a browser origin sandbox.
- **Full `urltestdata.json` IDNA/punycode & legacy non-UTF-8 encoding matrix**: PBSSR delegates URL parsing to `whatwg-url` and tests a curated 20-row upstream WPT slice plus URL/URLSearchParams contract suites; non-UTF-8 legacy encodings are not supported.
- **Positive-delay wall-clock `AbortSignal.timeout(ms)` / `setInterval` wall-clock timing**: Per `COMPATIBILITY.md`, PBSSR timers are a deterministic zero-delay render drain, not a wall-clock scheduler; `abort_contract` verifies `AbortSignal.timeout(0)` only.
- **Streaming HTTP request uploads to live network sockets and HTTP/2 duplex**: `pbssr/fetch` buffers `ReadableStream` request bodies up to `MaxRequestBodyBytes` before dispatch rather than streaming chunked uploads over sockets.
- **Full WebIDL brand/prototype edge cases and `Headers` guard modes (`immutable`, `request-no-cors`, `response`)**: `pbssr/fetch` enforces host-side forbidden header stripping (such as stripping `Set-Cookie` from `fetch()` responses and restricting JS credentials by default) instead of browser Fetch CORS guards.
- **Compression streams (`CompressionStream` / `DecompressionStream`) and BYOB byte-stream readers**: Not part of PBSSR's v0.1.0 Web Streams surface.
