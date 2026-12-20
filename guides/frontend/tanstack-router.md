# Use TanStack Router and Query

This guide covers full-document SSR with TanStack Router and TanStack Query inside Goja, served by Go and hydrated in the browser. The runnable project is in [examples/tanstack-router](../../examples/tanstack-router/README.md).

**Prerequisites and tested versions:** Go 1.27+, Node 24, pnpm 11.9.0. The standalone example pins `@tanstack/react-router` `1.170.46`, `@tanstack/react-query` `5.104.1`, and `@tanstack/react-router-ssr-query` `1.167.3` (resolving `router-core` `1.171.39` and `router-ssr-query-core` `1.169.3`). TanStack Start has different server runtime requirements and is not covered by this guide.

From the repository root:

```sh
make -C examples/tanstack-router install
make -C examples/tanstack-router build
make -C examples/tanstack-router test
make -C examples/tanstack-router check
make -C examples/tanstack-router e2e
```

## 1. Return the router's native `Response`

Create a fresh router and `QueryClient` inside each server request. Static route definitions can remain at module scope, while request and query state must never survive across pooled VM executions.

[`entry-server.tsx`](../../examples/tanstack-router/web/src/entry-server.tsx) extracts Vite assets from `context.template`, creates the per-request router via TanStack's `createRequestHandler`, and returns `defaultRenderHandler`'s `Response`. TanStack owns route loading, redirects, route headers, serialization, and server cleanup (including query-cache cleanup registered by `@tanstack/react-router-ssr-query`).

Host that full-document `Response` directly. Do not pass it through `renderDocument` or `renderReactPage`: those helpers are for fragment apps mounted into `<div id="root">`, and applying them to a full `<html>` document duplicates Vite asset tags.

In [`vite.config.ts`](../../examples/tanstack-router/web/vite.config.ts):

- Alias TanStack's `node:stream` imports to upstream `readable-stream` (and resolve its `buffer` and `events` packages) via `polyfills`.
- Set the SSR bundle `target` to `'es2017'` so TanStack's async generators lower cleanly for Goja.

## 2. Inject Vite assets and mount the full document

Call `extractTemplateAssets(context.template)` from `@nedpals/pbssr/server` to read stylesheets, module preloads, dev inline preambles, and entry scripts from Vite's HTML template. Render them in your root `<html>` document component using `<DocumentHeadAssets />` and `<DocumentBodyAssets />` (or JSX tags directly) alongside TanStack's `<HeadContent />` and `<Scripts />`. Hardcoding production asset paths breaks Vite dev HMR and React Refresh preambles and goes stale when hashes change.

Mount the document on the client with `mountReactDocument` from `@nedpals/pbssr/react`, using TanStack's `window.$_TSR` hydration marker as `shouldHydrate`:

```tsx
import { StrictMode } from 'react';
import { RouterProvider } from '@tanstack/react-router';
import { RouterClient } from '@tanstack/react-router/ssr/client';
import { mountReactDocument } from '@nedpals/pbssr/react';
import { restoreNotes } from './cache';

const router = createAppRouter();

void mountReactDocument({
  shouldHydrate: () => Boolean((window as Window & { $_TSR?: unknown }).$_TSR),
  hydrate: () => <RouterClient router={router} />,
  render: () => <RouterProvider router={router} />,
  wrap: (children) => <StrictMode>{children}</StrictMode>,
  beforeRender: () => restoreNotes(router.options.context.queryClient),
});
```

`mountReactDocument` wraps both `hydrate` and `render` trees in `wrap`, runs `beforeRender` only when mounting a non-hydrated shell, and calls `onMounted({ hydrated })` once after commit without stripping `[data-pbssr-head]`, Vite assets, CSP nonces, or `$_TSR` payloads. Because React owns `<html>`, `<head>`, and `<body>` in both modes, a fresh shell mount replaces stale metadata automatically while preserving stylesheets and scripts. See [`main.tsx`](../../examples/tanstack-router/web/src/main.tsx).

## 3. Filter dehydrated Query state

[`router.tsx`](../../examples/tanstack-router/web/src/router.tsx) wires TanStack's [official Query SSR integration](https://tanstack.com/router/latest/docs/integrations/query):

```tsx
import { setupRouterSsrQueryIntegration } from '@tanstack/react-router-ssr-query';

setupRouterSsrQueryIntegration({
  router,
  queryClient,
  dehydrateOptions: noteDehydrateOptions,
});
```

Keep `dehydrateOptions.shouldDehydrateQuery` explicit. By default, TanStack dehydrates all queries into HTML. In the example, `noteDehydrateOptions` allowlists only successful `notes` queries, and both Go and browser tests verify that a server-seeded `internal` query never leaks into HTML or `localStorage`. In production, also verify that the records returned by allowlisted queries contain no credentials or private fields.

## 4. Handle bare shells and metadata-only pages

`client/index.html` stays a bare SPA shell for offline service-worker navigation or SSR fallback; it never contains request-specific router state.

For metadata-only (`headOnly`) routes, render the full-document layout with an empty body and omit `<Scripts />` so router bootstrap payloads are not appended, while preserving the router's status code and headers in a plain HTML `Response`.

Client boot follows two paths:

1. **Hydrated SSR document:** `RouterClient` restores router and Query state before hydration. Browser-only storage restoration (such as persisted counters or local caches) runs in effects after commit so it cannot mismatch SSR HTML. Return cleanup functions from subscriptions so `StrictMode` replay stays safe.
2. **Bare or metadata-only shell:** `beforeRender` restores cached public queries before `RouterProvider` starts loaders, then `createRoot(document)` renders the full document and replaces shell metadata while keeping Vite stylesheets intact.

Offline service-worker navigation policies and private-cache rules stay in your application; see [selective SSR and PWA modes](rendering-and-hydration.md#selective-ssr-and-pwa-modes).

## 5. Keep auth and access rules in the application

The example includes no authentication flow. For authenticated apps:

- Validate the session in Go and keep authenticated renders on the default `pbssr.Fresh()` setting.
- Create any auth/session store with a per-request factory (for example `createAuthStore(initialSession)` provided through React context) on the server and a single store instance in the browser. Hand off only sanitized display fields and expiry metadata; keep tokens and credentials out of HTML.
- Map permission denials, redirects, and 404 policies in your router and Go handlers; PBSSR preserves the status codes and headers returned by the handler.

## 6. Verification and current limits

The example's Go tests verify route HTML, redirects, `404` responses, metadata-only responses, route headers, and `404` protection on `/server/...` paths. Chromium checks verify rendering with JavaScript disabled, CSS delivery, Query hydration without duplicate fetches, query allowlist filtering, browser storage restoration, client navigation, metadata replacement, and cached-shell mounting with API requests blocked.

**Streaming limit:** The tested example uses non-streaming HTML rendering (although `@tanstack/react-router-ssr-query` exercises `ReadableStream` internally). Progressive streaming HTML delivery combined with request cancellation remains experimental; test that path explicitly before relying on it in production.
