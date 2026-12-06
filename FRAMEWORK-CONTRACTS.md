# Framework contracts for PBSSR

Research checked against official documentation on 2026-12-05. Recommendations
below describe a direction, not tested framework compatibility.

## Established conventions

**Vite:** separate client and server entries/builds are normal. Production uses
the built client HTML as its template. The client asset manifest maps source
entries to output files and imports/CSS; the separate SSR manifest maps module
IDs to client assets for render-dependent preloading. Neither defines routing,
hydration state, or a universal server entry ABI. Vite's SSR API is explicitly
low-level. [SSR guide](https://vite.dev/guide/ssr),
[backend integration](https://vite.dev/guide/backend-integration).

**React:** `hydrateRoot` attaches to server-rendered HTML and requires matching
initial content; `identifierPrefix` must match the server. It can hydrate a root
element or a whole document. React does not mandate a JSON bootstrap element or
router loader lifecycle. Server APIs differ by runtime: Web Streams use
`renderToReadableStream`, Node streams use `renderToPipeableStream`; string
rendering has fewer capabilities. [Hydration](https://react.dev/reference/react-dom/client/hydrateRoot),
[server APIs](https://react.dev/reference/react-dom/server).

**React Router:** server adapters translate their host's request/response into
the Web Fetch API. Its custom-server examples pass a framework server build to
`createRequestHandler` and supply application context; the fetch example returns
the resulting Response. Route modules, loaders/actions, generated build data,
and hydration remain React Router APIs, not Web standards.
[Server adapters](https://reactrouter.com/api/other-api/adapter).

**SvelteKit:** adapters implement `name` and `adapt(builder)`. They write client,
server, and prerendered output, initialize the generated server, then call
`server.respond(request, options)`. This is a framework build and runtime integration; choosing a similarly named entry file is not enough.
[Writing adapters](https://svelte.dev/docs/kit/writing-adapters).

**Nitro:** current documentation describes an SSR service exporting a `fetch`
handler, integrated client/server Vite builds, and deployment-specific presets.
The default Node preset starts a Node server at `.output/server/index.mjs`;
public assets use `.output/public`. A fetch-shaped source entry does not make
that generated Node output executable in Goja. Nitro APIs and output vary by
version/preset; validate a specific version before implementing an adapter.
[Vite integration](https://nitro.build/docs/vite),
[Node preset](https://github.com/nitrojs/nitro/blob/main/docs/2.deploy/10.runtimes/1.node.md),
[assets](https://nitro.build/config/assets).

## Recommended PBSSR contracts

These are design recommendations inferred from the conventions above.

1. **Runtime:** retain `fetch(Request, context) -> Response` as the primary entry.
   Request/Response are portable Web interfaces; PBSSR's second context argument
   and Goja bundle registration are its own ABI. Preserve methods, URLs, status,
   repeated response headers, redirects, bodies, and cancellation through the Go
   bridge. Keep runtime limitations explicit; shape compatibility alone cannot
   promise full Fetch conformance.
2. **Build:** accept familiar `entry-client`/`entry-server` paths and produce
   distinct public client assets and private server artifacts. Reuse Vite's
   transformed HTML and manifests instead of making apps discover hashed script
   and CSS names. If a PBSSR descriptor connects Go hosting to build output,
   version it separately and record paths/base URL; do not label it a Vite or
   framework manifest. Generate it during the build, replacing app-specific path
   discovery in Go.
3. **Documents:** keep full Response ownership available for existing framework
   renderers. Offer template assembly, escaping, bootstrap serialization, and
   head insertion as optional helpers. Prefer Vite's familiar `<!--ssr-outlet-->`
   marker by default, while allowing customization; it is a tooling convention,
   not a Web standard. Avoid applying PBSSR head extraction to
   framework-owned full documents automatically.
4. **Hydration:** share only bootstrap parsing, preparation, mount selection, and
   observable errors. App/framework adapters restore request-derived state before
   the first render. PBSSR's valid-bootstrap requirement is a helper policy;
   React also supports hydratable markup without serialized data. Provide an
   explicit route for that case. Keep router/query policies in optional adapters.
5. **Distribution:** one root npm package named `pbssr` can expose `/server`, `/client`, `/react`,
   `/react-server`, and build-only `/vite`. Isolate optional framework peer dependencies
   by subpath; avoid barrel exports that pull server/build code into browsers.
   Document that the Go module/binary remains a separate host dependency.
6. **Compatibility claims:** prove individual compiler/runtime adapters with
   versioned fixtures covering SSR, hydration, redirects, forms, cookies, assets,
   errors, and streaming where supported. Matching these conventions reduces
   migration work; it does not establish drop-in support for React Router,
   SvelteKit, Nitro/Nuxt, or other metaframeworks.

## TanStack Router follow-up

Installed Place App versions: React Router **1.170.46**, router-core **1.171.39**
(TanStack packages, not React Router's separate project). Local package exports
confirm `@tanstack/react-router/ssr/server` exposes `createRequestHandler`,
`defaultRenderHandler`, `renderRouterToString`, `RouterServer`, and `getSsrStatus`;
`/ssr/client` exposes `RouterClient` and `hydrate`.

`createRequestHandler({ request, createRouter })(defaultRenderHandler)` provides
a Fetch Response without adopting Start. Installed source owns URL/history,
loading, redirect Responses, route headers, router dehydration, cancellation,
and cleanup. String rendering selects status through `getSsrStatus` and inserts
router hydration data. `RouterClient` restores router state before providing it.
Prefer these APIs over hand-scanning matches and repeating `router.load()`.
[Official SSR guide](https://tanstack.com/router/latest/docs/guide/ssr).

Router options `dehydrate`/`hydrate` can carry Place App's filtered Query state,
sanitized auth, clock, and form state through the official transport. They do
not choose safe data or remove Query's own `dehydrate`/`hydrate` calls. Keep
privacy-specific 403-to-404 behavior and timestamp rebasing as application policy.
[External data integration](https://tanstack.com/router/latest/docs/guide/external-data-loading).

`HeadContent` already handles route metadata. A full-document React layout with
it in `head` and `Scripts` in `body` can avoid extracting hoisted tags; a
fragment/root-div layout needs a template/head integration.
[Head management](https://tanstack.com/router/latest/docs/guide/document-head-management).

Limitations: these SSR APIs are documented as experimental. Installed server
exports transitively import `node:stream`, including string rendering's HTML
transform; browser/worker conditions select Web Streams instead of the Node fallback.
Prove bundling, serialization,
abort handling, and browser hydration in Goja before replacing the working path.
Source inspection establishes available APIs, not runtime compatibility.

### Goja SSR experiment (2026-12-06)

Tested `@tanstack/react-router@1.170.46` and `@tanstack/router-core@1.171.39`
inside real Goja (`pbssr.Renderer.Fetch` and `pbssr-check`) using `esbuild`
(`format: 'iife'`, `target: 'es2020'`, `platform: 'browser'`,
`conditions: ['worker', 'browser', 'module', 'import', 'default']`):

- **Bundle-time `node:stream` blocker:** Importing any export from
  `@tanstack/react-router/ssr/server` (even only `createRequestHandler`,
  `RouterServer`, and `getSsrStatus`) fails at bundle time with
  `Could not resolve "node:stream"` from two modules:
  1. `@tanstack/react-router/dist/esm/ssr/renderRouterToStream.js`
     (`import { PassThrough, Readable } from "node:stream"`), pulled in by the
     `@tanstack/react-router/ssr/server` barrel export.
  2. `@tanstack/router-core/dist/esm/ssr/transformStreamWithRouter.js`
     (`import { Readable } from "node:stream"`, used only by
     `transformPipeableStreamWithRouter`), pulled in by `@tanstack/router-core/ssr/server`.
  There are no `node:async_hooks` imports in either SSR server entrypoint.
- **Runtime execution in Goja:** When `node:stream` is stubbed at bundle time
  with empty exports (`Readable = {}`, `PassThrough = {}`), all three tested
  patterns execute in Goja without touching `node:stream` at runtime:
  1. `createRequestHandler({ request, createRouter })(defaultRenderHandler)`
     (verified in `examples/ssr-fixtures/tanstack_experiment_test.go` with
     `examples/ssr-fixtures/src/tanstack-app.tsx`): route matching, loader
     `fetch('/api/...')` subrequests via Go's `Handler`, explicit `redirect()`
     (`307` + `Location`), `validateSearch` canonicalization redirects (`307` +
     `Location`), `notFound()` (`404` via `getSsrStatus`), `<HeadContent />`
     title rendering, and `$_TSR.router` dehydration all pass.
  2. `createRequestHandler` with a custom Web-standard callback using
     `react-dom/server` `renderToString(<RouterServer router={router} />)` +
     `getSsrStatus(router)`: passes the same route, loader, redirect, head, and
     404 checks (without `$_TSR.router` script injection, since
     `transformHtmlStringWithRouter` is bypassed).
  3. `createRequestHandler` with `defaultStreamHandler` (`renderRouterToStream`):
     renders HTTP `200` in Goja because `browser`/`worker` conditions resolve
     `react-dom/server` to `renderToReadableStream`, avoiding the Node
     `PassThrough`/`Readable` fallback branch.
- **Framework-owned `fetch` handler status:** A framework-owned
  `fetch(request) -> Response` handler using `@tanstack/react-router/ssr/server`
  executes in PBSSR **only** when the bundler stubs `node:stream`. Full TanStack
  Start compatibility was not tested and remains unverified.
- **TanStack Query `dehydrate`/`hydrate` and `<RouterClient />` hydration (verified 2026-12-06):**
  Extended `examples/ssr-fixtures/src/tanstack-app.tsx` and
  `examples/ssr-fixtures/tanstack_experiment_test.go` with
  `@tanstack/react-query@5.104.1` and `@tanstack/react-router/ssr/client`
  (`RouterClient`) against JSDOM `30.1.2` and React `19.3.0`:
  1. **Goja SSR with Query:** `createRootRouteWithContext` passes `queryClient`
     (`staleTime: 60_000`) in router context, `Wrap` provides
     `QueryClientProvider`, and router `dehydrate`/`hydrate` options serialize
     `queryClientState` into `$_TSR.router`. The home route loader prefetches
     via `queryClient.ensureQueryData` (hitting Go's `Handler` at `/api/hello`)
     and `useSuspenseQuery` renders the data into SSR HTML while keeping
     `/old`, `/search?q=bad`, head tags, and `/missing` checks passing.
  2. **JSDOM `<RouterClient />` hydration:** Feeding the Goja-rendered HTML into
     JSDOM (`runScripts: 'dangerously'`) executes the inline `$_TSR` bootstrap
     scripts. `hydrateRoot(document, <RouterClient router={router} />)`
     restores the `['hello']` Query cache from `$_TSR.router.dehydratedData`,
     keeps `Home: from-go-api` in the DOM, finishes with `$_TSR.h()` cleaning
     up `window.$_TSR`, records zero `onRecoverableError` calls, and issues
     zero duplicate `/api/hello` fetches.
  3. **Observed caveats:** `QueryClient` needs a positive `staleTime` so
     `useSuspenseQuery` does not refetch immediately on mount. `RouterClient`
     calls `window.scrollTo()` during hydration (unimplemented in JSDOM unless
     stubbed) and deletes `window.$_TSR` on completion. Bundling must also
     deduplicate `react` and `react-dom` to a single version; mismatched copies
     (`19.3.0` vs `19.3.1`) leave React's `use()` dispatcher `null` inside
     `RouterClient`'s `<Await>`.
- **Place App `_serverResult` check:** Inspected `@tanstack/router-core@1.171.39`
  (`load-server.js`, `router.d.ts`, `stores.js`, `createRequestHandler.js`).
  `router.state.redirect` does not exist; when `isServer` is `true`,
  `router.load()` calls `loadServerRoute`, which catches `isRedirect(cause)`
  internally and stores `{ type: 'redirect', redirect }` on `router._serverResult`
  without rethrowing. `@tanstack/react-router/ssr/server`'s `createRequestHandler`
  itself reads `router._serverResult`. The previous Place App fragment renderer
  read that private field to follow one local canonicalization redirect.
  PR #107 migrates Place App to `createRequestHandler` and `renderRouterToString`,
  follows redirects through public HTTP responses, and hydrates the full document
  with `RouterClient`. Its root renders `HeadContent` and `Scripts`; Vite assets
  come from `extractTemplateAssets(context.template)`. PBSSR passes the returned
  Response through without head extraction or template assembly. Filtered Query,
  sanitized auth, clock, and form data remain application-owned bootstrap state.

The non-streaming full-document path has Goja and browser integration coverage.
The basic stream-handler experiment above does not establish deferred-loader streaming,
progressive browser hydration, and cancellation together; verify those before adopting
streaming for an application. The `node:stream` workaround remains necessary for the
installed TanStack versions and is tracked in [#106](https://github.com/nedpals/playground/issues/106).

### Standalone TanStack Router example

[`examples/tanstack-router`](examples/tanstack-router/README.md) has its own
lockfile and Go module. Its CI job builds PBSSR and the example without installing
Place App. It checks full-document SSR in Goja, redirect and 404 responses, route
headers, metadata-only output, and private asset isolation. Chromium exercises
hydration with clock skew, client navigation, storage timing, and cached-shell
mounting with API requests blocked.

The example uses `@tanstack/react-router-ssr-query` for Query transport, provider
wrapping, and server query-cache cleanup. Both the example and RouteTwelve now
use PBSSR's optional TanStack helpers. RouteTwelve's separate bootstrap carries
application state only. Both paths use `RouterClient` to restore route matches. See [TANSTACK.md](TANSTACK.md) for
the integration sequence and application-owned policies.

### Official Query integration verification

The standalone example tests `@tanstack/react-router-ssr-query@1.167.3` with
Router `1.170.46`, router-core `1.171.39`, Query `5.104.1`, and
router-ssr-query-core `1.169.3`. It builds for Goja with the existing `node:stream`
stub and needs no new PBSSR runtime support. Go HTTP checks exercise redirects,
404s, route headers, metadata-only output, and filtered Query state. Chromium
checks exercise the restored cache, the integration's provider wrapper, client
navigation, and shell restoration with the API blocked.

Two negative controls establish the remaining application policies:

- Omitting `dehydrateOptions` exposes a server-only fixture query in the HTML.
  The example supplies an explicit allowlist for successful public note queries.
- The unmodified integration passes aligned clocks but refetches during hydration
  with the browser ten minutes ahead. A wrapper around its public hydrate hook
  corrects the restored note timestamps before rendering. Aligned clocks and
  ten-minute offsets in either direction then produce no duplicate API requests.

The example no longer stringifies Query state for SSR or supplies its own
`QueryClientProvider` or server cleanup block. Its JSON persistence remains application code. PBSSR now owns initial clock
correction in `pbssr/tanstack-query` through public integration hooks. Progressive HTML delivery, cancellation,
and late streamed Query timestamps are outside this verification.
