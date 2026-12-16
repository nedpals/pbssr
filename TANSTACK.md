# TanStack Router integration

The [standalone example](examples/tanstack-router/README.md) runs TanStack Router
and Query inside Goja, serves the result through Go, and hydrates it in Chromium.
For fragment React apps, use `defineReactServer` + `mountReact` from `pbssr/react-server`
and `pbssr/react`; this full-document example uses TanStack's native server Response
and mounts it with `mountReactDocument`.
It pins `@tanstack/react-router` 1.170.46, `@tanstack/react-query` 5.104.1,
and `@tanstack/react-router-ssr-query` 1.167.3. The lockfile resolves router-core
1.171.39 and router-ssr-query-core 1.169.3. TanStack Start has separate runtime
requirements and is not covered by this example.

From `pbssr/examples/tanstack-router`, run:

```sh
make install
make build
make test
make check
make e2e
```

## Return the router's response

Create a router and query client for each server request. Route definitions can
stay at module scope; request data must not survive in a pooled VM.

[`entry-server.tsx`](examples/tanstack-router/web/src/entry-server.tsx) extracts
Vite assets from `context.template`, creates the router through
`createRequestHandler`, and returns `defaultRenderHandler`'s `Response`.
The handler owns route loading, redirect responses, route headers, serialization,
and router cleanup. The official Query integration registers query-cache cleanup
with the router's server lifecycle, so the entry has no separate cleanup block.

PBSSR hosts that response directly. `renderDocument` and React head extraction
are for applications that return fragments. Applying them to an existing full
document gives two modules ownership of the same HTML.

