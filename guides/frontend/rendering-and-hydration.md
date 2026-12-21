# Document rendering, streaming, and hydration

The `@nedpals/pbssr` npm package exports framework-neutral server and client helpers (`@nedpals/pbssr/server`, `@nedpals/pbssr/client`) alongside optional React subpaths (`@nedpals/pbssr/react-server`, `@nedpals/pbssr/react`). React is an optional peer dependency, so Preact, Vue, Svelte, Solid, and plain JavaScript apps do not need React installed.

## Server document assembly (`@nedpals/pbssr/server`)

For fragment apps, use an `index.html` template containing `<div id="root"></div>` (or `<div id="root"><!--ssr-outlet--></div>`). Wrap static fallback head tags in `<!--pbssr-head-->...<!--/pbssr-head-->` so SSR replaces them cleanly; if no head marker is present and `headHtml` is non-empty, `renderDocument` inserts `headHtml` right before `</head>`.

```ts
import { extractHoistedHeadTags, renderDocument } from '@nedpals/pbssr/server';

export default {
  async fetch(request: Request, context: { template: string }) {
    const state = await loadRequestState(request);
    const { headHtml, bodyHtml } = extractHoistedHeadTags(renderApp(state));
    return renderDocument(context.template, {
      html: bodyHtml,
      headHtml,
      bootstrap: state,
      status: 200,
    });
  },
};
```

Exports in `@nedpals/pbssr/server`:

- **`createRequestHandler(render, options?)`:** Wraps a function returning a raw `Response`, a `DocumentPage` (`{ html, headHtml?, bootstrap?, status?, headers?, nonce? }`), or a `StreamDocumentPage` (`{ stream, headHtml?, bootstrap?, status?, headers?, nonce? }`). Raw `Response` objects pass through unchanged. A per-page `nonce` overrides any handler-level CSP nonce for that request's bootstrap script.
- **`renderDocument(template, page, options?)`:** Injects `html` into the root/outlet, replaces or inserts `headHtml`, and serializes `bootstrap` into `<script id="__PB_SSR_DATA__" type="application/json">` via `createBootstrapScript`. Rejects missing or duplicate roots/markers, escapes generated IDs for HTML attributes, and preserves literal `$` replacement sequences in content. `rootId`, `bootstrapId`, `outlet`, and `headMarker` are configurable.
- **`renderDocumentStream(template, page, options?)`:** Splits the template around the root/outlet, flushes `<head>` and Vite CSS/JS assets immediately, pipes chunks from `page.stream` (`ReadableStream<Uint8Array>`) with backpressure and cancellation propagation, then appends closing tags and the bootstrap script.
- **`renderHeadOnlyDocument`, `renderShellDocument`, `renderDocumentMode`, `createHtmlResponse`:** Framework-neutral helpers for `'full' | 'head-only' | 'shell'` modes. `head-only` and `shell` omit body HTML and bootstrap payloads; `shell` preserves template assets and fallback branding unless `headHtml` is supplied.
- **`extractHoistedHeadTags(rawHtml)`:** Extracts leading `<title>`, `<meta>`, and `<link>` elements and marks them with `data-pbssr-head` for client handoff.
- **`extractTemplateAssets(template)`:** Parses Vite's built or dev-transformed `context.template` HTML into `{ scripts, stylesheets, modulePreloads, inlineScripts, headAssets, bodyAssets }` with allowlisted attributes (`crossorigin`, `integrity`, `media`, `defer`, `async`, `nomodule`, `nonce`), preserving inline script whitespace for full-document renderers.
- **`createBootstrapScript(value, options?)`, `createRawBootstrapScript(rawJson, options?)`, `serializeBootstrap(value)`, `escapeHtml(value)`, `escapeRawBootstrapJson(rawJson)`:** Low-level escaping and JSON script-context serialization helpers.

Use `escapeRawBootstrapJson(rawJson)` when you already have JSON text from `JSON.stringify` and want to embed it in an `application/json` script without stringifying it again. It throws a `TypeError` for non-string input, returns clean ASCII unchanged, and escapes `<`, `>`, `&`, U+2028, and U+2029 with the same single-pass logic used by `serializeBootstrap`. `serializeBootstrap` calls it internally, so the script-context escaping rules live in one place.

### Reusing pre-serialized bootstrap JSON

Raw reuse is an explicit opt-in. Call `createRawBootstrapScript` or pass `rawBootstrap` on a document page only when the JSON text already encodes the exact browser-visible snapshot you selected. Otherwise serialize the snapshot with `serializeBootstrap` or `createBootstrapScript`.

The caller owns these checks:

- Select an explicit allowlist of browser-visible public fields. Raw upstream responses can contain private, internal, or unselected fields.
- Reuse raw text only when it came from that exact snapshot without pagination, filtering, projection, renaming, validation rewrites, normalization, or mutation.
- Confirm the parsed value has the same numeric and encoding semantics on the server and in the browser. Reserialize when integers exceed the safe range, keys are duplicated, number forms are non-canonical, or the environments parse JSON differently.
- Validate JSON and size before embedding. Script-context escaping does not validate content or enforce bounds.

