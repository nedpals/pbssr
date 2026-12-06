# TanStack Router integration

The [standalone example](examples/tanstack-router/README.md) runs TanStack Router
and Query inside Goja, serves the result through Go, and hydrates it in Chromium.
It pins `@tanstack/react-router` 1.170.46 and `@tanstack/react-query` 5.104.1;
the lockfile resolves router-core 1.171.39. TanStack Start has separate runtime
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
and router cleanup. The entry clears its query client when rendering finishes.

PBSSR hosts that response directly. `renderDocument` and React head extraction
are for applications that return fragments. Applying them to an existing full
document gives two modules ownership of the same HTML.

TanStack's installed server exports import `node:stream` for a Node fallback.
The example's Vite configuration stubs those imports. PBSSR selects React's
browser/worker server build, which provides Web APIs.
Keep the stub until the installed TanStack version no longer imports those
helpers. A stub cannot support code that calls Node streams at runtime.

## Keep Vite assets in the document

`extractTemplateAssets(context.template)` returns stylesheets, module preloads,
external scripts, and executable inline scripts. Pass those values to the root
layout. The example renders CSS and preloads in `<head>` and places the client
entry scripts after the route content in `<body>`.

Development also needs Vite's client entry and the React Refresh preamble. Copying
a production script name into the layout loses those assets during development
and breaks when a later build changes the filename.

The root layout renders `<html>`, `<head>`, and `<body>`, with `<HeadContent />`
in the head and `<Scripts />` in the body. `HeadContent` supplies route metadata.
`Scripts` emits the router bootstrap. The client uses:

```tsx
hydrateRoot(document, <RouterClient router={router} />);
```

Use the same document layout for client rendering. After restoring cached data,
an empty-shell response starts with:

```tsx
createRoot(document).render(<RouterProvider router={router} />);
```

React owns the head and body in both branches. During a fresh document mount,
React replaces old metadata and retains existing scripts and stylesheets. The
client entry needs no head selectors, tag removal, or HTML string replacement.
[`main.tsx`](examples/tanstack-router/web/src/main.tsx) shows both paths. PBSSR's
`mountReact` helper targets an element by ID and remains useful for fragment apps.

## Restore query data before rendering

[`router.tsx`](examples/tanstack-router/web/src/router.tsx) uses the router's
`dehydrate` and `hydrate` hooks to carry the Vite assets, render timestamp, and
public Query cache through TanStack's transport. `RouterClient` waits for the
hydrate hook before it renders the router tree. The router's `Wrap` option
supplies `QueryClientProvider` on the server and in the browser.

Choose the queries that may leave the server. The example only serializes
successful `notes` queries and excludes mutations. A production application also
needs to check the records in those queries. A public-looking query key does not
make tokens or private record fields safe to serialize.

Query's general `DehydratedState` type contains unknown values, which the tested
TanStack version rejects in a typed router dehydration hook. The example's note
records contain JSON data, so it serializes the filtered Query state to a string
and parses it in the hydrate hook. Applications with richer cache values need a
transport that supports their types. A cast does not establish that support.

RouteTwelve uses a different arrangement: a separate PBSSR JSON envelope carries
its filtered query state and sanitized auth and form data. It restores that state
before calling `hydrateRoot`. Both arrangements work; select one owner for each
piece of bootstrap state.

## Preserve the server clock for the first render

Capture a server timestamp once per request. Use it for text that depends on time,
such as relative dates. The browser's first render must use that same timestamp.
The example renders it in a `<time>` element on a note page.

Query timestamps need a separate adjustment. A browser clock ahead of the server
can make a freshly loaded query look stale and trigger a fetch during hydration.
[`rebaseTimestamps`](examples/tanstack-router/web/src/cache.ts) shifts each
`dataUpdatedAt` by the difference between the browser clock and the captured
server time, then caps it at the browser's current time. A positive `staleTime`
keeps the restored queries fresh during mounting.

The browser test advances `Date.now()` by ten minutes and asserts that hydration
makes no note API requests and reports no errors.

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
RouteTwelve hands off a sanitized user profile and expiry time, restores them
before hydration, and keeps credentials out of HTML. Authenticated server renders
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
delivery, and hydration without duplicate requests. They also exercise browser
storage, client navigation, metadata handoff, and cached data when API access is
blocked. The `tanstack-router` CI job installs only PBSSR and this example.

This example uses non-streaming SSR. Earlier Goja experiments rendered TanStack's
stream handler, but deferred data, progressive browser hydration, and cancellation
still need coverage together before an application adopts that path.
