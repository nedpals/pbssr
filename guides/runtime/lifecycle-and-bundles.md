# Runtime lifecycle, bundles, and observability

This guide explains how PBSSR organizes build artifacts, runs requests across isolated lifetimes, loads and validates bundles, and exposes configuration, capability, and decision telemetry. For exported Go signatures and field defaults, see [GoDoc for `pbssr`](https://pkg.go.dev/github.com/nedpals/pbssr) and [`pbssr/runtime`](https://pkg.go.dev/github.com/nedpals/pbssr/runtime).

## Build layout and immutable generations

`@nedpals/pbssr/vite` splits output into a public browser directory (`dist/client/`) and collision-free private server directories (`dist/server/<target>/`):

```text
dist/
├── client/                                  # Public static assets (index.html, JS, CSS, icons, sw.js)
└── server/
    ├── ssr/                                 # SSR target
    │   ├── entry-server.cjs                 # Stable compatibility copy of the ES2020 IIFE bundle
    │   ├── entry-server.cjs.map             # Private source map
    │   ├── pbssr-manifest.json              # Atomically replaced v2 host descriptor / revision pointer
    │   └── .pbssr-generations/
    │       └── <generation-id>/             # Immutable revision: bundle, .map, manifest copy, template copy
    ├── email/                               # Email target (same layout, no template)
    └── library/                             # Library target (same layout, no template)
```

Each target writes a schema v2 manifest (`server/<target>/pbssr-manifest.json`):

```json
{
  "version": 2,
  "kind": "ssr",
  "clientDir": "client",
  "entry": "server/ssr/entry-server.cjs",
  "global": "__PB_SSR__",
  "template": "client/index.html",
  "requires": ["web.fetch", "web.streams.readable"],
  "generation": {
    "id": "gen-...",
    "dir": "server/ssr/.pbssr-generations/gen-...",
    "entry": "server/ssr/.pbssr-generations/gen-.../entry-server.cjs",
    "map": "server/ssr/.pbssr-generations/gen-.../entry-server.cjs.map",
    "template": "server/ssr/.pbssr-generations/gen-.../index.html"
  }
}
```

When `generation` is present, Go readers pin `EffectiveEntry()`, `EffectiveMap()`, and `EffectiveTemplate()` to that immutable directory instead of the stable copies. Because each target manifest replaces atomically, a reader loading one manifest always sees one matched revision even while a newer build publishes. Old generation directories stay on disk so in-flight requests and source maps keep their files; see [safe private-generation pruning](../deployment.md#7-rollout-rollback-and-safe-private-generation-pruning).

When an HTTP request hits `pbssr.Site` or `pocketbase.RegisterSite`:

```mermaid
flowchart LR
    Client["Browser / HTTP client"] --> Site["pbssr.Site / pocketbase.Site"]
    Site -- "/server/..." --> NotFound["HTTP 404"]
    Site -- "Static file in clientDir" --> Static["Serve from os.Root / PublicFS"]
    Site -- "Page request" --> Check["Select execution mode and check cache eligibility"]
    Check -- "Hit" --> Cache["ResponseCache hit"]
    Check -- "Bypass or miss" --> VM["Fresh or pooled Goja VM"]
    VM -- "fetch() via DispatchAsync" --> GoFetch["Go goroutines (AllowFetch / AllowOutboundFetch)"]
    GoFetch -- "Completion back on VM owner" --> VM
    Cache --> Merge["Merge host & frontend headers"]
    VM --> Merge
    Merge --> Client
```

1. Static files serve from `clientDir`. Disk builds (`PublicDir`) require `server/ssr/pbssr-manifest.json` with `clientDir` and open it through `os.Root`; caller-supplied `PublicFS` uses `fs.Sub` (or serves as provided when `clientDir` is absent). All `/server/...` paths return HTTP `404`.
2. Page requests (default `GET` and `HEAD` for `/` or non-file paths) enter the renderer.
3. Site checks request credentials and host headers before injecting the template. It prepares the page options and selects an [execution mode](../hosting/caching-and-isolation.md). A fresh cache hit skips VM acquisition.
4. Any `fetch()` calls run concurrently on Go goroutines while Goja executes single-threaded on the render goroutine.
5. Single-use VMs are disposed after the render; opted-in pooled VMs are cleaned before returning to the pool. Create a new `Site` to adopt a replacement build root or a build directory that was absent at startup with `AllowMissingBuild`.

## Six lifetimes and request-scoped inputs

PBSSR keeps six lifetimes independent so sharing one never implies sharing another:

1. **Compilation:** Bundle bytes compile once per source digest to a `*goja.Program` with no request data.
2. **VM / build generation:** Each idle VM belongs to one published revision. By default, cleanup removes new enumerable globals and execution timers. Closures and changes to existing objects can survive reuse.
3. **Request / app instance:** Prepared request inputs and JavaScript objects created inside `fetch(request, context)`. A cache hit skips this layer completely.
4. **Backend data cache:** Host databases, APIs, and query caches with application-owned invalidation.
5. **Shared response cache:** `ResponseCache` entries keyed by canonical request dimensions and runtime revision.
6. **Browser state:** The client's separate JavaScript heap and app instance.

Before cache lookup or VM execution, each render snapshots mutable host inputs once: `RequestHeaders`, `SubrequestHeaders`, and `HostResponseHeaders` are cloned, and `Context` is marshaled to bounded JSON (1 MiB max). Invalid or unrepresentable `Context` values (channels, functions, `NaN`, cycles) fail closed with an error before cache lookup or rendering. `Context` is passed to JS as the second argument of `fetch(request, context)` and is never serialized into HTML automatically.

Streaming `ReadableStream` pulls remain inside the active VM run (`activeCtx`, `subCtx`, execution-scoped timers, async worker accounting, and optional `AsyncLocalStorage` frames) until the stream finishes, errors, panics, times out, or the client disconnects. When the run ends, PBSSR cancels remaining timers and derived contexts and drops queued completions. There is no `waitUntil` or detached JS task API; background work belongs in Go workers that honor context cancellation.

Build server entries as request-scoped factories so the same code works on fresh and pooled VMs:

```ts
export function createApp(initial: InitialState) {
  const authStore = createStore<AuthState>(() => ({ user: initial.user }));
  const queryClient = new QueryClient();
  const router = createAppRouter({ authStore, queryClient, initial });
  return { authStore, queryClient, router };
}

export default async function fetch(request: Request, context: RenderContext) {
  const app = createApp(context.initial);
  return renderApplication(request, app);
}
```

Immutable definitions (functions, frozen constants, route tables) can live at module scope. Request-specific mutable state (auth sessions, counters, tenant caches, module-level `let` maps) must be created inside `fetch()`.

## Configuring `pbssr.New` and standalone bundle sources

Create a reusable renderer with `pbssr.New`:

```go
renderer := pbssr.New(pbssr.Config{
	Runtime: runtime.Config{
		Bundle: runtime.BundleFile("dist/server/ssr/entry-server.cjs"),
	},
	Fetch: fetch.Config{
		Handler: apiMux,
		AllowFetch: func(r *http.Request) bool {
			return r.Method == http.MethodGet && r.URL.Path == "/api/posts"
		},
	},
})
defer renderer.Close()
```

`pbssr.Config` nests `Runtime` (`runtime.Config`) and `Fetch` (`fetch.Config`) alongside `TrustedProxy`, HTTP byte limits, and `Observer`. The renderer installs the Web Fetch module before custom `Runtime.Modules` and `Runtime.OnInitVM` (and copies the `Modules` slice at construction).

### Bundle sources (`runtime.Bundle`)

Pass a trusted bundle source in `runtime.Config.Bundle` (a zero `Bundle` returns `runtime.ErrBundleNotFound` on load):

- **`runtime.BundleFile(path)`:** Reads from disk and uses `path` for diagnostics and external source-map resolution.
- **`runtime.BundleFS(files, path)`:** Reads a slash-separated path from an `fs.FS` and resolves external source maps inside that filesystem.
- **`runtime.BundleBytes(name, data)`:** Copies `data` at construction (virtual filename defaults to `entry-server.cjs`). Supports inline source maps and ignores external map references.

`runtime.New` does no bundle I/O or compilation. By default, a runtime keeps the first revision that initializes a VM (a failed first attempt can be retried). Add `.WithDevReload()` to `BundleFile` or `BundleFS` to compare entry bytes on each run, validation, or warmup (timestamp-only or external-map-only changes keep the active revision; replace complete files atomically on disk). Prefer letting `Site` follow manifest `generation` paths in dev mode so template, bundle, and source map stay pinned to one revision.

On reload failure (bad read, compile error, or VM init error), the runtime returns the error and keeps the previous published revision and idle pool intact. Active renders finish on their original revision and dispose their VMs when done.

- `rt.Revision()` returns the active publication number without checking the source (`0` before first publication or after close).
- `rt.CheckedRevision(ctx)` checks the source first (validating cold or changed bundles in a fresh VM; concurrent checks serialize, so do not call it recursively from validation hooks). Neither method pins a subsequent run.

### Bundle size limits

JavaScript entries are capped at **16 MiB (16,777,216 bytes)** including inline source maps across file, `fs.FS`, and byte sources (used by SSR, email, and direct runtime calls). Oversized entries fail with `runtime.ErrBundleTooLarge` before compilation and leave the last valid revision intact (including on cache lookups).

Each external source map gets a separate 16 MiB read limit; an oversized or unreadable map leaves generated locations in stack traces rather than failing compilation. PBSSR reads at most one byte past the cap to detect overflow. These caps do not cover manifests, templates, public assets, or total Go heap usage.

## Startup validation and warmup

Configuration validation (`ValidateConfig()` on `pbssr.Config`, `SiteConfig`, `fetch.Config`, `runtime.Config`, `email.Config`, and `CacheConfig`) performs no bundle I/O and reports invalid bounds with errors wrapping `runtime.ErrInvalidConfig` (aliased as `pbssr.ErrInvalidConfig`).

Call `Validate(ctx)` on the serving instance before accepting traffic:

```go
if err := site.Validate(ctx); err != nil {
	return fmt.Errorf("validate site: %w", err)
}
```

What each layer validates:

- **`runtime.Runtime.Validate(ctx)`:** Initializes one fresh VM, runs modules and `OnInitVM`, evaluates the bundle, and confirms `GlobalName` (default `__PB_SSR__`) is neither `null` nor `undefined`.
- **`pbssr.Renderer.Validate(ctx)`:** Additionally requires a callable function or `fetch` method on the configured global or its default export.
- **`pbssr.Site.Validate(ctx)`:** Additionally checks the page template, split client directory, SSR entry, manifest `requires`, and (when shell fallback is active) the fallback shell for nonblank UTF-8 content. (`AllowMissingBuild` allows construction before a build exists; explicit `Validate` still reports missing files.)
- **`email.Renderer.Validate(ctx)` / `ValidateTemplates(ctx, names...)`:** Requires callable `render` and `list` exports; `ValidateTemplates` also checks that all required names appear in `list()` without rendering messages.

`pbssr.Renderer` and `email.Renderer` enforce these callable entry contracts via `runtime.NewWithEntryCheck` before every publication (`Run`, `Call`, `Warmup`, `CheckedRevision`, `Fetch`, `ServeFetch`, `Render`, `Templates`, `ValidateTemplates`). Each `Validate` call disposes its fresh VM while caching the compiled `*goja.Program` for that revision. `Validate` evaluates module top-level code without invoking request handlers, so still verify route behavior with tests or `pbssr-check`.

Production Sites, including PocketBase Sites, warm each pool with a positive `PoolConfig.Warmup` target, capped at `MaxIdle`. Zero disables startup warmup. For manual warmup, call `rt.Warmup(ctx, n)` or `renderer.Warmup(ctx, n)`. A nonpositive `n` uses the configured target or falls back to `MaxIdle`. Fresh execution skips warmup.

## Effective configuration and capability probes

### `EffectiveConfig()`

Call `renderer.EffectiveConfig()` or `site.Renderer().EffectiveConfig()` for an immutable, JSON-serializable snapshot of applied runtime, pool, HTTP, and Fetch settings without loading the bundle or running JavaScript. Zero fields show their applied defaults, while explicit sentinels (`runtime.NoTimeout`, `runtime.Unlimited`, `runtime.FailFast`) remain visible. Durations serialize as nanoseconds under `encoding/json`.

`EffectiveConfig().Runtime.Execution` reports `Mode` (`fresh`, `pooled` or `auto`). Inspect `Pool` for fixed pooling or `Private`, `Public` and `CustomClassifier` for automatic selection. A branch with `MaxIdle == 0` uses fresh VMs.

Boolean flags in the snapshot summarize Fetch wiring: `DefaultFetchHandler`, `InProcessFetchPolicy`, `OutboundFetchPolicyActive`, `JSFetchCredentials`, and `CustomFetchTransport`.

### `Capabilities()` and manifest `requires`

Call `renderer.Capabilities()`, `site.Capabilities()`, or `pbssr.CapabilitiesForConfig(cfg, modules...)` to inspect a redacted `CapabilityReport` without executing JavaScript or policy callbacks:

- `supported` (`pbssr.CapabilitySupported`): Implemented for this configuration (for example `web.fetch`, `web.streams.readable`, `web.url`, `web.encoding`, `web.crypto.random`, or `web.fetch.inprocess` when both `AllowFetch` and a handler are configured).
- `partial` (`pbssr.CapabilityPartial`): Subset or SSR-specific behavior (for example `web.crypto`, `web.crypto.subtle`, `web.intl`, `web.timers`, `web.storage`, `web.performance`, `node.process`, `web.window` when `ExposeWindow` is set, or `web.fetch.inprocess` with a policy but no default handler).
- `unsupported` (`pbssr.CapabilityUnsupported`): Unavailable, disabled, or unknown (for example `web.dom`, `node.fs`, `node.net`, `node.stream`, `node.async_hooks`, or `web.fetch.outbound` without an active policy).

Extensions can implement `runtime.CapabilityProvider` to declare narrow subsets (`pbssr/asynccontext` declares `node.async_local_storage.run` as partial; `pbssr/nodejs` declares its enabled subsets). Capability metadata is descriptive only and never authorizes Fetch or host operations.

Check explicit manifest `requires` via `report.Probe(id)`, `report.CheckRequires(ids)`, or `renderer.ValidateCapabilities(ids)`:

- `"web.url"` requires `supported` status (a `partial` capability fails this strict check).
- `"web.crypto.partial"` accepts either `supported` or `partial` status.

`NewSite`, `Site.Validate`, `email.New`, and `pbssr-check` automatically validate `manifest.Requires` and fail with `*pbssr.CapabilityError` (wrapping `pbssr.ErrUnsupportedCapability`) on missing or unknown capabilities.

## Structured decision observer (`DecisionObserver`)

Attach `pbssr.Config.Observer` (either a custom `func(context.Context, pbssr.DecisionEvent)` or `pbssr.NewSlogObserver(logger)`) to record policy and lifecycle decisions without adding telemetry dependencies. `Observer` is separate from `Runtime.Logger` (which receives JS `console.*` output).

```go
renderer := pbssr.New(pbssr.Config{
	Runtime: runtime.Config{
		Bundle: runtime.BundleFile("dist/server/ssr/entry-server.cjs"),
	},
	Observer: pbssr.NewSlogObserver(slog.Default()),
})
```

- **Propagation:** `Config.Observer` flows into isolation checks, `Runtime.Observer`, `Fetch.Observer`, `ResponseCache`, `Handler`, `Site`, and PocketBase adapters unless a subsystem sets its own observer. Use `pbssr.NewSlogObserverWithLevel` to change log level (default `slog.LevelInfo`) or `pbssr.CombineObservers` to fan out.
- **Context:** Request-scoped events pass the active request/run `context.Context` so custom `slog.Handler` implementations can read trace or correlation IDs; `Close` and cache background work pass `context.Background()`. Arbitrary context values are never serialized automatically.
- **Redaction:** Emitted events never include cookies, authorization headers, arbitrary headers, raw URLs, paths, query strings, userinfo, request/response bodies, `Context` or bootstrap data, email props/recipients/bodies, JS arguments, exception messages/stacks, source code, or filesystem paths. Non-standard HTTP methods record as `"OTHER"`.
- **Concurrency:** Observers may run concurrently from multiple goroutines, are never called while internal locks are held (so re-entrant calls to `Stats()`, `EffectiveConfig()`, `Cache.Stats()`, or `Runtime.Revision()` cannot deadlock), and panics inside observers are recovered and discarded. Keep callbacks fast and offload slow I/O asynchronously.

For VM selection, `Reasons` starts with `explicit` or `adaptive`. `TargetKind` identifies the mode or branch. Check lifecycle events to see whether a render actually acquired a VM.

| `event` | Outcomes | Example `reason` values |
| --- | --- | --- |
| `isolation_decision` | `fresh_vm`, `reusable_vm`, `denied` | `fresh`, `pooled`, `anonymous`, `authenticated`, `request_credentials`, `js_request_credentials`, `subrequest_credentials`, `method`, `custom`, `invalid_proxy_origin`, `unsupported_method` |
| `cache_decision` | `hit`, `miss`, `stale`, `bypass`, `waiting`, `coalesced`, `store_rejected`, `invalidated` | `fresh`, `not_found`, `expired`, `stale_while_revalidate`, `inflight_shared`, `route_denied`, `authenticated`, `request_credentials`, `host_privacy_headers`, `method`, `cache_control`, `missing_cache_partition`, `handler_override`, `forwarded_headers`, `stream`, `status`, `set_cookie`, `vary`, `response_too_large`, `revision_changed` |
| `fetch_decision` | `allowed`, `denied`, `budget_exceeded`, `error` | `policy_allowed`, `policy_denied`, `no_policy`, `no_handler`, `js_credentials_denied`, `outbound_disabled`, `ssrf_blocked`, `max_fetch_count`, `max_concurrent_fetches`, `request_body_too_large`, `response_body_too_large`, `max_total_fetch_bytes`, `redirect_error`, `redirect_limit`, `transport_error` (`target_kind`: `in_process` or `outbound`) |
| `fallback_decision` | `served`, `skipped`, `denied` | `explicit_shell`, `render_error`, `status_5xx`, `no_shell`, `no_fallback`, `headers_committed`, `request_canceled`, `privacy_denied`, `options_error`, `invalid_proxy_origin`, `request_headers_too_large`, `request_body_too_large`, `method_not_allowed`, `private_path`, `subrequest` |
| `lifecycle` | `vm_created`, `vm_reused`, `vm_retired`, `revision_published`, `revision_rejected`, `closed` | `validation`, `warmup`, `fresh_vm`, `pool_hit`, `pool_miss`, `max_renders`, `idle_expired`, `revision_superseded`, `validation_complete`, `initial`, `reloaded`, `bundle_not_found`, `bundle_too_large`, `compile_error`, `missing_global`, `entry_invalid`, `close` |

## Next steps

- [Limits, deadlines, and HTTP errors](limits-and-errors.md) for resource bounds, server timeouts, sentinels, and HTTP error mapping.
- [Caching, privacy, and VM isolation](../hosting/caching-and-isolation.md) for `Execution` and `ResponseCache`.
- [Deploy a PBSSR application](../deployment.md) for rollout, rollback, and generation pruning.
