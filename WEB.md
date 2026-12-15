# JavaScript integration (`pbssr`)

Shared document and hydration helpers for PBSSR. The server/client entries have
no framework dependency. React support is an optional subpath, so Vue/Preact users
do not need to import or install React.

## Server document

Use a template containing `<div id="root"><!--ssr-outlet--></div>` (or an empty `<div id="root"></div>`). By default, `renderDocument` requires no head marker: when `headHtml` is present and no marker is configured, it injects `headHtml` right before `</head>`. You can also include an optional replaceable `<!--pbssr-head-->...<!--/pbssr-head-->` block in `index.html` so SSR replaces static fallback tags cleanly:

```ts
import { extractHoistedHeadTags, renderDocument } from 'pbssr/server';

export default {
  async fetch(request, context) {
    const state = await loadRequestState(request);
    const { headHtml, bodyHtml } = extractHoistedHeadTags(renderApp(state));
    return renderDocument(context.template, {
      html: bodyHtml, headHtml, bootstrap: state, status: 200,
    });
  },
};
```

`renderDocument` serializes JSON into `__PB_SSR_DATA__` for the `application/json` script context (via `createBootstrapScript`), escapes generated IDs for HTML attributes, preserves literal
replacement tokens in content, and rejects missing/duplicate roots or markers. For
selective render modes without framework coupling, `pbssr/server` also exports
`renderHeadOnlyDocument` (head/SEO tags with an empty root and no bootstrap payload),
`renderShellDocument` (client/offline shell preserving template assets and fallback branding),
`renderDocumentMode` (`'full' | 'head-only' | 'shell'`), and `createHtmlResponse`
(for complete `<html>...</html>` strings). Route matching, metadata computation,
branding, and privacy policies stay in the application. For
streaming responses, `renderDocumentStream` and `StreamDocumentPage` stream a
`ReadableStream<Uint8Array>` directly into the split template (and `createRequestHandler`
handles `StreamDocumentPage` automatically).
PBSSR encodes generated IDs as HTML attributes and serializes bootstrap data for
the JSON script context. Include only data the reader is authorized to see.
The application owns the template, `html`, `headHtml`, and streamed HTML chunks.
Escape application values for their output context, validate URLs, and sanitize
any untrusted HTML before passing it to the helpers. The host owns CSP.
`rootId`, `bootstrapId`, `outlet`, and `headMarker` are configurable. Head extraction marks
leading title/meta/link tags with `data-pbssr-head` for removal before browser mounting.

## Framework-owned head tags

Go does not need a metadata renderer. React 19 apps can use their normal `<title>`,
`<meta>` and `<link>` elements, including router-managed head components:

```tsx
import { createRequestHandler } from 'pbssr/server';
import { renderReactPage } from 'pbssr/react-server';

export default createRequestHandler(() => renderReactPage(<App />));
```