The [standalone example's Vite config](examples/tanstack-router/web/vite.config.ts)
maps TanStack's `node:stream` imports to `readable-stream` and resolves the
library's npm `buffer` and `events` dependencies. Its Goja server bundle
targets ES2017 to lower the library's async generators. PBSSR selects React's
Web renderer, and the example checks `PassThrough` in a separate Goja fixture.

## Keep Vite assets in the document

`extractTemplateAssets(context.template)` returns stylesheets, module preloads,
external scripts, and executable inline scripts. Pass those values to the root
layout (`SiteDocument`) and render `<link rel="stylesheet">`, `<link rel="modulepreload">`,
inline `<script>` blocks, and `<script type="module">` tags directly in JSX.

Development also needs Vite's client entry and the React Refresh preamble. Copying
a production script name into the layout loses those assets during development
and breaks when a later build changes the filename.

The root layout renders `<html>`, `<head>`, and `<body>`, with `<HeadContent />`
in the head and `<Scripts />` in the body. `HeadContent` supplies route metadata.
`Scripts` emits the router bootstrap. Mount the full document with
`mountReactDocument`, using the framework's `window.$_TSR` flag as the explicit
hydration detector:

```tsx
import { StrictMode } from 'react';
import { RouterProvider } from '@tanstack/react-router';
import { RouterClient } from '@tanstack/react-router/ssr/client';
import { mountReactDocument } from 'pbssr/react';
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

Subscriptions needing cleanup belong in normal React effects. `mountReactDocument`
wraps both trees with the shared `StrictMode`, runs `beforeRender` only for a
non-hydrated shell, and `onMounted({ hydrated })` once after commit without
removing `[data-pbssr-head]` markers, Vite assets, CSP nonces, or `$_TSR` payloads.
`mountReact`/`defineReactServer` remain the pair for fragment apps mounted into
`<div id="root">`; TanStack's server entry keeps returning its native full-document
`Response`, so do not wrap it in `renderDocument`.

React owns the head and body in both paths. During a fresh document mount,
React replaces old metadata and retains existing scripts and stylesheets. The
client entry needs no head selectors, tag removal, or HTML string replacement.
[`main.tsx`](examples/tanstack-router/web/src/main.tsx) shows the setup.

## Use TanStack's Query integration

[`router.tsx`](examples/tanstack-router/web/src/router.tsx) uses the
[official Query SSR integration](https://tanstack.com/router/latest/docs/integrations/query)
directly:

```tsx
import { setupRouterSsrQueryIntegration } from '@tanstack/react-router-ssr-query';

setupRouterSsrQueryIntegration({
  router,
  queryClient,
  dehydrateOptions: noteDehydrateOptions,
});
```

TanStack transfers Query state and wraps the router with
`QueryClientProvider`. It composes the application's existing dehydration and
hydration hooks. The example's own hooks carry only Vite assets; they do not
stringify or restore Query state for SSR.

Keep `dehydrateOptions.shouldDehydrateQuery` specific to the application.
`noteDehydrateOptions` selects successful
`notes` queries. The server seeds an `internal` query with a fixture value, and
the Go and browser checks assert that it never appears in HTML or the persisted
cache. Removing the allowlist exposed that value in the negative control.
The tested integration's default includes all queries.

A production application also needs to check the records in allowed queries.
A query key alone cannot establish whether its data contains credentials or
private record fields.

The sample still uses JSON for its localStorage cache. That storage format is
separate from the official SSR transport.

## Mount empty shells separately

`client/index.html` remains a bare SPA shell. A browser can mount it when SSR is
unavailable, or when an application's service worker supplies it during offline
navigation. It must contain no request's serialized router state.

The example's metadata-only response uses the full-document layout with an empty
root. It omits both route content and `<Scripts />`; rendering it through the
standard router transform would still append hydration data. It preserves the
router's status and response headers through a plain HTML `Response`.

The client chooses between these sequences:

1. For an SSR document, `RouterClient` restores router and Query state before
   hydration. Browser storage effects run after the tree commits.
2. For an empty shell, restore cached public queries before `RouterProvider`
   starts its loaders, then render the full document with `createRoot(document)`.

The root layout owns metadata in both cases. An element-only fallback mount
would leave the previous document's metadata outside that tree, requiring a
separate cleanup policy. Both the example and RouteTwelve render the complete
document for fallback responses, including metadata-only pages. The regression
check adds unfamiliar meta tags and a canonical link to a shell. It verifies that
React replaces them while retaining the Vite stylesheet.

The counter restores its saved value in a browser effect. Query persistence
subscribes after mounting and returns an unsubscribe function for Strict Mode's
effect replay. Effects that start a persistent task once need a guard if cleanup
cannot undo the first start.

The example stores public notes in `localStorage` and tests a cached-shell mount
with the API blocked. It does not implement offline asset delivery. RouteTwelve's
service worker provides that separately; its navigation policy and private-cache
rules remain application decisions. See [selective SSR and PWA integration](DOCS.md#selective-ssr-and-pwa-integration).

## Keep authentication and access rules in the application

The example has no login flow. An authenticated application must validate the
session on the server and choose which fields the first browser render needs.
RouteTwelve uses a Zustand store factory (`createAuthStore(initialSession)`) to
create a fresh per-request auth store on the server and a single browser store
client-side, provides it through React context, hands off only the sanitized user
profile and expiry time, restores them before hydration, and keeps credentials out
of HTML. Authenticated server renders
also need isolation and cache rules appropriate to the session.

RouteTwelve maps permission failures to 404 responses to avoid revealing private
routes. It also follows one local canonicalization redirect while rendering.
The example preserves TanStack's redirect responses. These are application
policies; PBSSR should keep hosting the resulting status and headers.

## Verify the complete path

The example's Go tests render the built bundle through PBSSR and check route
content, redirects, 404s, metadata-only responses, route headers, and private
server artifact isolation. Missing builds fail CI instead of skipping coverage.

Its Chromium checks cover the server document with JavaScript disabled, CSS
delivery, and Query hydration without duplicate
requests. They also exercise query filtering, browser storage, client navigation,
metadata handoff, and cached data when API access is blocked. The `tanstack-router` CI job installs only PBSSR and this example.

This example uses non-streaming HTML rendering. The official Query integration
uses a ReadableStream internally, which these Goja and browser checks exercise.
Progressively delivered HTML and cancellation still need coverage together before an application adopts that path.
