# pbssr documentation

Reference guide for **pbssr** (Peanut Butter Sandwich Spread Renderer, aka PocketBase SSR).

Start with the [quickstarts](docs/getting-started.md) for a runnable path, the [testing guide](docs/testing.md) for test layers and helpers, or the [deployment recipes](docs/deployment.md) for packaging and hosting.

## Contents

1. [How pbssr works](#how-pbssr-works)
2. [Go runtime API](#go-runtime-api)
3. [fetch() routing, outbound transport, and security](#fetch-routing-outbound-transport-and-security)
4. [Web Platform, Streams, and optional Node APIs](#web-platform-streams-and-optional-node-apis)
5. [Hosting sites with net/http](#hosting-sites-with-nethttp)
6. [Caching and singleflight](#caching-and-singleflight)
7. [PocketBase integration](#pocketbase-integration)
8. [JavaScript and Vite integration](#javascript-and-vite-integration)
9. [Selective SSR and PWA integration](#selective-ssr-and-pwa-integration)
10. [Deterministic hydration](#deterministic-hydration)
11. [Checking bundles and deploying](#checking-bundles-and-deploying)

## How pbssr works

`pbssr` splits your frontend build into a public client directory and collision-free per-target private server directories under `dist/`:

```text
dist/
├── client/                                  # Public static assets (index.html, JS, CSS, icons, sw.js)
└── server/
    ├── ssr/                                 # Present when the SSR target is enabled
    │   ├── entry-server.cjs                 # Stable compatibility copy of the current ES2020 IIFE bundle
    │   ├── entry-server.cjs.map             # Stable compatibility source map (private)
    │   ├── pbssr-manifest.json              # Atomically replaced versioned host descriptor / revision pointer
    │   └── .pbssr-generations/
    │       └── <generation-id>/             # Immutable revision: bundle, .map, manifest copy, template copy
    ├── email/                               # Present when the email target is enabled
    │   ├── entry-email.cjs
    │   ├── entry-email.cjs.map
    │   ├── pbssr-manifest.json
    │   └── .pbssr-generations/<generation-id>/
    └── library/                             # Present when the library target is enabled
        ├── entry-library.cjs
        ├── entry-library.cjs.map
        ├── pbssr-manifest.json
        └── .pbssr-generations/<generation-id>/
```

Each target has one canonical versioned manifest (`server/ssr/pbssr-manifest.json`, `server/email/pbssr-manifest.json`, or `server/library/pbssr-manifest.json`). Manifests use schema version 2; `kind`, `entry`, and `global` are required, plus `template` (and `clientDir`) for SSR builds:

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

`generation` is optional and additive. When it is present, Go readers pin `EffectiveEntry()`,
`EffectiveMap()` and `EffectiveTemplate()` to the immutable generation directory instead of
reading the stable paths. Each target manifest is replaced atomically, so a reader that loads
one manifest observes one complete revision even while a newer generation is being published.
Old generation directories are intentionally retained so in-flight readers and source maps
cannot lose their pinned files. An email rebuild touches only `server/email/`, never the SSR
manifest, generation, or response cache. Removing stale generations under
`server/<target>/.pbssr-generations/` is an operator deployment/cleanup concern; see
[deployment recipes](docs/deployment.md#safe-private-generation-pruning) for the artifact ABI
table, rollout/rollback guidance, old client asset retention, and safe pruning.

When a request hits `pbssr.Site` or `pocketbase.RegisterSite`:

1. Static files are served from the client directory. Site opens it as an `os.Root` for disk builds and uses `fs.Sub` for caller-supplied filesystems.
2. Page requests (default `GET` and `HEAD` for `/` or unmatched non-file paths) enter the SSR renderer.
3. PBSSR resolves [request privacy](#request-privacy) before adding the page template, checking the shared cache, or running the bundle. It renders in a single-use Goja VM by default.
4. Any `fetch()` calls made during rendering run concurrently on Go goroutines while Goja stays single-threaded on the render goroutine.
5. PBSSR discards single-use VMs after each render and cleans up eligible VMs before returning them to the pool. If the host enables the built-in shell fallback, the shell is served with `no-store` and retains `private, no-store` for classified private renders.

Disk builds require `server/ssr/pbssr-manifest.json` with a `clientDir`. `Site` opens that client directory as an `os.Root` and rejects manifests without `clientDir` when serving from `PublicDir`. HTTP static routes and `StaticFS()` expose only the client directory; all `/server/...` paths (target manifests, bundles, source maps, and `.pbssr-generations/<id>/...`) return HTTP 404, including through the PocketBase adapter. Caller-supplied `PublicFS` is trusted; when its manifest has no `clientDir`, `Site` serves the supplied filesystem as provided.

Keep the build tree and any filesystems mounted within it under operator control. A Site closes its owned static root on `Close`. Create a new Site to adopt a replacement build root or a build directory that was absent at startup with `AllowMissingBuild`. See the [asset containment contract](docs/security-model.md#disk-static-asset-containment).

## Go runtime API

Create a reusable renderer with `pbssr.New(pbssr.Config{...})`:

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

### Renderer configuration

Use `pbssr/runtime` for VM settings and bundle selection, and `pbssr/fetch` for subrequest dispatch, credentials, and Fetch budgets. `TrustedProxy`, the HTTP byte limits, and `Observer` stay on `pbssr.Config`. The renderer owns its runtime and installs Web Fetch before additional modules and `OnInitVM`.

- **Source.** `Runtime.Bundle` selects the source, including an invalid source or an explicit reload choice. With a zero `Bundle`, the renderer returns `ErrBundleNotFound` until a source is supplied. `BundleFile` and `BundleFS` support explicit `WithDevReload()`; byte bundles ignore dev reload. See [standalone runtime bundle sources](#standalone-runtime-bundle-sources) below.
- **VM settings.** Set VM and pool options on `Runtime`, including `GlobalName`, numeric limits, durations, `Modules`, `OnInitVM`, `Logger`, `ExposeWindow`, and `DisableGlobalCleanup`. `Modules` are copied before initialization.
- **Fetch permissions.** Set `Handler`, `AllowFetch`, `Transport`, `AllowOutboundFetch`, `AllowJSCredentials`, and `DisableOutboundFetch` on `Fetch`. In-process dispatch requires both a handler and a policy grant. Outbound dispatch requires an outbound grant, and `DisableOutboundFetch` blocks outbound requests regardless of other grants.
- **Limits.** Set Fetch budgets on `Fetch`. Root `MaxRequestBodyBytes` always limits the incoming HTTP body and supplies the fallback for `Fetch.MaxRequestBodyBytes`. The nested limit affects only JS subrequests. SSR header and response limits stay at the root.
- **Site.** With no renderer source, Site loads `server/ssr/pbssr-manifest.json`, selects the manifest's effective generation entry and its global unless overridden, falling back to `server/ssr/entry-server.cjs` and `__PB_SSR__` when no manifest exists. Wrong manifest versions or mismatched target kinds (for example an email manifest) are rejected at construction. Site uses a fixed `BundleFS` for `PublicFS` and a `BundleFile` for disk, with byte comparisons in development. In disk development mode with a generation manifest, Site pins the manifest snapshot per request and uses a renderer bound to that immutable generation entry while injecting the template from the same generation; retired generation renderers drain when active requests finish. An explicit `Runtime.Bundle` keeps its own reload policy even in development.
- **Dispatch.** A per-call `FetchOptions.Handler` overrides the configured handler. Site fills a missing handler from `SiteConfig.Handler` (the PocketBase router in the adapter). Both use the configured route and credential policy. Set the public origin through `FetchOptions.Origin` or `SiteConfig.Origin` as described under [canonical origin](#canonical-origin-and-trusted-proxies).

### Effective configuration

Call `renderer.EffectiveConfig()` or `site.Renderer().EffectiveConfig()` to
inspect the renderer's composed settings. The value includes runtime and pool
settings (including requested `SiteConfig.Warmup`), HTTP I/O limits, Fetch
budgets, and flags for the built-in Fetch module's configuration. HTTP and
Fetch request body limits appear separately. Zero fields show their applied
defaults; documented sentinel opt-outs (`runtime.NoTimeout`, `runtime.Unlimited`,
`runtime.FailFast`) remain visible (for example standalone `AcquireTimeout` `0`
is immediate fail-fast, Site's unset default is `2s`, and explicit
`runtime.FailFast` is `-1`). Go durations serialize as nanoseconds with
`encoding/json`.

The snapshot contains only numbers and booleans. It can be serialized or
modified by the caller without loading the bundle or changing the renderer.

- `DefaultFetchHandler` reports the presence of a default in-process handler,
  including one supplied by Site. A request can supply its own handler.
- `InProcessFetchPolicy` reports the presence of a route policy. In-process
  dispatch requires both a handler and the policy's approval for that request.
- `OutboundFetchPolicyActive` means an outbound policy is configured and
  neither configuration level disables outbound Fetch. Each outbound hop
  still requires approval.
- `JSFetchCredentials` reports whether JavaScript can supply Cookie, Cookie2
  and Authorization headers on permitted in-process requests.
- `CustomFetchTransport` reports the presence of a custom outbound transport
  even when outbound Fetch is blocked.

Use [request privacy](#request-privacy) to inspect a particular request's
isolation and cache eligibility. Use [startup validation](#startup-validation)
to verify that the bundle loads and exposes the required entry.

### Runtime capability probes

Call `renderer.Capabilities()`, `site.Capabilities()`, or
`pbssr.CapabilitiesForConfig(renderer.EffectiveConfig(), modules...)` to inspect
a redacted, immutable `CapabilityReport` of declared capability IDs and their
support levels:

- `supported` (`pbssr.CapabilitySupported`): implemented for the configured renderer (for example `web.fetch`, `web.streams.readable`, `web.url`, `web.encoding`, `web.crypto.random`, or `web.fetch.inprocess` when both `AllowFetch` and a handler are configured).
- `partial` (`pbssr.CapabilityPartial`): subset or SSR-specific behavior that does not claim full Web or Node.js compliance (for example `web.crypto`, `web.crypto.subtle`, `web.intl`, `web.timers`, `web.storage`, `web.performance`, `node.process`, `web.window` when `ExposeWindow` is enabled, or `web.fetch.inprocess` with a policy but no default handler).
- `unsupported` (`pbssr.CapabilityUnsupported`): unavailable, disabled by configuration, or unknown (for example `web.dom`, `node.fs`, `node.net`, `node.stream`, `node.async_hooks`, `web.fetch.outbound` without an active policy, or unregistered IDs).

Installed extension modules may implement the optional `runtime.CapabilityProvider`
interface (`Capabilities() []runtime.Capability`); `runtime.Module` remains a
single-method interface. `pbssr/asynccontext` declares the narrow
`node.async_local_storage.run` partial capability (it does **not** claim full
`node.async_hooks`), and `pbssr/nodejs` declares its installed subsets
(`node.require`, `node.buffer`, `node.util`, `node.url`, `node.console`, plus
`node.url.global` or `node.async_local_storage.run` when enabled).
`Renderer.Capabilities()` and `Site.Capabilities()` merge these declarations
into a defensive snapshot without loading the bundle, creating a VM, executing
JavaScript, or calling policy callbacks. Capability metadata describes installed
API subsets only; it is never authorization for Fetch or host operations.
Empty, malformed, reserved (`*.partial`), or conflicting declarations fail
`Config.ValidateConfig()`, `Validate`, and `NewSite` clearly.

Call `report.Probe(id)`, `report.CheckRequires(ids)`, or
`renderer.ValidateCapabilities(ids)` to check explicit manifest `requires`
without attempting to auto-infer all bundle dependencies. The v2 manifest
layout is unchanged; requirement strings use two forms:

- `"web.url"` requires `supported` status. A partial-only capability fails this
  strict form with its partial status and a migration hint.
- `"web.crypto.partial"` explicitly accepts `supported` or `partial` status;
  unknown, unavailable, and unsupported capabilities still fail.

`NewSite`, `Site.Validate`, and `pbssr-check` automatically validate
`manifest.Requires` and fail with `*pbssr.CapabilityError` (wrapping
`pbssr.ErrUnsupportedCapability`) when any requirement is unsupported or unknown;
`pbssr-check` still reports accepted `.partial` requirements as
`[capability.partial]` notices.

### Structured decision observer

Configure `Observer` with a `pbssr.DecisionObserver` callback
(`func(context.Context, pbssr.DecisionEvent)`) or
`pbssr.NewSlogObserver(logger)` to observe policy and lifecycle decisions without
adding telemetry dependencies. Observer is separate from `Runtime.Logger`
(which receives JS `console.*` output).

```go
renderer := pbssr.New(pbssr.Config{
	Runtime: runtime.Config{
		Bundle: runtime.BundleFile("dist/server/ssr/entry-server.cjs"),
	},
	Observer: pbssr.NewSlogObserver(slog.Default()),
})
```

- **Composition.** Setting `Config.Observer` flows into the renderer's isolation checks, `Runtime.Observer`, `Fetch.Observer`, and downstream `ResponseCache`, `Handler`, `Site`, and PocketBase adapters when their own `Observer` is nil. Nested `Runtime.Observer` or `Fetch.Observer` overrides the renderer observer for that subsystem without changing Fetch permission selection. Use `pbssr.NewSlogObserverWithLevel` to customize the `slog.Level` (defaults to `slog.LevelInfo`) or `pbssr.CombineObservers` to fan out to multiple observers.
- **Observed domains.** Each `pbssr.DecisionEvent` carries a bounded `Event`, `Outcome`, primary `Reason`, and optional safe metadata (`Reasons`, `Revision`, `StatusCode`, sanitized `Method`, and `TargetKind`):

| `event` | Outcomes | Example `reason` values |
| --- | --- | --- |
| `isolation_decision` | `fresh_vm`, `reusable_vm`, `denied` | `auto`, `explicit_private`, `invalid_visibility`, `invalid_isolation`, `invalid_cache`, `request_credentials`, `host_privacy_headers`, `uncacheable_method`, `public_fresh_default`, `public_pooled`, `invalid_proxy_origin`, `request_headers_too_large`, `request_body_too_large`, `unsupported_method` |
| `cache_decision` | `hit`, `miss`, `stale`, `bypass`, `coalesced`, `store_rejected`, `invalidated` | `fresh`, `not_found`, `expired`, `stale_while_revalidate`, `inflight_shared`, `private_request`, `bypass_cache`, `invalid_cache`, `method`, `cache_control`, `missing_cache_partition`, `handler_override`, `status`, `set_cookie`, `vary`, `response_too_large`, `revision_mismatch`, `revision_changed`, `key`, `prefix`, `purge`, `close` |
| `fetch_decision` | `allowed`, `denied`, `budget_exceeded`, `error` | `policy_allowed`, `policy_denied`, `no_policy`, `no_handler`, `js_credentials_denied`, `outbound_disabled`, `ssrf_blocked`, `max_fetch_count`, `max_concurrent_fetches`, `request_body_too_large`, `response_body_too_large`, `max_total_fetch_bytes`, `redirect_error`, `redirect_limit`, `transport_error` (`target_kind`: `in_process` or `outbound`) |
| `fallback_decision` | `served`, `skipped`, `denied` | `explicit_shell`, `render_error`, `status_5xx`, `no_shell`, `no_fallback`, `headers_committed`, `request_canceled`, `privacy_denied`, `options_error`, `invalid_proxy_origin`, `request_headers_too_large`, `request_body_too_large`, `method_not_allowed`, `private_path`, `subrequest` |
| `lifecycle` | `vm_created`, `vm_retired`, `revision_published`, `revision_rejected`, `closed` | `validation`, `warmup`, `fresh_vm`, `pool_miss`, `max_renders`, `idle_expired`, `revision_superseded`, `validation_complete`, `initial`, `reloaded`, `bundle_not_found`, `bundle_too_large`, `compile_error`, `missing_global`, `entry_invalid`, `close` |

- **Context propagation.** `runtime.EmitDecision(ctx, obs, ev)` always passes a non-nil context. HTTP request events and request-owned runtime/fetch work use the active Go request/run context, so custom `slog.Handler` implementations can extract safe trace or correlation attributes from `ctx` in `Enabled(ctx, level)` and `LogAttrs(ctx, ...)`. Explicit `Validate(ctx)` and `Shutdown(ctx)` lifecycle events use that caller context; `Close` and cache-owned background work use a documented lifecycle `context.Background()` context that deliberately does not retain request values. Arbitrary context values are never serialized into default event fields or slog attributes, and `DecisionEvent` remains strictly redacted.
- **Default redaction.** Emitted events and `NewSlogObserver` records never include `Cookie`, `Cookie2`, `Set-Cookie`, `Authorization`, `Proxy-Authorization`, arbitrary headers, raw URLs, paths, query strings, URL userinfo, request/response bodies, `FetchOptions.Context` / bootstrap data, email props/recipients/bodies, raw JS arguments, JS exception text/stacks, bundle source code, filesystem paths, or arbitrary context values. Non-standard HTTP methods are recorded as `"OTHER"`.
- **Concurrency and lock safety.** Observers are nil-safe, may be invoked concurrently from multiple goroutines, and are never called while internal runtime or cache mutexes are held. Re-entrant calls to `Stats()`, `EffectiveConfig()`, `Cache.Stats()`, or `Runtime.Revision()` from inside an observer will not deadlock. Observer callbacks are synchronous and should remain fast (delegate slow work to an async sink); PBSSR discards observer panics so they cannot interrupt the operation being observed.

### Startup validation

Configuration validation is free of bundle I/O: `Config.ValidateConfig()`,
`SiteConfig.ValidateConfig()`, `fetch.Config.ValidateConfig()`,
`runtime.Config.ValidateConfig()`, `email.Config.ValidateConfig()`, and
`CacheConfig.ValidateConfig()` report invalid or contradictory limits using
errors wrapping `runtime.ErrInvalidConfig` (aliased as `pbssr.ErrInvalidConfig`).
`Renderer.Validate`, `Runtime.Validate`, `Site.Validate`, and `NewSite` also
enforce the captured validation error. Zero selects the documented safe default,
positive values set explicit bounds, and negative values fail validation unless
the field explicitly documents a named sentinel opt-out (`runtime.NoTimeout`,
`runtime.Unlimited`, or `runtime.FailFast`); negative bounds are never silently
replaced with defaults.

Call `Validate(ctx)` on the instance you will serve with, before accepting requests or warming the pool. For example, after constructing a Site and arranging to close it on exit, run the following check.

```go
if err := site.Validate(ctx); err != nil {
	return fmt.Errorf("validate site: %w", err)
}
```

- `pbssr.Renderer` accepts a function or a callable `fetch` method on the configured global or its default export.
- `pbssr.Site` checks the template used for page requests, the configured split client directory and the SSR entry. When the built-in shell fallback is active, it also requires the actual shell. Templates and shells must contain nonblank UTF-8 text. The check uses the same snapshots or development reads as requests. `AllowMissingBuild` still permits construction before a build exists. Explicit validation reports missing files.
- `email.Renderer` requires both `render` and `list` using the same default and named export lookup as email calls. A missing or non-callable `list` export is rejected on validation and publication. Call `ValidateTemplates(ctx, names...)` to also verify required template names against the bundle's `list` export in one fresh VM without rendering any messages.

`pbssr.Renderer` (including `Site` and `ResponseCache`) and `email.Renderer` also enforce their callable entry contracts before publishing any cold or reloaded candidate through `Run`, `Call`, `Warmup`, `CheckedRevision`, `Fetch`, `ServeFetch`, `Render`, `Templates`, or `ValidateTemplates`. Rejected candidates leave the standby revision, idle pool, and cache entries intact. Each explicit `Validate` check uses one fresh VM from the instance's runtime and disposes it; the compiled `*goja.Program` stays cached per build revision so later fresh or pooled runs amortize compilation. Setup, bundle evaluation and property getters can execute trusted code. Validation skips request handlers, render hooks and email calls (while `ValidateTemplates` with required names invokes `list` in a fresh VM without calling `render`). `Validate` alone cannot verify route behavior, template markers, linked assets, registered email names or return types. Test those with application fixtures.

`Warmup(ctx, n)` pre-initializes up to `n` reusable VMs in the idle pool and is meaningful only for workloads that explicitly opt into pooled reuse (`IsolationAllowPooled` / `AllowPooledVM`); `SiteConfig.Warmup` controls production Site warmup and is reported in `EffectiveConfig().Runtime.Warmup`. `email.Renderer` has no `Warmup` method because `email.Render` and `Templates` always use fresh VMs and never consume pooled VMs; use `Validate` or `ValidateTemplates` for startup compilation and validation. (A single-use preinitialized VM experiment is deferred post-v0.1.)

### Standalone runtime bundle sources

Pass a trusted application bundle to `runtime.New` from `github.com/nedpals/playground/pbssr/runtime`.

```go
rt := runtime.New(runtime.Config{
	Bundle: runtime.BundleFS(embedded, "dist/server/ssr/entry-server.cjs"),
})
defer rt.Close()
```

- `BundleFile(path)` reads from disk and uses the supplied path in diagnostics and for resolving source maps.
- `BundleFS(files, path)` uses a relative, slash-separated `fs.FS` path for the entry and resolves external source maps within the same filesystem.
- `BundleBytes(name, data)` copies the bytes at construction. It uses the supplied virtual filename or `entry-server.cjs` when the name is empty. It accepts inline source maps and ignores external map references.

`Bundle.Name()` identifies the generated source in diagnostics. A source map can replace generated locations with original ones. The name stays stable as the source changes. `runtime.New` does no bundle I/O or compilation. By default, the runtime keeps the first revision that successfully initializes a VM. A failed first attempt allows a later retry.

For a startup check, call `rt.Validate(ctx)`. Each check initializes a fresh VM, runs modules and `OnInitVM`, evaluates the bundle and resolves `GlobalName` (default `__PB_SSR__`). The global must exist and be neither null nor undefined. Validation applies `RenderTimeout` and disposes the VM without invoking exports, running render hooks or retaining idle VMs; the compiled program is reused for subsequent runs in the same revision. Use `Warmup(ctx, n)` only to prepare idle VMs for workloads that opt into `AllowPooledVM` reuse. Both operations can publish a new revision. Standalone `runtime.New` keeps generic global-only publication checks and resolves the requested callable at invocation; adapters with mandatory export contracts (such as `pbssr.Renderer` and `email.Renderer`) use `runtime.NewWithEntryCheck` to enforce their callable contract before every publication. A missing method or a failed render leaves the validated revision in place.

Use `BundleFile(path).WithDevReload()` or `BundleFS(files, path).WithDevReload()` to compare entry bytes on each run, validation or warmup. Timestamp-only and external-map-only changes keep the current revision. Prefer letting `Site` follow the manifest `generation` paths in production and development, because one manifest snapshot pins the immutable entry and template. Stable bundle copies point their `sourceMappingURL` at their own immutable generation map (and the stable map shares that generation inode where hardlinks are supported), so each published entry/map pair stays matched without reloading both. Replace complete files on disk and synchronize mutable filesystems with readers.

A failed read, compilation or VM initialization returns an error and leaves the previous pool attached. Restore the previous bytes to reuse that pool. While the bad build remains, calls retry it and report the error. A valid replacement takes over atomically. Active owners finish on their original revision and dispose their VMs on return.

`rt.Revision()` reads the active publication number within this runtime. It returns zero before first publication and after close. Each publication advances the number, even when rolling back to previously published bytes. Reading it skips source checks and gives no guarantee about which revision a later run will use.

Use `rt.CheckedRevision(ctx)` to check the configured source first. A cold or changed bundle requires a fresh validation VM. An unchanged source skips VM initialization. Concurrent checks serialize within a runtime, so avoid calling this method recursively from validation hooks. On failure it returns zero and an error. Like `Revision`, a successful check cannot pin a later run.

A zero `Bundle` selects no source and returns `ErrBundleNotFound` on load. Use `BundleFile(path)`, `BundleFS(files, path)`, or `BundleBytes(name, data)` to select a source. Add `WithDevReload()` to file or filesystem bundles when reloads should compare entry bytes.

### Bundle byte limits

The runtime accepts JavaScript entries up to **16 MiB (16,777,216 bytes)**, including inline source maps. This fixed cap applies across file, `fs.FS`, and byte sources used by the renderer and email. `BundleBytes` takes its immutable snapshot before a runtime config exists. A single fixed limit lets it reject larger inputs without copying or retaining them.

The error surfaces on load. Check `errors.Is(err, runtime.ErrBundleTooLarge)`. An oversized candidate never reaches compilation. `CheckedRevision` returns zero and the error, and the last validated revision and pool stay intact. Cache lookup reports the error even on a would-be hit.

Each external source map gets a separate 16 MiB allowance during entry compilation. An oversized or unreadable map leaves generated locations in stack traces. `BundleFile` retains Goja’s disk lookup. `BundleFS` resolves maps within its own filesystem. `BundleBytes` ignores external maps.

PBSSR uses `Open` and bounded reads for entries and external maps. It can reject a large reported size immediately and reads at most one byte beyond the cap to detect overflow. Hosts control their filesystem implementations and read deadlines. These limits exclude manifests, templates, public assets and additional code loaded by the application. They provide no hard heap limit. See the [consumer resource measurements](PERFORMANCE-BASELINE.md#consumer-resource-limits) for current production build sizes and source-map headroom.

### Calling JavaScript from Go

Choose the call by what Go needs back. All four forms JSON-encode arguments, invoke the entry function once and await its returned Promise or thenable. An empty method name selects the default function.

| Call | Result |
| --- | --- |
| `runtime.Call[int](rt, ctx, "add", 2, 3)` | Decodes JSON into the requested Go type. Zero is a valid result. |
| `rt.Call(ctx, "lookup", id)` | Returns `json.RawMessage`. JavaScript `undefined` gives a nil slice and `null` gives the four bytes `null`. |
| `rt.Invoke(ctx, "notify", event)` | Returns only an error. Skips result serialization, even for cyclic objects. |
| `rt.CallBytes(ctx, "thumbnail", id)` | Returns a Go-owned `[]byte` copied before the VM can be reused. |

Direct `Run`, `Call`, `Invoke`, and `CallBytes` use fresh VMs by default.
For a workload audited for retained JavaScript state, opt into reuse with
`runtime.RunOptions{AllowPooledVM: true}` or
`runtime.CallOptions{AllowPooledVM: true}`. Pass call options after `ctx` to
`runtime.CallWithOptions[T]`, `rt.CallWithOptions`, `rt.InvokeWithOptions` or
`rt.CallBytesWithOptions`. Migrate existing callers that intentionally reuse
state or rely on warmed VMs to those explicit options. The zero value uses a
fresh single-use VM; there is no separate fresh override. `Warmup` prepares
the pool for opted-in runs. Set `Timeout` to override the runtime deadline.
Fresh VMs separate JavaScript state while Go services remain shared.

**Typed results.** A missing JSON result, including `undefined`, is an error even for pointers. Top-level JSON `null` returns nil for a nil-capable type such as `*int`, a slice, a map or an interface. It fails for an `int`, struct or array. Other results follow Go's `encoding/json` rules, including nested nulls and missing fields. A decode failure returns the zero value and an error. Use `Invoke` for functions that return nothing.

**JSON limits.** JavaScript numbers can lose integer precision outside ±(2⁵³ − 1). Send large IDs and exact decimals as strings in both directions. Go decodes numbers into `float64` for `any`. A Go `[]byte` argument becomes a base64 string. Unsupported Go arguments such as functions and non-finite floats fail before invocation.

On return, `JSON.stringify` can run getters and `toJSON`. Functions, symbols and `undefined` yield no JSON at the top level, disappear from objects and become `null` in arrays. Non-finite numbers become `null`. Cycles and unconverted BigInts can throw. Raw calls retain the same JSON limitations.

**Side effects.** Return a Promise for any work the call must wait for. A rejection, timeout or result conversion failure can occur after the function has changed external state. Check whether retrying is safe.

**Binary results.** Return an `ArrayBuffer`, typed array (including Node Buffer) or `DataView`. For a view, only its visible byte range is copied, with no element conversion. Empty views succeed. Plain arrays, strings and lookalike objects fail. The low-level `runtime.ExtractBytes` helper borrows writable VM memory for the same source types. Check the length and copy any bytes you need to retain before leaving the VM callback.

### JavaScript errors

Use `var jsErr *runtime.JSError` and `errors.As(err, &jsErr)` to inspect exceptions and rejected Promises. String properties populate `Code`, `Name`, `Message` and `Stack`. Primitive failures use their string value as `Message`. The error chain preserves the original Goja exception for throws, Go binding errors and the immediate JavaScript cause when present. Use `errors.Is` for runtime sentinels.

Treat the error and its fields as private. `Error()` omits the separate stack field, but a message can contain request values. The default Handler and Site send generic HTTP errors for render failures. Keep details out of custom fallbacks, responses and production logs.

### Testing runtimes and extensions (`runtime/runtimetest`)

Import the optional `github.com/nedpals/playground/pbssr/runtime/runtimetest` package to test real Goja bundles, snippets, and custom `runtime.Module` extensions with standard `go test` and `go test -bench`—without mocking Goja, weakening production defaults, or starting an HTTP server, Node process, or browser:

- **Real `*runtime.Runtime` with deterministic cleanup:** `runtimetest.New(tb, cfg)` constructs a real runtime with production defaults intact and registers bounded `Shutdown`/`Close` cleanup on `tb.Cleanup` so idle VMs and `OnDispose` hooks finish before the test or subtest returns. Use `runtimetest.Context(tb)` for bounded test contexts and `BundleSource`, `BundleMapFS`, or `SnippetBundle` for in-memory sources (including external source maps inside `fstest.MapFS`).
- **Explicit async snippet evaluation:** `runtimetest.Eval[T]`, `EvalRaw`, `EvalBytes`, and `Exec` wrap a snippet body in an explicit ES2020 `async function()` entry and settle Promises through the real `VM.Await` loop (timers, microtasks, and `DispatchAsync`). They do not claim top-level `await` support and never leak raw `*goja.Runtime` or `goja.Value` handles past VM disposal.
- **Fresh vs pooled VM guarantees:**
  - **Fresh VMs (`CallFresh`, `CallBytesFresh`, `InvokeFresh`, `RunFresh`, `ScenarioFresh`):** required for sensitive, authenticated, or tenant-scoped workloads. Each call gets a single-use Goja heap and runs `OnDispose` immediately on exit, preventing module-scoped JS closures or singleton caches from leaking across runs. Go host stores remain shared unless isolated by the caller.
  - **Pooled VMs (`CallPooled`, `CallBytesPooled`, `InvokePooled`, `RunPooled`, `ScenarioCold`, `ScenarioWarm`, `ScenarioReused`, `ScenarioConcurrent`):** use only for audited pure/public workloads and for exercising `OnReset`, global/storage cleanup, warmup, recycling, and concurrent execution. Pass `runtimetest.AllScenarios()` to `runtimetest.RunScenarios` for pure workloads, or `[]runtimetest.Scenario{runtimetest.ScenarioFresh}` for sensitive workloads.
- **Deterministic barriers & public lifecycle observation:** Use `runtimetest.Gate` and `runtimetest.RunConcurrent` instead of `time.Sleep`, and attach `runtimetest.WithObserver(cfg)` alongside `rt.Stats()` / `runtimetest.StatsDelta` to assert lifecycle events through public contracts. See [docs/extensions.md](docs/extensions.md#8-independent-real-vm-testing) for examples.

### Consumer SSR and email test utilities (`pbssrtest` and `email/emailtest`)

For consumer Go tests that execute real prebuilt SSR or email bundles through standard `testing` and `net/http/httptest` (without Node, a browser, a listening HTTP server, or mail delivery), import the optional `github.com/nedpals/playground/pbssr/pbssrtest` and `github.com/nedpals/playground/pbssr/email/emailtest` packages:

- **`pbssrtest`:** constructs and validates real `*pbssr.Renderer`, `*pbssr.Site`, and `*pbssr.ResponseCache` instances with deterministic `tb.Cleanup` shutdown and intact production security defaults; provides HTML5-parsed `<title>`, `<meta>`, `<script type="application/json">` bootstrap, header/privacy helpers over ordinary `httptest.ResponseRecorder` / `*http.Response`, and explicit fresh/cold/warm/pooled/concurrent scenario checks (`RunRendererScenarios`).
- **`email/emailtest`:** constructs and validates real `*email.Renderer` instances with deterministic `tb.Cleanup`, checks required template registration (`RequireTemplates`), renders typed (`Render[P]`) or untyped (`RenderByName`) `email.Message` values in fresh Goja VMs, and provides focused HTML/text part, link, and HTML-escaping assertions.

Both packages are optional and never imported by production packages. Prefer plain `testing`/`httptest` whenever it is already concise; see [docs/testing.md](docs/testing.md) for build prerequisites, testing boundaries, and examples.

### Email sources

Pass `email.Config{Runtime: runtime.Config{Bundle: runtime.BundleFS(files, "server/email/entry-email.cjs")}}` (or `BundleFile` / `BundleBytes`) for an explicit source. It overrides `Dir`, `FS`, and `Dev` and keeps its own bundle name, `GlobalName`, and reload setting. `Runtime.GlobalName` overrides the manifest global, then defaults to `__PB_EMAIL__`.

Without `Runtime.Bundle`, `email.New` uses manifest-driven `FS` or `Dir` sources. Manifest-driven loading reads `server/email/pbssr-manifest.json` (requiring `kind: "email"`), uses its effective `generation.entry` (or stable `entry`), `global`, and validates `requires` capabilities before rendering. Invalid manifests or unsupported capabilities fail `Validate`, `Render`, `Templates`, and `ValidateTemplates`; explicit `Runtime.Bundle` overrides skip manifest-driven discovery.

When no manifest is present in `FS` or `Dir`, the fallback entry is `server/email/entry-email.cjs`. FS paths are confined to the supplied FS; disk sources use `BundleFile` with byte comparisons when `Dev` is true. When no source is configured, email has no bundle and `Render` returns `ErrBundleNotFound`. Email `Render`, `Templates`, and `ValidateTemplates` always use fresh VMs without Fetch by default.

### Typed email templates and delivery

Define typed descriptors over an existing `*email.Renderer` with `email.Template[P]` or `email.NewTemplate[P]`:

```go
type WelcomeProps struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}

var WelcomeEmail = email.NewTemplate[WelcomeProps]("welcome")

// At startup, validate exports and required template names in a single fresh VM:
if err := renderer.ValidateTemplates(ctx, WelcomeEmail.Name); err != nil {
	return fmt.Errorf("validate email templates: %w", err)
}

msg, err := WelcomeEmail.Render(ctx, renderer, WelcomeProps{
	Name: name,
	URL:  welcomeURL,
})
```

- **Typed props without a second pool or codegen.** `Template[P]` wraps `Renderer.Render` directly and preserves untyped `Renderer.Render` for dynamic templates. Go compile-time typing constrains Go-side props; it does not validate TypeScript runtime props inside the JavaScript bundle.
- **Structured missing-template errors.** Missing or empty template names from `Render`, `Template[P].Render`, or `ValidateTemplates` return `*email.TemplateNotFoundError`, which wraps `email.ErrTemplateNotFound` (and any underlying `*runtime.JSError` on render) and exposes `Name`, `Missing`, and `Available` (when populated by `ValidateTemplates`).
- **Bring your own delivery.** `email.Message` holds transport-independent rendered content (`Subject`, `HTML`, `Text`) and is **not** a complete RFC 5322/MIME message. `HTML` is always non-empty on success; `Subject` and `Text` are optional depending on the template. Recipients, sender, subject fallback wording, headers, attachments, MIME encoding, retries, queueing, and SMTP/provider delivery stay in the application or your chosen mail library. See [docs/email.md](docs/email.md) for standalone rendering and pinned offline recipes for standard-library MIME, `go-mail`, PocketBase, and the Resend Go SDK. Applications that need a test seam can declare their own minimal interface structurally satisfied by `*email.Renderer`:

```go
type EmailRenderer interface {
	Render(ctx context.Context, name string, props any) (email.Message, error)
}

var _ EmailRenderer = (*email.Renderer)(nil)
```

- **Fresh-VM isolation by default (no email reuse opt-in).** Email messages frequently carry per-recipient secrets (OTPs, magic links, reset tokens). `email.Render`, `Template[P].Render`, `email.Templates`, and `ValidateTemplates` always run in fresh Goja VMs so module-level closures cannot leak state across recipients. Benchmarks in `pbssr/email/bench_test.go` show fresh-VM fixture renders complete in sub-millisecond time (~0.35 ms/op on Apple M3, with zero allocation overhead from `Template[P]` over untyped `Render`) compared to typical SMTP/API delivery latency, so `pbssr/email` does not expose an email VM reuse opt-in.

### Upgrading email bundles

**Rebuild existing `defineEmails` bundles with the updated `pbssr/email` package for unknown names to match `errors.Is(err, email.ErrTemplateNotFound)`.** Replace the generated `server/email/entry-email.cjs` and rebuild the Go binary if it embeds that file. Custom bundles should throw or reject an error with `code: "PBSSR_EMAIL_TEMPLATE_NOT_FOUND"` for unknown names.

Previously built bundles still render known templates. An unknown name in an unmarked bundle returns the JavaScript error without the sentinel. Component failures can use the same wording, so Go ignores message text. An empty name always returns the sentinel before JavaScript runs.

### Renderer defaults

These are current `pbssr.Config` defaults. See the [security model](docs/security-model.md) for limitations and proposed changes.

| Field | Default | Meaning |
| --- | --- | --- |
| `RenderTimeout` | `3s` | Per-render deadline; cancels Goja and active subrequests |
| `MaxConcurrent` | `max(2, min(8, GOMAXPROCS))` | Active render concurrency cap |
| `AcquireTimeout` | `0` (`New`) / `2s` (`NewSite`, `RegisterSite`) | Slot wait bound before returning `ErrBusy` (also bounded by request `ctx` and `RenderTimeout`); `0` fails immediately for standalone `New`, Site defaults `0` to `2s`, and `runtime.FailFast` (`-1`) explicitly fails immediately at Site; other negative values fail validation |
| `PoolSize` | `MaxConcurrent` | Max idle initialized VMs kept warm across GC cycles |
| `MaxRendersPerVM` | `500` | Recycles pooled VMs to bound JS module-cache heap growth |
| `MaxIdleTime` | `5m` | Evicts idle VMs on subsequent acquisition |
| `MaxPendingAsync` | `32` | Max unsettled `DispatchAsync` tasks per run |
| `MaxAsyncWorkers` | `256` | Max concurrent runtime async worker slots |
| `MaxPendingTimers` | `4096` | Max active execution-scoped timers (zero-delay, delayed, and intervals) per VM; overflow throws a JS `TypeError` |
| `MaxTimerTicks` | `4096` | Cumulative timer callbacks per execution; exceeding returns `runtime.ErrTimerTickLimit` |
| `MaxFetchCount` | `32` | Max `fetch()` calls per render |
| `MaxConcurrentFetches` | `4` | Active JS fetch calls per render, including uploads |
| `MaxTotalFetchBytes` | `32 MiB` | Combined JS fetch request and response bodies per render |
| `MaxFetchResponseBytes` | `8 MiB` | Max buffered bytes per subrequest response |
| `MaxRequestBodyBytes` | `1 MiB` | Default for JS subrequests and limit per incoming HTTP body for `Fetch`/`ServeFetch` |
| `MaxRequestHeaderBytes` | `64 KiB` | Max bytes per parsed or host-selected SSR request header set |
| `MaxResponseBodyBytes` | `8 MiB` | Max SSR response body size |
| `MaxResponseHeaderBytes` | `64 KiB` | Max frontend SSR header bytes before merging with host headers |
| `AllowFetch` | `nil` | Denies in-process subrequests until the host grants specific routes and methods |
| `AllowOutboundFetch` | `nil` | Denies outbound subrequests until the host grants specific destinations |
| `AllowJSCredentials` | `false` | Rejects JS-supplied `Cookie`, `Cookie2`, and `Authorization` on in-process subrequests |
| `ExposeWindow` | `false` | Keeps `typeof window === 'undefined'` so libraries detect SSR properly |

**Uniform limit and validation semantics:**

- `0` selects the documented safe default shown above.
- `> 0` sets an explicit bound.
- `< 0` is a configuration validation error unless the field explicitly supports a named sentinel:
  - `runtime.NoTimeout` (`-1`) disables `RenderTimeout` or `MaxIdleTime`.
  - `runtime.Unlimited` (`-1`) disables `MaxConcurrent`, `MaxRendersPerVM`, individual Fetch count/byte limits, or HTTP request/response byte limits.
  - `runtime.FailFast` (`-1`) keeps `AcquireTimeout` as immediate failure where `0` means the Site's `2s` default.
- `PoolSize`, `MaxPendingAsync`, `MaxAsyncWorkers`, `MaxPendingTimers`, `MaxTimerTicks`, and `CacheConfig` limits reject all negative values. `SiteConfig.Warmup < 0` fails validation.

`Normalized()` applies only zero defaults and preserves explicit bounds, sentinels, and invalid negative values so validation reports them rather than silently replacing a negative bound with a default. `Config.ValidateConfig()` composes runtime, Fetch, HTTP, and module capability validation; `SiteConfig.ValidateConfig()` also validates `Warmup` and `CacheConfig`.

### SSR HTTP I/O limits

The request header limit applies separately to `req.Header`, `RequestHeaders` and `SubrequestHeaders`. PBSSR checks them before cache lookup or VM execution. Site also checks the resulting header set when it adds Content-Type. Each field costs its name and value in bytes plus four bytes for the separator and line ending. Repeated values each count as a field. The response limit counts the frontend headers before filtering or merging, including separate Set-Cookie values. The host owns its own response headers and framing.

PBSSR skips request bodies for GET and HEAD. For other supported methods it rejects an oversized declared length before reading, then enforces the limit while buffering regardless of the declared length. A one-byte overflow probe never reaches JavaScript. PBSSR closes the request body on an I/O limit rejection or body read failure. Buffered responses also check returned ReadableStream chunks before accumulating them. Streaming responses check each chunk before writing or flushing it and try to cancel the reader on failure. HEAD and bodyless statuses keep their header and framing rules without draining the output body.

HTTP adapters report oversized request headers as 431. The default error responses for oversized request bodies and pre-commit oversized SSR output are 413 and 502 respectively. Pre-commit render errors can use the configured fallback. A stream that already committed keeps its status and any chunks sent so far, and the adapter reports the error through its normal error handling. `runtime.Unlimited` (`-1`) disables that check; other negative limits fail validation.

#### Host deadlines, memory and admission

Configure the host HTTP server's read, write and idle deadlines and header cap, or equivalent controls in a reverse proxy. For example:

```go
srv := &http.Server{
	Addr:              ":8080",
	Handler:           site,
	MaxHeaderBytes:    1 << 20,
	ReadHeaderTimeout: 5 * time.Second,
	ReadTimeout:       10 * time.Second,
	WriteTimeout:      15 * time.Second,
	IdleTimeout:       60 * time.Second,
}
```

Go parses the request line and headers before PBSSR runs, and PBSSR checks its own parsed and selected header sets after that. Incoming request bodies are read and bounded before a renderer slot is acquired and before `RenderTimeout` starts, so `ReadTimeout` and proxy ingress limits must cover slow or concurrent uploads too. `WriteTimeout` must cover writing a buffered response after the render and the intended duration of a stream; hosts serving long streams can manage write deadlines per request with `http.ResponseController` or a proxy timeout. Set all deadlines against end-to-end request time and make custom handlers and transports honor cancellation.

These limits bound supported I/O and work, not a hard heap quota. Fresh VMs separate JavaScript state, but Goja and the application share the Go process heap: compiled bundles, source maps, VM heaps, response objects and temporary copies can exceed configured body budgets. For example, an exact 8 MiB SSR response allocates about 24 MiB of temporary Go memory, and a 32 MiB Fetch budget can allocate several times that while handling copies. Size process or container memory limits, render concurrency and HTTP/proxy admission for the whole application.

Per-Site render slots (`MaxConcurrent` with the `2s` Site `AcquireTimeout`) bound active renders and queue wait. Shared application-wide admission across multiple Sites, multiple Renderers or other expensive routes remains host-owned: tune each renderer and use the HTTP server, proxy, middleware semaphore or container limits for an aggregate cap. The [resource budget calibration](PERFORMANCE-BASELINE.md#consumer-resource-limits) records sustained local measurements and why a library-level shared limiter was not added.

### Executing renders

Use `Fetch` for buffered responses (needed when inspecting status/headers or wrapping in `ResponseCache`) and `ServeFetch` to flush `ReadableStream` chunks incrementally to an `http.ResponseWriter`:

```go
res, err := renderer.Fetch(req, pbssr.FetchOptions{
	Origin:            "https://example.com",
	Context:           map[string]any{"template": htmlTemplate},
	RequestHeaders:    selectedClientHeaders,
	SubrequestHeaders: forwardAuthHeaders,
})
if err != nil {
	return err
}
defer res.Body.Close()

// Incremental streaming (React 19 renderToReadableStream, etc.):
err = renderer.ServeFetch(w, req, pbssr.FetchOptions{
	Origin:  "https://example.com",
	Context: map[string]any{"template": htmlTemplate},
})
```

### Request-scoped inputs, ownership layers, and stream lifetime

Six lifetimes stay independent: (1) **compilation** (source bytes to a validated program, no request data), (2) **VM/build generation** (initialized pooled VMs tied to one published runtime revision; reset is not heap isolation), (3) **request/app instance** (prepared inputs plus app objects created per render), (4) **backend/data cache** (host-owned databases, APIs and query caches; explicit invalidation), (5) **shared response cache** (`ResponseCache` entries keyed by canonical request dimensions and runtime revision), and (6) **browser state** (the separate client heap and its own app instance). A cache hit skips layer 3 entirely: no VM acquisition and no app construction.

Each prepared execution snapshots mutable host inputs once: `RequestHeaders`/`SubrequestHeaders`/`HostResponseHeaders` are cloned, and `Context` is marshaled to bounded JSON (1 MiB maximum). Invalid or unrepresentable context values (channels, functions, NaN, cycles, unsupported map/struct types) fail closed with an error and private headers instead of silently rendering without context or changing privacy/cacheability. The same snapshot is used for privacy/key checks, miss rendering and permitted SWR refresh; `CacheConfig.KeyFunc` sees a defensive `json.RawMessage` copy. Callers may mutate their original maps after `Fetch`/`ServeFetch` returns a stale response without racing with the background refresh. `Origin` is resolved canonically before keys; `CachePartition` is the host's explicit public variant marker. Standard Fetch `Request` semantics remain: method, canonical URL, selected headers and body. Host-only `Context` is the second argument to JS `fetch(request, context)` and is never automatically serialized into HTML or browser bootstrap; the app explicitly selects bootstrap data. Incoming client headers stay opt-in and host-only headers/config never become browser-visible automatically.

Streaming `ReadableStream` pulls happen while the VM run and its request scope are still active—not merely until the `Response` is returned. Lazy pulls, async continuations and cancellation cleanup remain inside `activeCtx`/`subCtx`, execution-scoped timers, async worker accounting and optional ALS propagation until full consumption, stream error, panic, timeout or client disconnect. Stream cleanup uses explicit open/reading/completed/failed/canceled transitions, cancels best effort, releases the reader lock and lets run exit cancel timers, cancel derived contexts and drop queued worker completions, so no detached JS callback leaks into the next pooled run. There is no `waitUntil` or detached JS task API; unawaited work is discarded at run end. Go workers own resources they still need and must honor their context.

```ts
// Request-scoped application factory: ordinary code, identical on fresh and pooled VMs.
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

Immutable module-scope definitions (functions, frozen constants, framework definitions, compiled template helpers) are safe to reuse. Request-specific mutable state (auth/session data, request counters, per-tenant caches, module-level `let`/objects/arrays, `globalThis` mutations, or third-party/native retention) is not: pooled VMs retain module closures and heap mutations. The negative-control test in `request_scope_test.go` intentionally shows a mutable singleton incrementing across pooled runs while fresh VMs reset it. `IsolationAllowPooled` is opt-in only for audited public, stateless or request-scoped bundles; authenticated and private requests always run fresh and are never shared. No `pbssr.useState` or global reset helper is required. `AsyncLocalStorage` is available for ambient request-scoped propagation across async/stream boundaries, but it is not an isolation boundary or reset mechanism.

### Request privacy and `RenderPolicy`

`FetchOptions.Policy` is the canonical `pbssr.RenderPolicy`:

```go
opts := pbssr.FetchOptions{
	Policy: pbssr.RenderPolicy{
		Visibility: pbssr.Public,              // Auto (zero: private), Public, Private
		Isolation:  pbssr.IsolationFresh,      // Fresh (zero), AllowPooled
		Cache:      pbssr.CachePolicyAuto,           // Auto (zero), Bypass
	},
}
```

| Policy / signal | VM on cache miss | Shared response cache | Notes |
| --- | --- | --- | --- |
| Zero value `Policy{}` / `Visibility: Auto` | Fresh | Bypass; send `Cache-Control: private, no-store` | Deny by default; `ReasonAuto` |
| `Visibility: Private` | Fresh | Bypass; send `Cache-Control: private, no-store` | `ReasonExplicitPrivate` |
| `Visibility: Public`, `Isolation: IsolationFresh`, `Cache: CachePolicyAuto` | Fresh | Eligible for buffered GET/HEAD | A cache hit skips VM creation; a miss renders fresh and may store |
| `Visibility: Public`, `Isolation: IsolationAllowPooled`, `Cache: CachePolicyAuto` | May reuse a pooled VM | Same eligibility as Public | Independent audited opt-in |
| `Isolation: IsolationFresh` | Fresh | Unchanged by isolation | Explicit fresh does not imply cache bypass |
| `Cache: CachePolicyBypass` | Otherwise applicable isolation | Skip lookup, sharing, storage and revalidation | Never grants pooling by itself |
| Any host privacy signal | Fresh | Bypass; send `Cache-Control: private, no-store` | Overrides Public |
| Unknown `Visibility` | Fresh | Bypass; private headers | Treated as Private; `ReasonInvalidVisibility` |
| Unknown `Isolation` | Fresh | Otherwise eligible | Treated as `IsolationFresh`; `ReasonInvalidIsolation` |
| Unknown `Cache` | Otherwise applicable isolation | Bypass | Treated as `CachePolicyBypass`; `ReasonInvalidCache` |

The host authorizes access before rendering. `Public` asserts that the URL,
body, loader results, and rendered output are public. Use
`Policy.Visibility = pbssr.Private` when custom authentication identifies a
user or when a route handles private data such as an invitation URL. PocketBase
route adapters also treat a resolved `RequestEvent.Auth` as private. Incoming
credentials, credentials explicitly exposed to JS or selected for subrequests,
unclassified application context, mutating methods, and restrictive or
unrecognized host cache directives or writer headers always override `Public`,
forcing private fresh execution, `Cache-Control: private, no-store`, and cache
bypass. Writer-based paths check the host's response headers. For buffered
calls without a writer, pass them in `HostResponseHeaders`. Header checks
classify requests. Credential forwarding still requires the host's explicit
header selection and Fetch permission.

Application `Context` needs `ContextIsPublic: true` with
`Policy.Visibility: Public`. Use `CachePartition` separately to key shared
responses by public context variants such as locale. Site classifies and
partitions its own template when it supplies the entire context. The template
never classifies application data.

Call `pbssr.EvaluateRequestPrivacy(req, opts)` to inspect effective visibility,
VM isolation on a miss (`FreshVM`), cache eligibility, and reason codes without
running the bundle. `RequestPrivacyDecision.FreshVM` describes execution on a
cache miss only; it is independent of shared cache eligibility. For writer-based
paths, include the host's headers in `opts.HostResponseHeaders` when inspecting
the decision. A cache hit skips VM execution.

Only set `Policy.Isolation = pbssr.IsolationAllowPooled` after auditing the
bundle, its dependencies and native extensions for retained inputs, URLs and
API results. A pooled VM can retain module state and mutations even after
cleanup. A fresh VM gives the render its own JavaScript heap. Go memory,
resources and services remain shared.

### Error sentinels and stats

Check errors with `errors.Is`:

- `pbssr.ErrBundleNotFound`: bundle file missing on disk or in `BundleFS`.
- `pbssr.ErrBundleTooLarge` signals an entry over the [bundle limit](#bundle-byte-limits).
- `pbssr.ErrBusy`: all `MaxConcurrent` render slots are in use (and `AcquireTimeout` elapsed). Without a fallback, `Handler`, `Site`, and `pbssr/pocketbase` return HTTP `503 Service Unavailable` with `Retry-After: 1` (preserving any host-set `Retry-After` header).
- `pbssr.ErrClosed`: renderer was closed via `Close()`.
- `pbssr.ErrRequestBodyTooLarge` / `pbssr.ErrResponseBodyTooLarge`: body limit exceeded.
- `pbssr.ErrFetchLimitExceeded`: render exceeded `MaxFetchCount`.

Call `renderer.Stats()` to inspect `ActiveRenders`, `IdleVMs`, `TotalRenders`, `VMCreations`, `VMRecycles`, `VMEvictions`, and `BundleReloads`.

### HTTP error, commitment, and fallback contract

`Handler`, `Site`, and `pocketbase.Handler` share one error-to-status mapping and
fallback eligibility policy. Public error bodies are generic and redacted;
diagnostic causes remain available to `OnError` and observers. Buffered
adapters validate the JS `Response` status/headers/body before committing.
Streaming commits the status and headers before the first chunk and reports
later failures without a second response.

| Condition | HTTP result (pre-commit) | Fallback |
| --- | --- | --- |
| Response already committed / stream started | Preserve status and bytes sent so far; report via `OnError` and observer | Never; no double commit |
| `ErrInvalidProxyOrigin` | `400 Bad Request` + private headers | Never |
| `ErrRequestHeadersTooLarge` | `431 Request Header Fields Too Large` + `Cache-Control: private, no-store` | Never |
| `ErrRequestBodyTooLarge` | `413 Request Entity Too Large` | Never |
| Client canceled (`errors.Is(err, context.Canceled)` and request context canceled) | Report via `OnError`/observer; write nothing | Never |
| Unauthorized/private artifact path, disallowed method, `Options` error | Routing status / redacted mapped error; no shell | Never |
| `ErrBusy` | `503 Service Unavailable` + `Retry-After: 1` unless host set | Allowed if configured |
| `ErrClosed`, `ErrBundleNotFound`, `fs.ErrNotExist` | `503 Service Unavailable` | Allowed if configured |
| `context.DeadlineExceeded` | `504 Gateway Timeout` | Allowed if configured |
| `ErrResponseBodyTooLarge`, `ErrResponseHeadersTooLarge` | `502 Bad Gateway` | Allowed if configured |
| Other execution or invalid JS response error | `500 Internal Server Error` (redacted) | Allowed if configured |
| Valid app response (200 JSON/text/XML, 204, 303/redirect, 304, 404, 500, repeated headers, cookies) | Preserve status, headers, cookies, HEAD/bodyless rules | Only buffered 5xx when `FallbackOn5xx: true`; 2xx never status-fallback |
| Stream fails after headers commit | Abort/report; cancel stream reader; clean up VM/generation | Never |

## fetch() routing, outbound transport, and security

Both in-process and outbound Fetch start denied. Set `AllowFetch` to grant specific routes and methods on the configured origin. PBSSR also recognizes the in-memory `http://127.0.0.1` origin used when a bundle initializes before a request. Both origins require a route grant and a handler. `Fetch.Config.Handler` or the per-render `FetchOptions.Handler` should run the usual authentication, authorization, tenant and CSRF middleware. PBSSR's route adapters use `pbssr.IsSubrequest(r)` to stop recursive SSR. Custom page handlers that call the renderer directly should check this marker before rendering and make authentication decisions through their usual middleware.

For reusable in-process route policies, `fetch.AllowRoutes("GET /api/site/info", "GET /api/site/issues/{slug}")` returns a predicate and a construction error. Patterns use uppercase ASCII-letter methods and exact paths; a named ASCII identifier in braces matches exactly one nonempty segment. A trailing slash is significant, and GET does not grant HEAD. Invalid patterns fail construction. The predicate rejects malformed or ambiguous paths, any `RawPath`, percent signs in decoded paths, and inconsistent `RequestURI` metadata. These restrictions are stricter than Fetch target validation and can exclude otherwise valid encoded URLs. It ignores query strings; compose it with a separate query predicate when query parameters need restrictions. Custom `AllowFetch` predicates remain supported. A route grant only permits dispatch: the host handler still performs authentication, authorization, tenant and CSRF checks.

Use `AllowOutboundFetch` to grant specific HTTP(S) destinations. `DisableOutboundFetch` takes precedence over the callback. The built-in transport resolves addresses when opening a connection, rejects special-use addresses including IPv4-mapped equivalents, and connects only to checked IPs. It rejects a DNS result set containing both eligible and blocked addresses. It connects directly, ignores environment proxies and mutable Go default transport hooks, and uses standard TLS certificate verification for the URL hostname. PBSSR rejects URL user information and adds no credentials or cookie jar to network requests.

```go
renderer := pbssr.New(pbssr.Config{
	Fetch: fetch.Config{
		Handler: apiMux,
		AllowFetch: func(r *http.Request) bool {
			return r.Method == http.MethodGet && r.URL.Path == "/api/posts"
		},
		AllowOutboundFetch: func(r *http.Request) bool {
			return r.Method == http.MethodGet &&
				r.URL.Scheme == "https" && r.URL.Host == "api.cms.example" && r.URL.Path == "/posts"
		},
	},
})
```

Treat `Fetch.Transport` as trusted Go code. PBSSR still checks permission before calling its `RoundTrip`. A custom transport controls network resolution, proxy behavior, TLS and credentials, so the host is responsible for equivalent connection-level protections and for keeping each `RoundTrip` to one hop.

- The policies see the resolved HTTP(S) URL with a lowercase hostname, default ports removed, and fragments removed. Use ASCII DNS names (including Punycode for international names) or IP literals. A trailing DNS dot is significant for origin matching. PBSSR rejects ambiguous authorities, escaped path separators, and ambiguous path segments before dispatch.
- Use `FetchOptions.RequestHeaders` to select the headers visible to JS. PBSSR supplies `SubrequestHeaders` only to in-process handlers and gives those host-selected values precedence over JS headers. `AllowJSCredentials` is a separate, trusted option for bundles intentionally allowed to supply in-process credentials.
- PBSSR checks the method and destination on each followed redirect, up to five redirects. Changing origin discards host-selected headers, context values, and JS headers other than metadata needed to describe a retained body. A redirect back cannot restore them. Cancellation and deadlines continue to apply. Check where redirects may send request bodies in your destination and route policies.
- Fetch budgets, `RenderTimeout`, and JS `AbortSignal` apply to both same-origin and outbound requests.

Permissions and redirect behavior are exercised through Goja with fake handlers and transports. The transport tests use simulated DNS answers and verify direct dialing, special-use filtering, and isolation from ambient proxy, dial and TLS settings. Renderer and PocketBase tests cover recursion and the configured origin.

### Canonical origin and trusted proxies

Set `FetchOptions.Origin` from host configuration when the application has a
canonical URL. A per-request host option takes precedence over the Handler or
Site origin. PocketBase Site uses its own origin, then `Handler.Origin`, then
the scheme and authority of PocketBase's Application URL. A path in the
Application URL is allowed. User information, queries and fragments are
rejected. Place App and WebDavao supply their existing canonical origins
through these options.

PBSSR validates and normalizes the selected origin before rendering or cache
lookup. It uses that same origin for the JS request URL, `location`, relative
Fetch targets and the mandatory cache key. Origins must be HTTP(S) with an
unambiguous authority and an optional trailing slash. The local default is
`http://127.0.0.1`. Incoming `Host`, the request URL's authority, TLS and
forwarding headers have no effect by default.

Use `Config.TrustedProxy` when a directly connected proxy must select among
several approved origins and the host hasn't supplied a canonical origin.
For a Site, set the policy on its `Renderer` config. For PocketBase Site,
the Application URL also takes precedence over the policy when it is set.

```go
proxy, err := pbssr.NewTrustedProxyPolicy(
    []netip.Addr{netip.MustParseAddr("192.0.2.10")},
    []string{"https://www.example.com", "https://docs.example.com"},
)
if err != nil {
    return err
}
renderer := pbssr.New(pbssr.Config{TrustedProxy: proxy})
```

- Keep `Request.RemoteAddr` set to the actual socket peer. The policy matches
  exact IPs, with IPv4-mapped peers treated as IPv4. A request from an unlisted
  peer uses the local default when there is no configured origin.
- The trusted edge must overwrite `X-Forwarded-Host` and `X-Forwarded-Proto`
  with one authority and one HTTP(S) scheme based on its own validated routing.
  It must remove `Forwarded` and `X-Forwarded-Port`. Put a non-default port in
  `X-Forwarded-Host`. PBSSR ignores client-IP metadata such as `X-Forwarded-For`
  and accepts only a single origin assertion from the direct peer.
- Missing, repeated, conflicting, malformed or unapproved origin metadata from
  a trusted peer returns `ErrInvalidProxyOrigin` before cache lookup or SSR.
  The net/http and PocketBase route adapters return HTTP 400 with
  `Cache-Control: private, no-store` and skip fallback.
- The proxy policy selects an origin. `AllowFetch` still controls dispatch,
  the host handler still authorizes each subrequest, and
  `SubrequestHeaders` still controls which host credentials are forwarded.

### Fetch budgets

The five Fetch limits in the [defaults table](#renderer-defaults) are the default per-run budgets. They were checked against the consumer and sustained workloads in the [resource budget calibration](PERFORMANCE-BASELINE.md#consumer-resource-limits) and kept: four active calls, 32 attempts, 1 MiB per request body, 8 MiB per response body and 32 MiB of combined bodies per run. Both `fetch.Config` and renderer `Config` use zero for the default and `runtime.Unlimited` (`-1`) to disable an individual Fetch limit; other negative values fail validation. The host should also set HTTP read and write deadlines. These limits bound I/O and work. They cannot enforce a hard heap quota; an exact 8 MiB response allocates about 24 MiB of temporary Go memory.

- Each JS `fetch()` attempt counts once, including rejected attempts. Admission precedes reading the upload. A fifth active call or a 33rd attempt rejects immediately by default. Redirects use the same slot. The [runtime worker limits](COMPATIBILITY.md#pooling-caching-and-resource-limits) apply separately. Abort cancels the work, and a dispatched worker keeps both slots until it returns.
- All calls in a run share one body budget. PBSSR charges requests as it serializes them, including multipart framing and each stream chunk. It charges retained bodies again on redirect replay. It counts each response as a handler writes or a transport body is read, including intermediate responses. A later failure leaves earlier charges in place. Headers, wire framing and the outer SSR request and response are outside this total.
- Transport reads reserve up to 32 KiB each and return unused capacity after each read. A synchronous write or upload that cannot fit alongside outstanding reservations fails immediately. At a limit, a reader may probe one byte for EOF. PBSSR never delivers that extra byte. Overflow rejects the fetch and cancels the affected I/O. Handlers and custom transports must honor cancellation.

### Testing `fetch()` with deterministic fixtures (`fetch/fetchtest`)

Import the optional `github.com/nedpals/playground/pbssr/fetch/fetchtest` package to test real Goja `fetch()` calls, SSR loaders, `ResponseCache` hit counts, credentials, and outbound transports with standard `testing.TB`, `http.Handler`, `http.RoundTripper`, and `httptest`—without touching the network or weakening host authorization:

- **Separate in-process handler and outbound transport seams:** Use `fetchtest.New(tb)` (`*fetchtest.Handler`, implementing `http.Handler`) for `fetch.Config.Handler` or `httptest.NewServer`, and `fetchtest.NewTransport(tb)` (`*fetchtest.Transport`, implementing `http.RoundTripper`) for `fetch.Config.Transport` or `http.Client`. Both keep production `AllowFetch`, `AllowOutboundFetch`, and `AllowJSCredentials` checks intact.
- **Strict default with goroutine-safe cleanup:** Unmatched requests are recorded, receive an explicit failure (`501 Not Implemented` on `Handler`, `*fetchtest.UnexpectedRequestError` wrapping `fetchtest.ErrUnexpectedRequest` on `Transport`, never falling through to the network), and fail on the test goroutine during `tb.Cleanup` (never calling `Fatal`/`FailNow` from worker goroutines). Opt out per test with `fetchtest.WithAllowUnexpected()`.
- **Fixtures & `pbssr-check` JSON compatibility:** Register routes with `JSON`, `Text`, `Bytes`, `Status`, `Respond`, `HandleFunc`, `MatchFunc`, or `Transport.Error`, or load `pbssr-check`-compatible JSON fixtures (`{ "status", "headers", "body" }`) via `LoadJSON`, `LoadFS`, `LoadFile`, or pure `ParseFixtures` / `LoadFixturesFS` / `LoadFixturesFile`. Matching is strict on method, path, and query string by default (`WithPathFallback()` opts into `pbssr-check` query fallback).
- **Thread-safe snapshots & redacted diagnostics:** Inspect `Calls()`, `UnexpectedCalls()`, `Count(method, path)`, `AssertCalled`, `AssertNotCalled`, `AssertNoUnexpected`, and `Reset()`. Captured bodies are bounded (`DefaultMaxRecordedBodyBytes`, 64 KiB). Explicit tests can inspect captured headers (`call.Headers`), while default failure messages, `Request.String()`, and `RedactHeaders` redact `Cookie`, `Cookie2`, `Authorization`, `Proxy-Authorization`, `Set-Cookie`, URL userinfo, and query string values.
- **Deterministic channel barriers (zero `time.Sleep`):** Attach `fetchtest.NewBarrier()` with `.WithBarrier(b)` and coordinate via `WaitStarted`, `WaitArrivals`, `WaitInFlight`, `WaitCanceled`, `ReleaseOne`, and `Release` to test `context.Context` / `AbortController` cancellation, singleflight coalescing, and `MaxConcurrentFetches` budgets deterministically.

## Web Platform, Streams, and optional Node APIs

### Built-in Web APIs

| Surface | APIs |
| --- | --- |
| Fetch and URL | `fetch` (including `ReadableStream` request bodies), `Request` (`redirect`, `clone()`), `Response` (`clone()`, `json()`, `redirect()`, `error()`, `bytes()`, `formData()`), `Headers` (`getSetCookie()`), `URL` (`canParse()`, `parse()`), `URLSearchParams`, `FormData` (URL-encoded and binary-preserving multipart), `Blob`, `File` |
| Web Streams | `ReadableStream` (`from()`, `tee()`, `pipeTo()`, `pipeThrough()`, `for await...of` via `Symbol.asyncIterator`), `WritableStream`, `TransformStream`, `TextEncoderStream` (split UTF-16 surrogate pairs), `TextDecoderStream` (streaming UTF-8, `fatal`, `ignoreBOM`) |
| Core platform | `TextEncoder`, `TextDecoder`, `AbortController`, `AbortSignal` (including `AbortSignal.timeout(ms)`), `Event`, `CustomEvent`, `EventTarget`, `DOMException`, `MessageChannel`, `structuredClone`, `queueMicrotask`, `atob`/`btoa`, `performance.now()`, `console`, per-request `localStorage` and `sessionStorage` |
| Timers | Execution-scoped `setTimeout`, `clearTimeout`, `setInterval`, `clearInterval`, `setImmediate`, `clearImmediate` with callback arguments, positive delays, repeating intervals, clearing, and bounded budgets |
| Go-backed `Intl` and `crypto` | `Intl.DateTimeFormat` (real IANA `timeZone` via `time.LoadLocation`), `Intl.NumberFormat`, `Intl.Collator`, `Intl.PluralRules`, `Intl.ListFormat`, `Intl.Locale`, `crypto.getRandomValues`, `crypto.randomUUID`, `crypto.subtle` (`digest` SHA-1/256/384/512, HMAC `importKey`/`sign`/`verify`) |

### Execution-scoped timers

PBSSR timers are owned by the active VM execution, not a persistent process event loop:

- **Scheduling and ordering:** Zero-delay timers (`setTimeout(fn, 0)`, `setImmediate`, and `MessageChannel` delivery) use a FIFO queue. Positive-delay timers and intervals use a min-heap ordered by `(dueTime, insertionSeq)`, so equal deadlines fire in insertion order. `VM.Await` multiplexes ready host completions (`DispatchAsync`), due timers, zero-delay work, and run cancellation without busy waiting; timers scheduled by a stream producer stay eligible while the stream is consumed inside the execution scope.
- **Delay conversion:** `NaN`, `±Infinity`, and nonpositive delays become `0`. Finite delays greater than `2147483647` ms clamp to `2147483647` ms. Non-function handlers return `0` without evaluating string code, and callback arguments are forwarded.
- **Intervals and clearing:** `setInterval` re-arms at `now + interval` after each callback finishes (no catch-up bursts) only if the interval was not cleared during the callback and the execution is still active. `clearTimeout`, `clearInterval`, and `clearImmediate` accept timer IDs and free pending capacity immediately.
- **Lifetime and initialization:** Positive-delay and interval timers created during `InitVM`, `Validate`, or `Warmup` are returned as IDs without retaining callbacks; existing zero-delay initialization timers may run during the first request. Run end, cancellation, validation, failed warmup, reload, disposal, and shutdown clear all remaining timers. A completed render never waits for unrelated pending timers, and pooled runs never observe expired timers from prior runs.
- **Budgets and errors:** `MaxPendingTimers` (default `4096`) bounds active zero-delay, delayed, and interval timers together; overflow throws a JS `TypeError` (`pbssr: pending timer limit reached`). `MaxTimerTicks` (default `4096`) is a cumulative per-execution callback budget across all timer kinds; exhaustion returns `runtime.ErrTimerTickLimit` (`pbssr: timer tick limit reached`). `VM.DrainZeroTimers(settled)` remains available for extension compatibility and respects the cumulative budget.
- **Abort and async context:** `AbortSignal.timeout(ms)` uses the positive-delay timer and cancellation propagates to in-flight `fetch()` subrequests. Optional `pbssr/asynccontext` snapshots are captured per timer/interval across delayed callbacks and independent Promise branches using generation expiry.
- **Non-goals:** No persistent event loop process, detached JS tasks/`waitUntil`, Node timer handle APIs (`ref`/`unref`), per-timer goroutines, or public injectable clock API. Host Go services own detached background work; timers remain bounded by `RenderTimeout`, `MaxPendingTimers`, and `MaxTimerTicks`. Timers do not relax fresh/private VM isolation.

### Optional `pbssr/nodejs` module and custom extensions

Add selected Node compatibility APIs and per-runtime named native modules via `nodejs.New(Options)` in `Runtime.Modules` (or `runtime.Config.Modules`) without adding `goja_nodejs` to the core module:

```go
renderer := pbssr.New(pbssr.Config{
	Runtime: runtime.Config{
		Bundle: runtime.BundleFS(bundleFS, "server/ssr/entry-server.cjs"),
		Modules: []runtime.Module{
			nodejs.New(nodejs.Options{
				FS:  bundleFS, // omit to disable filesystem require()
				Env: map[string]string{"PUBLIC_APP_NAME": "MyApp"},
				NativeModules: map[string]require.ModuleLoader{
					"app:kv": kvLoader,
				},
			}),
		},
		OnInitVM: pbadapter.BindJSVM(app),
	},
})
```

`nodejs.New` constructs a per-runtime `require.Registry` (never an ambient process-wide registry) shared safely across that runtime's pooled VMs, defensively clones `Options.Env` and `Options.NativeModules` at construction, and rejects invalid/conflicting native module entries or duplicate `require()` installation on the same VM. Module global registrations are deterministic: runtime fails fast with `runtime.ErrGlobalConflict` when a module overwrites a core global or another module's global, unless the module implements the optional `runtime.GlobalOverrideProvider` and declares intentional core replacements (`nodejs` does this for configured `EnableGlobalURL` -> `URL`/`URLSearchParams` and `EnableConsole` -> `console`). `nodejs.New` also implements `runtime.CapabilityProvider` to declare its installed module subsets honestly. `nodejs.Init` (and `nodejs.Chain`) remain available as the raw `*goja.Runtime` `OnInitVM` escape hatch. The default registry blocks file loading and binds `require("process")` and `require("node:process")` to the renderer's limited environment. A supplied `Options.Registry` controls its own modules and loaders, bypassing those PBSSR defaults. For example, a plain Goja Node registry can load disk modules, and a registered Node process module can expose host environment variables. `Options.Env` adds values to the renderer's global `process.env`; it does not restrict what a supplied registry exposes.

Treat custom registries, source loaders, native modules, and `fs.FS` implementations as trusted capabilities. Provide only the files intended for module loading. With `os.DirFS`, the host must also control symlinks because the filesystem follows them.

### Optional async context and minimal `AsyncLocalStorage`

Async context tracking is off by default. Opt in via `pbssr/asynccontext` (standalone `globalThis.AsyncLocalStorage`) or `pbssr/nodejs` (`require("node:async_hooks")` and `require("async_hooks")`):

```go
rt := runtime.New(runtime.Config{
	Bundle: runtime.BundleFS(bundleFS, "server/ssr/entry-server.cjs"),
	Modules: []runtime.Module{
		nodejs.New(nodejs.Options{
			EnableAsyncLocalStorage: true,
		}),
	},
})
```

- **Supported surface:** `new AsyncLocalStorage()`, `als.run(store, callback, ...args)`, and `als.getStore()` backed by immutable copy-on-write frames so concurrent `Promise.all` branches and independent `AsyncLocalStorage` instances do not interfere.
- **Propagated async boundaries:** Goja Promises / `async`/`await` / `queueMicrotask` (via the single runtime-owned Goja `AsyncContextTracker` adapter), execution-scoped timers (`setTimeout` including positive delays, `setInterval`, `setImmediate`), `MessageChannel` (`postMessage` delivery), and `VM.DispatchAsync` completion callbacks (which automatically covers `pbssr/fetch` subrequests and async extensions).
- **Provider seam and duplicate rejection:** Custom modules can register a single `runtime.AsyncContextProvider` (`Capture() any`, `Restore(snapshot any) (release func())`) per VM via `vm.SetAsyncContextProvider(provider)`. Duplicate registration returns `runtime.ErrDuplicateAsyncContextProvider` without overwriting the existing provider. Calling `nodejs.Init` (the raw `*goja.Runtime` escape hatch) with `EnableAsyncLocalStorage: true` fails explicitly with `nodejs.ErrAsyncLocalStorageRequiresModule` because it lacks `*runtime.VM` lifecycle hooks.
- **Generation expiry:** Every captured snapshot is tagged with the active VM run generation. Snapshots from bundle initialization, prior pooled runs, canceled runs, recycled VMs, or shut-down runtimes are discarded and cannot resurrect expired request state.
- **Streaming pull/cancel coverage:** Providers can optionally implement `runtime.StreamContextProvider` (`CaptureStreamContext() any`). The runtime restores the run's most recent ALS frame around host-driven lazy `ReadableStream` pulls, cancellation cleanup and reader-lock cleanup within the same run generation. The frame and tokens are cleared at run start/end, reset, recycle and dispose, so stale snapshots are inert and no request access survives into the next pooled run.
- **Unsupported Node `async_hooks` APIs:** `enterWith`, `exit`, `disable`, `AsyncLocalStorage.bind`, `AsyncLocalStorage.snapshot`, `AsyncResource`, `createHook`, `executionAsyncId`, `triggerAsyncId`, and `asyncWrapProviders` are intentionally omitted rather than partially stubbed.
- **Not a security isolation boundary:** `AsyncLocalStorage` is a request-context propagation convenience only—it does **not** isolate tenants, module-scoped JS closures, or heap state on a pooled VM. Authenticated or private requests still require fresh VMs (see [docs/security-model.md](docs/security-model.md)).

For the complete extension authoring contract—including single-owner Goja threading rules, VM lifecycle hooks, `DispatchAsync` admission, named native import bundler bridges, TypeScript declarations, and dev shims—see [docs/extensions.md](docs/extensions.md) and the standalone runnable examples in [examples/extensions](examples/extensions/README.md).

## Hosting sites with net/http

### Full site handler (`pbssr.NewSite`)

```go
site, err := pbssr.NewSite(pbssr.SiteConfig{
	PublicDir:    "./web/dist", // or PublicFS: embeddedDist
	Dev:          devMode,
	Origin:       "https://example.com",
	Warmup:       2,
	Handler:      apiMux,
	Renderer: pbssr.Config{Fetch: fetch.Config{AllowFetch: func(r *http.Request) bool {
		return r.Method == http.MethodGet && r.URL.Path == "/api/posts"
	}}},
	Stream:       false,  // set true to stream ReadableStream chunks (bypasses Cache)
	Cache:        &pbssr.CacheConfig{TTL: 30 * time.Second, StaleWhileRevalidate: 2 * time.Minute},
	AllowMethods: []string{"GET", "HEAD"}, // add "POST" for native HTML form actions
})
if err != nil {
	log.Fatal(err)
}
defer site.Close()

mux.Handle("/", site)
```

`SiteConfig.Handler` supplies the fallback target for the [selected Fetch policy](#renderer-configuration). When `Renderer.Runtime.AcquireTimeout` is zero, `NewSite` defaults it to `2s` (bounded by the request context and `RenderTimeout`) so short concurrent bursts queue briefly instead of returning `503` immediately; set `Renderer.Runtime.AcquireTimeout: runtime.FailFast` (`-1`) to fail fast explicitly, in which case default busy `503` responses include `Retry-After: 1` (preserving any host-set `Retry-After`); other negative durations fail validation. Setting `Stream: true` uses `Renderer.ServeFetch` to flush chunks incrementally and bypasses `ResponseCache`. Site reports a streamed render failure through `OnError`. It can run the configured fallback before headers are sent. When `Dev: true` and `OnError` is `nil`, `Site` logs SSR errors through `Runtime.Logger` (or `slog.Default()`).

`Site` exposes `ServeHTTP`, `Handle`, `ServePage`, `ServeShell`, `Fetch`, `Template`, `Shell`, `StaticFS`, `IsPrivatePath`, `StaticCacheControl`, `PreparePageOptions`, `ShouldFallback`, `Renderer`, `Cache`, `ValidateConfig`, `Validate`, `Close`, and `Shutdown`. `Renderer()`, `Cache()`, and `StaticFS()` return borrowed references (no ownership transfer): closing or shutting down the Site closes the underlying Renderer and ResponseCache, but closes only a Site-owned disk static root and never closes a host-supplied `PublicFS`. `Close()` rejects new work and cancels/starts draining resources; `Shutdown(ctx)` additionally waits for cache background SWR refreshes, dev generation renderers, and the underlying Renderer respecting `ctx`'s deadline. Both are idempotent and safe under concurrent/repeated calls; call `Shutdown` again with a fresh context after a deadline to finish waiting.

Static asset defaults: `/index.html`, `/sw.js`, and `/manifest.webmanifest` are served with `Cache-Control: no-cache`; `/assets/*` is served with `Cache-Control: public, max-age=31536000, immutable`. Directory paths in `StaticFS` fall through to SSR so they do not shadow frontend routes.

### Page handlers and frontend mounts

Register a site as the catch-all and use `site.Handle` on routes that need Go
policy before rendering. The callback can send its own response or call
`render(opts)`, which writes the page or fallback through `ServePage`.

```go
mux.Handle("GET /login", site.Handle(func(w http.ResponseWriter, r *http.Request, render pbssr.RenderPage) {
	w.Header().Set("Cache-Control", "no-store")
	_ = render(pbssr.FetchOptions{Policy: pbssr.RenderPolicy{Cache: pbssr.CachePolicyBypass}}) // ServePage writes the response or fallback.
}))
```

Create one `Site` per independent build. For a site under `/console`, set
`MountPath: "/console"` and register it on that prefix in your mux. Use the
public prefix when registering explicit routes on a plain `http.ServeMux`.

```go
console, err := pbssr.NewSite(pbssr.SiteConfig{
	MountPath: "/console",
	PublicDir: "./console/dist",
	Origin:    "https://example.com",
	Handler:   apiMux,
})
if err != nil {
	log.Fatal(err)
}
defer console.Close()
mux.Handle("/console/", console)
```

Build the console frontend for `/console/` and configure its frontend router
for that base path. PBSSR looks up `/console/assets/app.js` as `assets/app.js`
inside the console build. Its SSR entry sees the full public URL, such as
`https://example.com/console/login`. Install a more specific handler on the
same mux for shared API routes.

### Single-route adapter (`pbssr.Handler`)

Mount SSR on one prefix alongside existing `net/http` handlers:

```go
mux.Handle("/pages/", pbssr.Handler(renderer, pbssr.HandlerOptions{
	Origin:        "https://example.com",
	Cache:         cache,
	Stream:        false, // set true to stream ReadableStream chunks incrementally (bypasses Cache)
	FallbackOn5xx: true,  // set true to invoke OnError and Fallback on buffered 5xx responses
	Options: func(req *http.Request) (pbssr.FetchOptions, error) {
		return pbssr.FetchOptions{Context: map[string]any{"template": tpl}}, nil
	},
	OnError: func(req *http.Request, err error) {
		log.Printf("SSR %s: %v", req.URL.Path, err)
	},
}))
```

Set `FallbackOn5xx: true` in buffered mode when you want buffered 5xx SSR responses to route through `OnError` and `Fallback` instead of passing through directly. `FallbackOn5xx` is a boolean (default false) in `HandlerOptions`, `SiteConfig`, and `pocketbase.HandlerOptions`; it never triggers fallback for 2xx JSON, text, or XML SSR responses.

## Caching and singleflight

Wrap any `*pbssr.Renderer` in `pbssr.ResponseCache` for bounded LRU/TTL caching, singleflight coalescing of concurrent misses, and background stale-while-revalidate refreshes:

```go
cache := pbssr.NewResponseCache(renderer, pbssr.CacheConfig{
	TTL:                  30 * time.Second,
	StaleWhileRevalidate: 2 * time.Minute,
	MaxEntries:           1000,
	MaxBytes:             64 << 20,
})
defer cache.Close()

opts := pbssr.FetchOptions{Policy: pbssr.RenderPolicy{Visibility: pbssr.Public}} // Only for a host-classified public route.
res, status, err := cache.FetchWithStatus(req, opts) // HIT, STALE, MISS, COALESCED, BYPASS
```

Each Site owns a separate cache. Use a separate cache per renderer and site when composing handlers yourself.

1. PBSSR prepares the immutable input snapshot (cloned headers and bounded once-per-execution JSON `Context`), then checks request privacy and host response headers before lookup. Invalid context fails closed before lookup/rendering. Only buffered public GET and HEAD requests qualify. Explicit `RequestHeaders`, `SubrequestHeaders`, a per-request handler, or `Policy.Cache: CachePolicyBypass` skip the cache. `Policy.Isolation` controls VM reuse on a miss independently: `IsolationFresh` with `Public` and `CachePolicyAuto` remains cache eligible, while a cache hit does not acquire a VM or construct an app instance. Classify public context separately and choose a partition that distinguishes every public data variant.
2. The key includes method, resolved canonical origin, path and query, partition and all Accept-Encoding values; entries, in-flight calls and refreshes are also scoped to the validated runtime publication revision. `KeyFunc` receives the normalized origin in `opts.Origin`, a defensive `json.RawMessage` snapshot in `opts.Context`, and can add a variant or veto caching by returning false or an empty key. Treat callback inputs as read-only; mutating them cannot affect the render or SWR snapshot. Use `cache.Key(req, opts)` with prepared options for exact invalidation. It uses the renderer's proxy policy. The standalone `DefaultCacheKey` uses the supplied origin or the local default. URL prefix invalidation covers encoding and custom variants. The miss render and permitted SWR refresh use the same snapshot as the key/privacy decision, so later caller-map mutations cannot race with background work.
3. Only 200, 301 and 308 can be shared. Set `StatusCodes: []int{http.StatusOK}` to restrict this to 200. A nil slice keeps the defaults and an empty slice denies all statuses. PBSSR rejects cookies, restrictive or unknown cache directives, Pragma and unsupported Vary fields. Cookie and Authorization are always absent on eligible requests. Accept-Encoding is keyed.
4. Responses larger than a quarter of `MaxBytes` skip storage. The optional `CacheableResponse` predicate can veto remaining candidates. Only a stored response reaches coalesced callers. Otherwise each waiter renders independently in a fresh VM and reports BYPASS. The initiating caller can still receive its own response.

The cache checks the bundle before lookup, including fresh and stale hits. Fixed and byte-backed bundles need only a revision read after publication. Explicit dev reload compares entry bytes; replace complete files on disk. A failed check returns an error and leaves the last validated revision active.

Each revision has its own cache entries, misses and refreshes. On observing a replacement or runtime close, the cache drops the previous entries and detaches outstanding work. A render spanning a revision change can finish for its initiator alone. Exact keys and prefixes stay valid across revisions.

`MaxInFlight` defaults to 64 cache-owned miss and refresh goroutines. At capacity new misses render synchronously without caching and stale hits skip refresh. Use the renderer's `MaxConcurrent` to bound active VM execution. The cache uses the prepared execution's immutable input snapshot (headers cloned, `Context` serialized once to bounded JSON) for key selection, misses and background refreshes; a stale response can be returned before a refresh completes and later caller-map mutations cannot race with the refresh. Invalidate or purge on backend data changes. See [compatibility](COMPATIBILITY.md#pooling-caching-and-resource-limits) for refresh and reload behavior and [ownership layers](#request-scoped-inputs-ownership-layers-and-stream-lifetime) for the six lifetimes.

## PocketBase integration

The `pbssr/pocketbase` sub-module integrates `pbssr` without adding PocketBase to core `pbssr`.

PocketBase's default PBSSR SSR and email loggers record severity and generic
messages in production. They omit JS arguments and raw SSR errors. In
development mode the adapter keeps those details for local debugging. Custom
loggers and error callbacks receive the original data and are the host's
responsibility. PocketBase and reverse proxy access logs have their own URL and
header policies. Configure those separately for applications with private route
or query values.

### Managed hosting (`RegisterSite`)

```go
pbadapter.RegisterSite(app, pbadapter.SiteConfig{
	PublicDir:             "./web/dist", // or PublicFS: embeddedDist
	Cache:                 &pbssr.CacheConfig{TTL: 30 * time.Second, StaleWhileRevalidate: 2 * time.Minute},
	InvalidateCollections: []string{"routes", "media"},
	OnReady: func(site *pbadapter.Site) {
		// Inspect site.Renderer().Stats() or retain site for manual site.Cache().Purge()
	},
})
```

`RegisterSite` adapts the core [page and mount behavior](#page-handlers-and-frontend-mounts)
to PocketBase's router and request events. It mounts at `/` by default. It reads the build manifest, serves
assets from `dist/client/`, and keeps the server bundle private. It reloads disk
builds in development, uses a fixed bundle in production or with `PublicFS`,
and shuts down the Site (draining cached work, dev generation renderers, and the renderer with a bounded context) on `app.OnTerminate()`. `Site.Close()` and `Site.Shutdown(ctx)` are available directly too; `Renderer()`, `Cache()`, and `StaticFS()` return borrowed references and closing the Site closes only a Site-owned disk static root, never a host-borrowed `PublicFS`.

The catch-all handles `GET` and `HEAD` pages by default. Set `AllowMethods` to add
another method to the catch-all. Explicit routes use the method you register
with PocketBase. The default page handler takes its origin from PocketBase's
Application URL unless you supply one, and uses a fresh VM for authenticated
requests. Like `pbssr.NewSite`, `RegisterSite` defaults `Renderer.Runtime.AcquireTimeout`
to `2s` so short bursts queue briefly; set `Renderer.Runtime.AcquireTimeout: runtime.FailFast` (`-1`)
to fail immediately with HTTP `503` and `Retry-After: 1` unless a fallback or
host-set `Retry-After` handles it; other negative values fail validation. JS warnings and errors go to `app.Logger()`. Grant explicit API routes through `SiteConfig.Renderer.Fetch.AllowFetch` for in-process requests through the PocketBase router.

Register API routes before `RegisterSite`. If an existing route already owns
the root `GET` or methodless catch-all, PBSSR logs a warning and skips the root
site. A conflicting catch-all at a configured prefix returns a startup error.

### Handle a page route in Go

Use `SiteConfig.Routes` for pages that need Go-side decisions before rendering.
Register the route with PocketBase and wrap the callback in `site.Handle`.
The callback can return a redirect or call `site.ServeShell`. To render the
frontend, return `render(opts)` with the request's `pbssr.FetchOptions`.

```go
package main

import (
	"github.com/nedpals/playground/pbssr"
	pbadapter "github.com/nedpals/playground/pbssr/pocketbase"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tools/router"
)

func registerLogin(routes *router.RouterGroup[*core.RequestEvent], site *pbadapter.Site) {
	routes.GET("/login", site.Handle(func(re *core.RequestEvent, render pbadapter.RenderPage) error {
		return render(pbssr.FetchOptions{Policy: pbssr.RenderPolicy{Visibility: pbssr.Private}})
	}))
}
```

`Site.Handle` rejects private paths and recursive SSR subrequests before
calling your callback. `render(opts)` uses the same `ServePage` path as the
catch-all. The site supplies `context.template` and forwards the incoming
`Content-Type` for body-bearing methods. `IsolationFresh` (the zero value) renders on a
single-use VM on a cache miss even when a public response is eligible for caching;
set `Policy.Cache: pbssr.CachePolicyBypass` to skip the shared cache entirely. Use
`Handler.Options` to set `Policy.Visibility: pbssr.Public` on eligible catch-all pages.

Use `SiteConfig.Page` for policy shared by the site's catch-all pages. For
policy that should run on both explicit routes and the catch-all, bind
PocketBase middleware to the site group inside `Routes`.

In buffered mode, the site falls back on pre-commit render errors and, when
`Handler.FallbackOn5xx: true` is explicitly enabled, on buffered 5xx responses
(or render failures). Intentional 2xx JSON, text, or XML responses pass
through. Set `Handler.Fallback` to supply your own fallback. By default the site
tries the SPA shell with status 200 and `Cache-Control: no-store`. With
`Handler.Stream` enabled, the site bypasses the response cache and can fall
back when rendering fails before headers are sent. Once the stream commits,
a failure is reported through `Handler.OnError` if configured.

### Mount more than one frontend

Call `RegisterSite` once per build. Use `MountPath` for a frontend that lives
under a prefix. The following registrations use the `registerLogin` callback
from the previous example.

```go
pbadapter.RegisterSite(app, pbadapter.SiteConfig{
	PublicDir: "./main/dist",
	Routes:    registerLogin,
})
pbadapter.RegisterSite(app, pbadapter.SiteConfig{
	MountPath: "/console",
	PublicDir: "./console/dist",
	Routes:    registerLogin,
})
```

| Public URL | Handling |
| --- | --- |
| `/login` | Main site's `/login` handler and SSR bundle |
| `/console/login` | Console site's `/login` handler and SSR bundle |
| `/console/assets/app.js` | Console build's `assets/app.js` |
| `/api/collections/...` | Shared PocketBase API |

Build the console app with Vite's `base: '/console/'` and configure its
frontend router for that base path. The SSR entry receives the public path
`/console/login` in `request.url`. Go route patterns are relative to their
site, so both registrations above can use `/login`. The sites use separate
renderers, caches, assets, and fallback shells.

PocketBase owns the `/api` and `/_` prefixes. With `AllowMissingBuild`, a
missing build directory at a configured prefix returns 404 under that prefix.
A missing root build directory skips root site registration.

### Page fallback

By default, Site preserves the status, headers, and body of an SSR response
in net/http and PocketBase. Render failures produce the adapter's HTTP error.
An error from the page `Options` callback goes to the adapter's error handler.
PocketBase preserves the status of a returned `router.ApiError`. Authorize pages
in host middleware or in the page handler before rendering.

Configure `Fallback` in `pbssr.SiteConfig` or `pocketbase.SiteConfig.Handler` to
handle pre-commit render failures. To serve the built `index.html` automatically
on GET and HEAD when rendering fails, set `FallbackToShell: true` in the Site
config. A configured callback takes precedence over the built-in shell. The
built-in shell uses HTTP 200 and `Cache-Control: no-store` (or the host's more
restrictive policy). In development it adds `X-PBSSR-Fallback: 1`.

In buffered mode, separately enable `FallbackOn5xx: true` (boolean, default false) in `pbssr.SiteConfig` or `pocketbase.SiteConfig.Handler` to consider ONLY buffered SSR responses with `StatusCode >= 500`. Intentional 2xx JSON, text, or XML SSR responses now pass through unchanged (behavior change from earlier pre-release builds that also fell back on non-HTML 2xx responses). The callback receives a `*pbssr.PageStatusError` for 5xx responses. If no replacement is configured or the built-in shell is unavailable, Site forwards the original response. Redirects, client errors, 2xx responses, and bodyless statuses keep their statuses. Options errors, authorization denials, disallowed methods, private/artifact paths, and client cancellations never invoke fallback. Streaming sends the SSR status directly. After any response commits, adapters report subsequent errors without writing a fallback.

Call `site.ServeShell` directly on deliberate SPA routes and supply the
desired status. The static `/index.html` route remains available for PWA precaching.

### Set response headers

A frontend can set headers on the `Response` its Fetch entry returns. With
`createRequestHandler`, set the `headers` field on the page or stream object.
For example, an SSR entry can send a robot directive with its HTML.

```ts
export default function fetch() {
  return new Response('<!doctype html><title>Preview</title><main>Preview</main>', {
    headers: {
      'Content-Type': 'text/html; charset=utf-8',
      'X-Robots-Tag': 'noindex',
    },
  });
}
```

Set host headers on the `http.ResponseWriter` or `re.Response.Header()` before
rendering. The net/http and PocketBase adapters apply the same rules to
buffered responses and streams.

| Header | Result |
| --- | --- |
| Browser security and access-control headers | A host value takes precedence when present, including CSP, HSTS, frame restrictions, referrer policy, permissions policy, and cross-origin policies. |
| `Cache-Control` | Private renders use `private, no-store`. When host and frontend directives disagree, PBSSR keeps the tighter freshness bound for simple public policies and uses a non-storable policy for conflicts it cannot safely combine. |
| `Vary` | PBSSR merges field names case-insensitively. A wildcard takes precedence over the field names. |
| `Set-Cookie` | PBSSR keeps distinct values on separate lines, with host values first. |
| Connection and trailer fields | The Go host controls hop-by-hop headers, fields named by `Connection`, and trailers. PBSSR discards frontend values for these fields. |
| `Content-Length` | PBSSR derives the length for buffered bodies, including a known fixed-size HEAD representation. Streams use Go's framing. HEAD, 204, 205, and 304 write no body. |
| Other headers | Valid frontend values replace existing values for the same field. |

PBSSR discards frontend fields with invalid names or values. When composing a
custom buffered adapter, pass the result from `Fetch` to
`pbssr.WritePageResponse(w, req, res)` and close the body in the caller.
Adapters report failures after commitment through their error handling.
Middleware that commits before calling a renderer can expose `Written() bool`
on its writer so PBSSR can detect that prior commitment.

The outgoing `Cache-Control` header controls HTTP caching. To skip PBSSR's
in-memory response cache for a request, set `Policy.Cache: pbssr.CachePolicyBypass` in its render
options.

### Low-level PocketBase adapters

- `pocketbase.NewRouterHandler(app, e)`: lazily builds `e.Router.BuildMux()` once for zero-TCP in-process subrequests.
- `pocketbase.Handler(renderer, opts)`: route handler accepting `Origin`, `Options func(*core.RequestEvent) (pbssr.FetchOptions, error)`, `Cache`, `Stream`, `OnError`, `Fallback`, and `FallbackOn5xx`.
- `pocketbase.BindJSVM(app)`: `Runtime.OnInitVM` hook attaching `$app` and PocketBase's `jsvm` bindings (`BindCore`, `BindDbx`, `BindSecurity`, `BindApis`, `FieldMapper`) directly inside SSR VMs.
- `pocketbase.RegisterJSVM(vm, renderer)`: exposes `$ssr.fetch(e, opts)`, `$ssr.isSubrequest(e)`, and `$ssr.stats()` inside `pb_hooks/*.pb.js`.

## JavaScript and Vite integration

One npm package (`pbssr`) exposes isolated subpaths (`pbssr/server`, `pbssr/client`, `pbssr/react`, `pbssr/react-server`, `pbssr/vite`, `pbssr/email`, and `pbssr/node-stream-stub`). React, React Email, and Vite are optional peer dependencies loaded only through their subpaths.

### `pbssr/vite`

`pbssr` is one explicit target-based plugin factory. `pbssr()` and `pbssr({})` default unambiguously to `{ ssr: true }`. Once you pass any target key, omitted targets are disabled; nothing is auto-detected from `index.html` or plugin names, and zero enabled targets (for example `{ ssr: false }`) is rejected. All seven non-empty combinations are supported: `ssr`, `email`, `library`, `ssr+email`, `ssr+library`, `email+library`, and `ssr+email+library`. Email-only and library-only builds require neither `index.html` nor a browser client build, and generic library builds never pull in React/provider dependencies.

```ts
import { defineConfig } from 'vite';
import { nodeStreamStubs, pbssr } from 'pbssr/vite';

export default defineConfig({
  plugins: [
    pbssr({
      defaults: {
        sourcemap: true,                       // target overrides replace this value
        // nativeModules and clientStubs are authority-bearing and must be per-target;
        // requires from defaults is replaced (never merged) by a target override.
      },
      ssr: {
        entry: 'src/entry-server.tsx',         // probes src/entry-server.{tsx,ts,jsx,js}
        outFile: 'server/ssr/entry-server.cjs',
        globalName: '__PB_SSR__',
        target: 'es2020',
        conditions: ['worker', 'browser', 'module', 'import', 'default'],
        // Optional independent SSR plugin factory (avoids sharing mutable state with client plugins)
        // plugins: () => [react()],
        clientOnlyPackages: ['mapbox-gl'],
        clientStubs: {
          ...nodeStreamStubs(),
          'browser-sdk': { exports: ['init'], reason: 'Call only inside client effects.' },
        },
        // polyfills: { 'node:events': 'events' },
        // nativeModules: { 'app:kv': { exports: ['get', 'has'], devShimPath: './src/dev-kv.ts' } },
        requires: ['web.fetch', 'web.streams.readable'],
        enforceBoundaries: true,
      },
      email: true,                             // probes src/entry-email.{tsx,ts,jsx,js}
      // email: { preview: '/__emails', requires: ['web.url'], sourcemap: false },
      library: { entry: 'src/entry-library.ts', globalName: '__PB_MY_LIB__' }, // needs explicit entry or src/entry-library.*
      dev: {
        mode: 'node',                          // 'node' fast default or 'native' Goja watch/rebuild
        context: (req) => ({ requestId: req.headers['x-request-id'] }),
      },
      enableInTest: false,
    }),
  ],
});
```

Per-target output defaults are `server/ssr/entry-server.cjs` (`__PB_SSR__`), `server/email/entry-email.cjs` (`__PB_EMAIL__`), and `server/library/entry-library.cjs` (`__PB_LIBRARY__`). Each target writes its own `server/<target>/pbssr-manifest.json`. Before build, the plugin validates unique per-target paths, globals, manifests/descriptors, target directories, and generation directories, rejecting traversal (`..`), cross-target collisions, and `clientDir` overlap. `defaults` intentionally omits `nativeModules` and `clientStubs`; declaring either in `defaults` is rejected rather than silently propagated. Target overrides replace authority-bearing `nativeModules`, `clientStubs`, and `requires` values instead of merging with defaults. The `global` alias for `globalName` has been removed.

All flattened pre-release top-level build options (such as `entry`, `outFile`, `globalName`, `clientOnlyPackages`, `clientStubs`, `polyfills`, `nativeModules`, `requires`, `sourcemap`, `enforceBoundaries`, and `fresh`) have been removed. Configure them under the relevant target (`ssr`, `email`, or `library`), or in `defaults` where allowed; passing a removed top-level key fails fast with an actionable configuration error.

- **Fail-fast stubs vs compatible polyfills:** `clientOnlyPackages` and object entries in `clientStubs` (`{ exports?, reason? }`) generate fail-fast stubs that throw `PBSSR_CLIENT_STUB_CALLED` if accessed, called, or constructed at runtime rather than returning silent empty no-ops. For dependencies that transitively import `node:stream` from a barrel without executing Node streams under `browser`/`worker` conditions, spread `nodeStreamStubs()` (or alias `node:stream` to `pbssr/node-stream-stub` in other bundlers); every stubbed API throws `PBSSR_NODE_STREAM_UNSUPPORTED` if called. When a module must actually execute at runtime in Goja, configure a real implementation via `polyfills` (for example aliasing `node:stream` to upstream `readable-stream`) instead of a stub.
- **Named native imports (`nativeModules`):** Bridges declared specifiers (such as `'app:kv'`) to `globalThis.require(id)` in Goja builds (paired with `nodejs.New(nodejs.Options{ NativeModules: ... })`) and verifies every declared export during bundle initialization. In fast Node dev mode (`dev.mode: 'node'`), supply `devShim` or `devShimPath`; native modules without a dev shim fail explicitly with `PBSSR_NATIVE_MODULE_UNAVAILABLE` rather than emitting an empty stub. Importing native modules or `app:*` specifiers in browser code is rejected when `enforceBoundaries: true`.
- **`.server.*` / `.client.*` import boundaries:** with `enforceBoundaries: true` (default; set per target to opt out), the static guard rejects `.server.*` modules entering the browser client graph and `.client.*` modules entering server/email/library graphs, including transitive imports and statically analyzable dynamic imports. Errors include the full import chain. This is a build-time static check for those filename conventions and known server/native/Node boundaries, not a runtime sandbox for arbitrary JavaScript.
- **Authority replacement:** when `defaults` and a target both set `requires`, `clientStubs`, or `nativeModules`, the target value replaces the defaults value completely. `defaults.nativeModules` and `defaults.clientStubs` are rejected at configuration time.

During `vite build`, all enabled targets are staged first. For SSR builds, Vite emits browser client assets to `dist/client/`; client output is additive by default (`emptyOutDir: false`) so old hashed assets remain available to old HTML during rolling deploys. Each enabled target is validated (non-empty bundle, valid v3 source map, valid v2 host manifest) and moved as a complete immutable directory into `dist/server/<target>/.pbssr-generations/<id>/` containing the bundle, private external source map (`sourcemap: false` opts out; never emitted into `clientDir`), a manifest snapshot, and the template copy only when `kind` is `"ssr"`. Publication commits each target by atomically replacing its regular manifest (`server/<target>/pbssr-manifest.json`) with `version: 2`, `kind`, `entry`, `global`, optional `requires`, and `generation` revision paths; stable copies (`server/<target>/entry-*.cjs`, its `.map`, and the client template when applicable) are replaced atomically afterward. Stable bundle copies reference their generation source map and the stable map shares the immutable generation file via hardlink where supported. The happy path uses metadata-only hardlink backups for rollback and does not read old bundles or maps.

The deployment [artifact ABI compatibility table](docs/deployment.md#target-layout-and-artifact-abi) records schema version 2 compatibility, target manifest/reader pairing, immutable generation pointer swap semantics, and old hashed client asset retention needed for rollout and rollback.

If validation or a manifest commit fails, the previous manifest and generation remain active and the failed staging/generation directory is removed; if a stable copy update fails, metadata-only backups restore the previous manifest and stable bytes. A failed client build or failed secondary target build exits non-zero, publishes no target from that build, and cleans staging directories so last-good generations stay intact. Re-publishing identical target output reuses the active generation, so rebuilding only email never advances the SSR generation or invalidates the SSR response cache. Staging directories left behind by an interrupted process are cleaned up opportunistically once they are over a day old. Because `dist/server/` sits outside `dist/client/`, PWA and Workbox plugins never see private server files.

During `vite dev`:

- **Fast Node dev mode (`dev: { mode: 'node' }`, default):** intercepts HTML navigations, runs `server.transformIndexHtml` and `server.ssrLoadModule`, merges `dev.context(req)` with `{ template }`, resolves root-relative `fetch('/api/...')` calls against the dev server origin (through Vite's `server.proxy`) with same-origin cookies, and falls back to the SPA shell on errors.
- **Native Goja dev mode (`dev: { mode: 'native' }`):** disables Node SSR middleware completely (no silent fallback to Node SSR). Vite serves client assets and HMR while watching source files and running the same production Goja CJS bundling pipeline and publisher used by `vite build`: the dev-transformed template, bundle, `.map`, and manifest are written into a complete immutable generation under `dev.outDir` (default `dist/`) as `server/ssr/...`, and the regular `server/ssr/pbssr-manifest.json` is atomically replaced as the commit point. Failed rebuilds report diagnostics, keep the last valid generation and manifest active, and remove failed candidates; native mode never silently switches to Node SSR. Go hosts using `SiteConfig{ Dev: true }` pin a manifest generation per request (template and renderer entry from the same revision), while `runtime.BundleFile(...).WithDevReload()` and the stable copies remain available for direct consumers. Old immutable generations are retained for pinned/in-flight readers and are not garbage-collected automatically.
- **Email preview server:** when the email target is enabled, `vite dev` serves a template gallery at `/__emails` (or the configured `email.preview` base, `false` disables it). It runs in Node via Vite `ssrLoadModule` and serves `/` redirects only when SSR is disabled; the SSR dev middleware never hijacks `/__emails`. Libraries need no preview server.

### General-purpose library target

To compile a pure TypeScript/JavaScript library for Goja without HTML, client assets, or an HTTP/SSR handler, enable the explicit `library` target:

```ts
import { defineConfig } from 'vite';
import { pbssr } from 'pbssr/vite';

export default defineConfig({
  plugins: [
    pbssr({
      library: {
        entry: 'src/entry-library.ts',          // or default probe src/entry-library.{tsx,ts,jsx,js}
        globalName: '__PB_MY_LIB__',            // default __PB_LIBRARY__
        requires: ['web.url', 'web.encoding'],
        // Optional nativeModules, polyfills, clientStubs, sourcemap (default true)
      },
    }),
  ],
});
```

The library target reuses the same ES2020 Goja IIFE builder, emits `dist/server/library/entry-library.cjs` + private external `.map` + a `"kind": "library"` `dist/server/library/pbssr-manifest.json` (no `template` or `clientDir`), and executes directly from Go via `runtime.New` + `runtime.Call[T]` (and validates via `pbssr-check -dir ./dist -target library`). Library-only and email-only builds do not require an `index.html` or create a client build.

### Vite dev (Node) vs production (Goja)

Because fast `vite dev` (`dev.mode: 'node'`) runs your server entry in Node while production runs the compiled bundle in Goja, code that passes in fast dev can still fail in production. Switch to `dev: { mode: 'native' }` for production-equivalent Goja development, or keep these fast-mode differences in mind:

| Dimension | Vite dev (Node) | Production (Goja) |
| --- | --- | --- |
| JS engine | V8 with JIT compilation | Pure-Go ECMAScript interpreter (no JIT) |
| Syntax target | Native Node ESM (ES2022+) | Compiled ES2020 IIFE bundle |
| Node built-ins | Full Node standard library | Disabled by default; `Buffer`, `util`, and `url` require `pbssr/nodejs` |
| Timers | Real wall-clock `setTimeout` and `setInterval` on a persistent event loop | Execution-scoped `setTimeout`/`setInterval` with positive delays and clamping inside the render/stream execution; budgets (`MaxPendingTimers`, `MaxTimerTicks`), timeout, cancellation, and run end clear pending timers; no persistent event loop or Node `ref`/`unref` handles |
| `Intl` / CLDR | Full ICU data from Node | Go-backed `Intl` with common locales and English month/weekday fallback |
| `fetch` routing | Resolves root-relative URLs to Vite `server.proxy` over loopback | Explicit route and handler for in-process Fetch. Outbound Fetch requires a destination grant and the built-in transport checks IP addresses when it connects |
| Error behavior | Logs error and falls back to the SPA shell | HTTP errors by default, with `OnError` and opt-in page fallback |

Run `pbssr-check` against `dist/` before deploying to verify the compiled ES2020 bundle in real Goja rather than relying on `vite dev` alone. See [Checking bundles and deploying](#checking-bundles-and-deploying).

### `pbssr/server`

- `createRequestHandler(render, options?)`: wraps a function returning a `Response`, a `DocumentPage` (`{ html, headHtml?, bootstrap?, status?, headers?, nonce? }`), or a `StreamDocumentPage` (`{ stream, headHtml?, bootstrap?, status?, headers?, nonce? }`). Raw `Response` objects pass through untouched; a per-page `nonce` overrides the handler-level nonce for that request's bootstrap script.
- `renderDocument(template, page, options?)`: assembles HTML into `<div id="root"></div>` or Vite's `<!--ssr-outlet-->` and serializes `bootstrap` for the `<script id="__PB_SSR_DATA__" type="application/json">` context via `createBootstrapScript`. When `index.html` has no head marker and `headHtml` is non-empty, `headHtml` is injected right before `</head>`. You can also wrap static fallback tags in `<!--pbssr-head-->...<!--/pbssr-head-->` in `index.html` so SPA and offline shells ship default metadata while SSR replaces the entire block with route-specific tags.
- `renderHeadOnlyDocument(template, page?, options?)`, `renderShellDocument(template, page?, options?)`, `renderDocumentMode(template, input, options?)`, and `createHtmlResponse(html, options?)`: small framework-neutral helpers for `full`, `head-only`, and `shell` render modes while keeping route matching, metadata computation, branding, and privacy policies application-owned. `head-only` and `shell` never emit body HTML or bootstrap payloads; `shell` preserves template assets and fallback branding/head unless `headHtml` is explicitly provided.
- `renderDocumentStream(template, page, options?)`: splits `template` around the root/outlet, flushes the `<head>` and Vite CSS/JS prefix immediately, pipes chunks from `page.stream` with backpressure and cancellation propagation, then appends closing tags and the serialized bootstrap script.
- `extractHoistedHeadTags(rawHtml)`, `extractTemplateAssets(template)`, `createBootstrapScript(value, options?)`, `serializeBootstrap(value)`, `escapeHtml(value)`.
- `extractTemplateAssets(template)` parses Vite's built or dev-transformed `context.template` HTML into `{ scripts, stylesheets, modulePreloads, inlineScripts, headAssets, bodyAssets }` (preserving order and safe attributes such as `crossorigin`, `integrity`, `media`, `defer`, `async`, `nomodule`, and `nonce`), letting full-document renderers inject Vite's hashed client assets without a custom manifest parser. Inline script text retains its original whitespace and comment-like text when extracted for full-document rendering.

### `pbssr/react-server`

- `DocumentHeadAssets` and `DocumentBodyAssets` (also exported from `pbssr/react` for shared full-document layouts): render extracted `TemplateAssets` `<link>` and `<script>` tags in template order with allowlisted attributes, Vite dev inline preambles, and optional per-request CSP `nonce`, without duplicating asset insertion.
- `defineReactServer(options)` (`pbssr/react-server`): symmetric React server entry point returning a `RequestHandler<Context>`. `load(request, context)` may return loaded data or a raw `Response` (redirect/404/503) that short-circuits rendering. `render(data, request, context)` returns the React tree. `bootstrap(data, request, context)` is explicit opt-in projection: when omitted (or when it returns `undefined`) no `<script id="__PB_SSR_DATA__">` payload is emitted and `load`/`context` values never leak into HTML. `response(data, request, context)` returns optional `{ status, headers, headHtml, nonce }`; `stream: true` uses `renderReactPageStream`, otherwise buffered `renderReactPage`. Bootstrap JSON uses the shared XSS-safe serializer and supports per-request CSP `nonce`.
- `renderReactPage(app, options?)`: runs `renderToString` and extracts React 19's hoisted `<title>`, `<meta>`, and `<link>` elements into `headHtml` (marked with `data-pbssr-head`). Retained as a lower-level primitive.
- `renderReactPageStream(app, options?)`: runs `renderToReadableStream` and returns a `StreamDocumentPage` so React 19 `<Suspense>` streams directly into Vite's `index.html` via `createRequestHandler`. Retained as a lower-level primitive.
- `renderReactStream(app, options?)`: runs `renderToReadableStream` and returns a raw streaming `Response` for full-document `<html>` React trees.

```tsx
// Canonical fragment React server entry: explicit load/render/bootstrap.
import { defineReactServer } from 'pbssr/react-server';
import { App, type Post } from './App';

export default defineReactServer<unknown, Post[], Post[]>({
  load: async () => (await fetch('/api/posts')).json() as Promise<Post[]>,
  render: (posts) => <App posts={posts} />,
  bootstrap: (posts) => posts,
});
```

```tsx
// Streaming React 19 <Suspense> into Vite's index.html (lower-level primitive).
import { createRequestHandler } from 'pbssr/server';
import { renderReactPageStream } from 'pbssr/react-server';
import { App } from './App';

export default createRequestHandler(async () => ({
  ...(await renderReactPageStream(<App />)),
  headHtml: '<title data-pbssr-head>Streaming App</title>',
}));
```

### `pbssr/client` and `pbssr/react`

- `DocumentHeadAssets` and `DocumentBodyAssets` (`pbssr/react` and `pbssr/react-server`): composable React components for full-document layouts (`<html><head>...</head><body>...</body></html>`) that emit `TemplateAssets` stylesheets, modulepreloads, inline Vite dev scripts, and entry scripts in order with safe attribute allowlisting and optional CSP `nonce`.
- `mountReact(app, options?)` (`pbssr/react`): fragment-app client entry paired with `defineReactServer`. Accepts a static `ReactNode` or a `(bootstrap) => ReactNode` factory, checks `hasRenderedMarkup(root)` (ignoring unreplaced `<!--ssr-outlet-->` comments and whitespace), parses and validates `__PB_SSR_DATA__` (calling `onBootstrapError` or `console.warn` when rejected in `auto` mode; explicit `null`, missing, or malformed JSON is rejected when `parse` returns `undefined`/throws), awaits `prepare(bootstrap)`, removes `[data-pbssr-head]` tags right before mount, and calls `hydrateRoot` or `createRoot`. Skips any wrapper component when `onMounted` is omitted. Raw `hydrateRoot`/`createRoot` remain escape hatches.
- `mountReactDocument(options)` (`pbssr/react`): full-document client entry for framework-owned `<html>` trees (TanStack Router, full-document React layouts, and offline shells). `shouldHydrate()` explicitly selects mode; `hydrate()` and `render()` return the respective whole-document trees; `wrap(children)` shares `StrictMode`/providers around both; `beforeHydrate`/`beforeRender` prepare async work before the root is created; `onMounted({ hydrated })` fires once after commit (including under StrictMode) while preserving `StrictMode` effect replay and `useId` stability. It never strips `[data-pbssr-head]`, Vite assets, CSP nonces, framework `<head>`/`<body>` tags, or serialized hydration payloads, and never treats an empty shell or `headOnly` response as hydrated unless `shouldHydrate()` says so.
- `mountDocument(options)` (`pbssr/client`): framework-agnostic version accepting `hydrate(root, bootstrap)` and `render(root)` callbacks for Vue, Preact, or custom renderers.

### Optional `reactAdapter` (`pbssr/vite`)

For simple fragment React apps that do not want to hand-write `entry-server.tsx` and `main.tsx`, `pbssr/vite` exports `reactAdapter(options)` implementing `PbSsrAdapter`:

```ts
import { pbssr, reactAdapter } from 'pbssr/vite';

export default {
  plugins: [
    pbssr({
      ssr: {
        adapter: reactAdapter({
          app: './src/App.tsx',
          load: './src/load.server.ts', // optional; never enters the browser bundle
        }),
      },
    }),
  ],
};
```

- **Thin composition:** `reactAdapter` generates virtual entries calling only `defineReactServer` (`pbssr/react-server`) and `mountReact` (`pbssr/react`), so ejecting is a direct copy of the equivalent entry files.
- **No implicit data exposure:** `load` returns `{ data?, bootstrap?, head?, response? }` (or a `Response` short-circuit). Only an explicitly returned `bootstrap` value is serialized into HTML.
- **Independent overrides & precedence:**
  - Server entry: explicit `ssr.entry` > on-disk `src/entry-server.*` > `adapter.serverEntry`.
  - Client entry: existing `<script type="module" src="...">` in `index.html` > explicit `ssr.clientEntry` > `adapter.clientEntry`.
  - `email` and `library` targets never load browser/React adapter code.
- **Deferred post-v0.1:** A `reveal` / eject CLI command (tracked for post-v0.1 alongside `#144`) and additional framework adapters (Svelte, Solid) are intentionally deferred so v0.1 stays focused on the core `PbSsrAdapter` contract and React fragment ergonomics.

## Selective SSR and PWA integration

Applications often mix rendering modes across routes while sharing one build and service worker:

- **Public SSR** can use `ResponseCache` for host-classified public `GET` and `HEAD` routes.
- **Authenticated SSR** uses private rendering. Set `Policy.Visibility: pbssr.Private` for application sessions PBSSR cannot identify from the request or PocketBase auth.
- **Metadata-only (`headOnly`) rendering:** private or interactive routes can pass a flag in `Context` (or handle the route in `entry-server.tsx`) to emit `<title>` and `<meta>` tags with an empty root shell, letting the client mount the full UI.
- **Client-only SPA shells:** Call `site.ServeShell` to serve the built document with `Cache-Control: no-store` on a deliberate SPA route.
- **Native HTML form actions:** add `"POST"` to `AllowMethods` so non-JS form submissions reach `entry-server.tsx` and return redirects or validation HTML.
- **Offline PWA navigation:** configure your service worker to use `NetworkOnly` for navigation requests with an offline fallback to precached `/index.html`. Never cache private SSR HTML in the service worker; `pbssr` serves `/index.html` with `Cache-Control: no-cache` and SSR fallbacks with `Cache-Control: no-store`.

## Deterministic hydration

React and other client hydrators compare the server-rendered DOM against the first client render. Keep these sources of drift aligned:

- **Clock skew and relative timestamps:** capture a single server `now` timestamp in `bootstrap` and pass it into relative-time formatters so SSR and the initial client pass compute the same strings.
- **Locale and `Intl` differences:** `pbssr` uses Go-backed `Intl` for common Gregorian/Latin formatting, but unsupported locales or specialized options can still differ from browsers. Pass the resolved locale and timezone explicitly and verify formatted output in a browser.
- **Auth session handoff (native per-request store pattern):** keep auth/offline state in Zustand but create store instances with a factory such as `createAuthStore(initialSession)`. The server entry creates a fresh store per request from sanitized fields only and provides it through React context; the client reuses one browser store instance, restores the sanitized handoff before `hydrateRoot`, and keeps no request state in module singletons. Browser storage, expiry timers, and legacy-session migration remain browser-only side effects after hydration.
- **Query cache freshness:** dehydrate query results into `bootstrap` and hydrate the query client inside `prepare` before `hydrateRoot` runs so the first client render sees the same data without triggering an immediate refetch mismatch.
- **Offline and browser storage restoration:** defer reading IndexedDB, `localStorage`, or offline queues until `onMounted` when hydrating, because those values do not exist on the server.
- **Module-level request state:** pooled VMs keep module-level variables across renders. Create stores, routers, and query clients inside `fetch()`, never at module scope.

## TanStack Router SSR (experimental)

The [TanStack Router recipe](TANSTACK.md) covers full-document rendering,
Query state, and empty-shell mounting. The
[standalone example](examples/tanstack-router/README.md) pins the tested package
versions and runs Goja and Chromium checks without Place App's dependencies.
It uses `@tanstack/react-router-ssr-query` for Query transport, provider wrapping,
and server query-cache cleanup.

Use TanStack's `createRequestHandler` and render handlers to return a native
`Response`, and hydrate the complete document with `RouterClient`. PBSSR supplies
Vite assets through `extractTemplateAssets(context.template)` (rendered via
`DocumentHeadAssets` and `DocumentBodyAssets` in full-document layouts) and hosts
the response, while `pbssr/vite` exports `nodeStreamStubs()` (and `pbssr/node-stream-stub`)
for dead `node:stream` barrel imports that fail fast if invoked at runtime. See [FRAMEWORK-CONTRACTS.md](FRAMEWORK-CONTRACTS.md)
for the earlier experiments and runtime limits.

## Checking bundles and deploying

Smoke-test any built `dist/` directory inside real Goja before shipping:

```sh
go run ./cmd/pbssr-check -dir /path/to/web/dist -url https://example.com/health -fixture ./fixtures.json
```

`-dir` reads a per-target manifest (`server/ssr/pbssr-manifest.json`, `server/email/pbssr-manifest.json`, or `server/library/pbssr-manifest.json`). Use `-target ssr|email|library` to select explicitly; without `-target`, a single target manifest is auto-detected and a co-hosted build prefers SSR. For SSR it resolves the manifest's effective generation entry and template paths (or stable paths when the manifest has no generation), loads the template into `context.template`, executes one or more `GET` requests in Goja (repeatable or comma-separated `-url`), and verifies HTTP 200 within 3 seconds (override with `-status`, `-timeout`, `-bundle`, or `-template`). Pass `-compile-only` to validate the manifest, initialize the bundle in Goja and check the callable SSR entry without rendering a route. For `"kind": "library"` and `"kind": "email"` targets, `pbssr-check -dir` (with or without `-compile-only` and `-target`) validates the manifest, per-target `requires`, and Goja initialization without requiring an HTML template or HTTP `fetch` export (and rejects `-url`). A manifest whose `kind` does not match the requested target or pointer path is rejected with a `manifest:` error.

`pbssr-check` reports:

- Render duration and response byte count on success (`PASS: Goja rendered HTTP 200 (... bytes, ...ms)`).
- Stage-labeled failures (`manifest:`, `bundle:`, `fixture:`, `render:`, `status:`) so CI logs pinpoint where a check failed, including capability requirement failures (`manifest:`) and source-mapped TS/JSX stack locations on JavaScript `bundle:`/`render:` failures (production HTTP responses still omit stacks and source excerpts).
- `[capability.partial]` notices on stderr when a manifest requires a partially supported capability, plus console `error` and `warn` messages forwarded to stderr as `[console.error]` and `[console.warn]`.
- Optional `-fixture <path>` JSON mapping of URL paths (exact request URI or path) to `{ "status", "headers", "body" }` responses for permitted in-process `GET` and `HEAD` subrequests (satisfying `web.fetch.inprocess`). The CLI denies outbound Fetch.

To ship a single static binary with zero runtime files on disk, embed `dist/` in Go:

```go
//go:embed all:web/dist
var embeddedDist embed.FS

distFS, _ := fs.Sub(embeddedDist, "web/dist")
pbadapter.RegisterSite(app, pbadapter.SiteConfig{
	PublicFS: distFS,
	Warmup:   2,
})
```

Compile with `CGO_ENABLED=0 go build -tags timetzdata .` so Go-backed `Intl` timezones work even in minimal Alpine or scratch containers.

## Contributing and license

See [CONTRIBUTING.md](CONTRIBUTING.md) for development setup and test guidelines. `pbssr` is released under the [MIT License](LICENSE).