```ts
import { createBootstrapScript, createRawBootstrapScript } from '@nedpals/pbssr/server';

const scriptOptions = { id: '__PB_SSR_DATA__', nonce };
const bootstrap = rawSnapshotJson !== undefined
  ? createRawBootstrapScript(rawSnapshotJson, scriptOptions)
  : createBootstrapScript(selectedSnapshot, scriptOptions);
```

A paginated or projected page produces a new snapshot, so `rawSnapshotJson` is undefined and `createBootstrapScript` serializes it. `renderDocument` and `renderDocumentStream` accept the same choice through `rawBootstrap`; a page cannot set both `bootstrap` and `rawBootstrap`. Both branches emit one `application/json` element with only the selected snapshot and apply the same ID and CSP nonce attribute escaping. Hydration parses the same snapshot on the server and in the browser, so test both branches with script-closing strings and Unicode data.

**Output ownership:** PBSSR escapes generated IDs and serializes bootstrap JSON for the `application/json` script context. Include only data the visitor is authorized to see. Your application owns `template`, `html`, `headHtml`, streamed HTML chunks, URL validation, sanitization of untrusted HTML, and CSP headers. Fallback metadata in `index.html` is static and must not contain credentials, private data, or hardcoded deployment origins.

## React server rendering (`@nedpals/pbssr/react-server`)

Keep React's server renderer out of browser bundles by importing server helpers from `@nedpals/pbssr/react-server`:

- **`defineReactServer(options)`:** Recommended entry for fragment React apps. `load(request, context)` returns loaded data or a raw `Response` (redirect, 404, 503) that short-circuits rendering. `render(data, request, context)` returns the React tree. `bootstrap(data, request, context)` is explicit opt-in projection; when omitted or returning `undefined`, no `__PB_SSR_DATA__` script is emitted. `response(data, request, context)` sets optional `{ status, headers, headHtml, nonce }`. Set `stream: true` to use `renderReactPageStream` instead of buffered `renderReactPage`.
- **`renderReactPage(app, options?)`:** Runs `renderToString` and extracts React 19's hoisted `<title>`, `<meta>`, and `<link>` tags into `headHtml` (marked with `data-pbssr-head`). React 18 does not hoist head tags; pass `headHtml` explicitly or return a full-document `Response`.
- **`renderReactPageStream(app, options?)`:** Runs `renderToReadableStream` and returns a `StreamDocumentPage` so React 19 `<Suspense>` streams directly into Vite's `index.html` through `createRequestHandler`.
- **`renderReactStream(app, options?)`:** Runs `renderToReadableStream` and returns a raw streaming `Response` for full-document `<html>` React trees.
- **`DocumentHeadAssets` and `DocumentBodyAssets`** (also exported from `@nedpals/pbssr/react`): Render `TemplateAssets` from `extractTemplateAssets(context.template)` in template order with optional CSP `nonce` inside full-document JSX layouts.

```tsx
// Streaming React 19 <Suspense> into Vite's index.html
import { createRequestHandler } from '@nedpals/pbssr/server';
import { renderReactPageStream } from '@nedpals/pbssr/react-server';
import { App } from './App';

export default createRequestHandler(async () => ({
  ...(await renderReactPageStream(<App />)),
  headHtml: '<title data-pbssr-head>Streaming App</title>',
}));
```

## Client mounting and hydration (`@nedpals/pbssr/react` and `@nedpals/pbssr/client`)

### Fragment React apps (`mountReact`)

```mermaid
flowchart TD
    Start["mountReact / mountDocument (mode: 'auto')"] --> Markup{"hasRenderedMarkup(root)?"}
    Markup -- "No (bare shell)" --> PrepClient["Await prepare(undefined)"]
    PrepClient -- "Resolves" --> StripClient["Remove [data-pbssr-head]"]
    StripClient --> ClientRoot["createRoot(root).render(...)"]

    Markup -- "Yes (SSR HTML present)" --> Parse{"Parse __PB_SSR_DATA__ (if parse provided)?"}
    Parse -- "Invalid / rejected" --> Warn["Call onBootstrapError / console.warn"]
    Warn --> PrepClient
    Parse -- "Valid (or no parse)" --> PrepHydrate["Await prepare(bootstrap)"]
    PrepHydrate -- "Rejects" --> Abort["Reject without mounting or removing head tags"]
    PrepHydrate -- "Resolves" --> StripHydrate["Remove [data-pbssr-head]"]
    StripHydrate --> HydrateRoot["hydrateRoot(root, ...)"]
```

```tsx
import { mountReact } from '@nedpals/pbssr/react';

await mountReact(
  (bootstrap) => <App initialState={bootstrap} />,
  {
    parse: parseAppBootstrap, // validate JSON; return undefined for unusable data
    prepare: async (state) => {
      if (state) restoreAppState(state);
      await router.load();
    },
    onMounted: ({ hydrated }) => startBackgroundWork({ hydrated }),
    reactOptions: { onRecoverableError: reportHydrationError },
  },
);
```