`renderReactPage` moves React's leading hoisted title/meta/link elements into the
head slot and marks them for the browser handoff. `pbssr/react-server` also exports
`renderReactPageStream` (returning a `StreamDocumentPage` so React 19 `<Suspense>`
streaming plugs straight into Vite's `index.html` without losing hashed asset tags)
and `renderReactStream` for raw `renderToReadableStream` Responses.
React 18 does not hoist head nodes; supply `headHtml` explicitly or use a framework-owned
document Response. The separate `pbssr/react-server` import keeps React's server renderer
out of browser bundles.

For a generic fallback with static metadata in `index.html`, wrap the fallback tags in
`<!--pbssr-head-->...<!--/pbssr-head-->` (for example via a Vite `transformIndexHtml` hook).
`renderDocument` and `renderDocumentStream` replace the entire `<!--pbssr-head-->...<!--/pbssr-head-->`
block on SSR renders, so no separate `server/template.html` is needed. Because `pbssr/vite`
outputs client assets to `dist/client/` and server artifacts to `dist/server/`, private
server files stay outside the client directory and PWA/Workbox plugins do not need
`server/**` `globIgnores`. Custom templates can set `headMarker` to match their
document helper. Fallback metadata is static: do not include request credentials, private
data, or assumed deployment origins.

In development, `pbssr/vite` includes `configureServer` SSR middleware in the default
`dev.mode: 'node'` mode. It transforms `index.html`, merges an optional `dev.context(req)`
hook with `{ template }`, and executes your server entry via `ssrLoadModule`. During dev SSR,
root-relative `fetch('/api/...')` calls resolve against the dev server origin (so Vite's
`server.proxy` forwards API calls to Go/PocketBase) with same-origin cookies forwarded
automatically.

PocketBase custom page policies can call `site.ServeShell(event, status)` when
rendering is unavailable. This serves the built document with `Cache-Control:
no-store` and reloads it from disk in development. Dynamic titles and canonical
URLs remain owned by the framework and require successful SSR.

## React hydration

```tsx
import { mountReact } from 'pbssr/react';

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

Pass a `(bootstrap) => ReactNode` factory so the initial client tree receives the parsed server bootstrap on hydration (and `undefined` on a client-only fallback). When a parser is supplied, PBSSR hydrates only when the root contains server markup and the parser accepts its bootstrap. Stateless apps can still pass a static `ReactNode` element (`mountReact(<App />)`) without a PBSSR JSON envelope; existing markup is hydrated with React's native API.
Use `mode: 'hydrate'` to require hydration (invalid markup/state rejects), or
`mode: 'render'` to force a client render. Auto mode falls back to `createRoot` when
markup or required state is missing; when server markup is present but bootstrap JSON is invalid or rejected by `parse`, `mountDocument` invokes `onBootstrapError(error, raw)` (or logs a `console.warn` by default) so unexpected client-only fallbacks stay visible. Preparation
failures reject without mounting or removing server head tags. `onMounted` runs
once after the root commits, including under StrictMode; it does not wait for every
Suspense boundary to resolve. Keep offline restoration and other mutations that
could change the initial tree after that commit when hydrating.

`mountReact` resolves to the React root and skips the internal `Commit` wrapper component
when `onMounted` is omitted. React still owns hydration and reports mismatches through
`reactOptions.onRecoverableError`; PBSSR does not hide them.

## Other frameworks

`mountDocument` from `pbssr/client` owns the same bootstrap parsing,
preparation, and head handoff. Its `hasRenderedMarkup` check ignores HTML comments
(such as unreplaced `<!--ssr-outlet-->`) and whitespace-only text nodes when detecting
server markup. Supply `hydrate(root, state)` and `render(root)` callbacks using your
framework's browser APIs. The callbacks' return value is returned to the caller. This is
a shared lifecycle, not a full framework router or compiler adapter.

## Existing framework handlers

Export a native `(request, context) => Response` handler directly. Full-document renderers (such as TanStack Router or `renderReactStream`) can call `extractTemplateAssets(context.template)` from `pbssr/server` to read Vite's hashed `scripts`, `stylesheets`, `modulePreloads`, dev `inlineScripts`, and ordered `headAssets` / `bodyAssets` descriptors directly out of `context.template`, then render them with `<DocumentHeadAssets assets={assets} nonce={nonce} />` and `<DocumentBodyAssets assets={assets} nonce={nonce} />` from `pbssr/react` (or `pbssr/react-server`). Do not wrap a full-document Response in `renderDocument` on the same template, or assets would be inserted twice. PBSSR also accepts `createRequestHandler(renderPage)` from `pbssr/server`: it assembles returned page objects using `context.template`, while returning framework-owned Responses unchanged. For dependencies with dead `node:stream` barrel imports that never run under `browser`/`worker` conditions, spread `nodeStreamStubs()` from `pbssr/vite` into `clientStubs` (or alias to `pbssr/node-stream-stub`); any accidental runtime call throws `PBSSR_NODE_STREAM_UNSUPPORTED`, and libraries that truly execute Node streams should alias `node:stream` to upstream `readable-stream` instead. The outlet follows Vite's conventional `<!--ssr-outlet-->`; it is not a framework router or hydration protocol. Full metaframework bundles still require compatibility proof for their runtime dependencies.