- Pass a `(bootstrap) => ReactNode` factory to receive parsed server state on hydration (or `undefined` on a client-only fallback). Stateless apps can pass a static `ReactNode` (`mountReact(<App />)`).
- `mountReact` checks `hasRenderedMarkup(root)` (ignoring unreplaced `<!--ssr-outlet-->` comments and whitespace), parses `__PB_SSR_DATA__`, awaits `prepare(bootstrap)`, removes `[data-pbssr-head]` tags immediately before mount, and calls `hydrateRoot` or `createRoot`.
- Default `mode: 'auto'` falls back to `createRoot` when markup or valid bootstrap state is missing. If server markup is present but bootstrap JSON is malformed or rejected by `parse`, `onBootstrapError(error, raw)` runs (or logs `console.warn` by default) so unexpected client-only fallbacks remain visible. Use `mode: 'hydrate'` to reject instead of falling back, or `mode: 'render'` to force client rendering.
- If `prepare` rejects, PBSSR rejects without mounting or removing server head tags.
- `onMounted` runs once after commit (including under `StrictMode`); it does not wait for unresolved `<Suspense>` boundaries. When `onMounted` is omitted, PBSSR skips its internal commit wrapper. React still owns hydration and reports mismatches through `reactOptions.onRecoverableError`.

### Full-document React apps (`mountReactDocument`)

For apps that own the entire `<html>` document (such as TanStack Router or custom full-document layouts), export a native `(request, context) => Response` handler on the server, inject Vite assets via `extractTemplateAssets` + `<DocumentHeadAssets />` / `<DocumentBodyAssets />`, and mount on the client with `mountReactDocument`:

- `shouldHydrate()` selects hydration versus fresh `createRoot(document)` explicitly (for example checking `window.$_TSR`).
- `hydrate()` and `render()` return their respective document trees; `wrap(children)` shares `StrictMode` and providers around both.
- `beforeHydrate` and `beforeRender` run async setup before creating the root; `onMounted({ hydrated })` runs once after commit.
- `mountReactDocument` never removes `[data-pbssr-head]`, Vite assets, CSP nonces, or framework hydration payloads, and never treats a bare shell or `head-only` response as hydrated unless `shouldHydrate()` returns `true`.
- Do not wrap a full-document `Response` in `renderDocument`, or Vite assets will be inserted twice.

### Other frameworks (`mountDocument`)

`mountDocument` from `@nedpals/pbssr/client` implements the same markup detection, bootstrap parsing, `prepare`, and head handoff for Preact, Vue, Svelte, Solid, or custom renderers. Supply `hydrate(root, state)` and `render(root)` callbacks using your framework's browser APIs; `mountDocument` returns whatever your callback returns.

## Selective SSR and PWA modes

Applications can mix rendering modes across routes while sharing one build and service worker:

- **Public SSR:** Host-classified public `GET`/`HEAD` routes can use `ResponseCache`.
- **Authenticated SSR:** Keep private routes on fresh VMs, exclude them from shared caching, and verify that the response carries `Cache-Control: private, no-store`.
- **Metadata-only (`head-only`) rendering:** Emit `<title>` and `<meta>` tags with an empty root and no bootstrap payload (via `renderHeadOnlyDocument` or a full-document branch) so private or interactive views share link previews while mounting their UI on the client.
- **Client-only SPA shells:** Call `site.ServeShell` on deliberate SPA routes to serve `index.html` with `Cache-Control: no-store`.
- **Native HTML form actions:** Add `"POST"` to `SiteConfig.AllowMethods` so form submissions without JS reach `entry-server` and return redirects or validation HTML.
- **Offline PWA navigation:** Use `NetworkOnly` for navigations in your service worker with an offline fallback to precached `/index.html`. Never cache private SSR HTML in a service worker. Because `@nedpals/pbssr/vite` places server files in `dist/server/` outside `dist/client/`, Workbox/PWA plugins do not see server artifacts.

## Deterministic hydration checklist

To avoid hydration mismatches between Goja SSR and the browser's first render:

- **Clock skew and relative times:** Capture a single server `now` timestamp in `bootstrap` and pass it into relative-time formatters during both SSR and the first client pass.
- **Locale and `Intl` formatting:** PBSSR uses Go-backed `Intl` for common locales, but specialized options or unsupported locales can differ from browser ICU. Pass explicit locale and timezone values and check rendered strings in a real browser.
- **Per-request stores (auth, query, router):** Never store request or user state in module-level singletons. Create fresh store/router/query instances per server request (for example via a factory provided through React context) and keep a single store instance in the browser. Hand off only sanitized browser-visible fields and restore them in `prepare` (or `beforeHydrate`) before `hydrateRoot`.
- **Browser-only storage:** Defer reading `localStorage`, IndexedDB, or offline queues until `onMounted` when hydrating, because those values are absent during SSR.

## Next steps

- [Vite plugin and build targets](vite.md) for `@nedpals/pbssr/vite` options, `reactAdapter`, stubs, and dev modes.
- [Add multi-page routing](routing.md) or [Use TanStack Router and Query](tanstack-router.md).
- [Test frontend code and built bundles](../testing/frontend-and-cli.md) for Vitest and browser verification.
