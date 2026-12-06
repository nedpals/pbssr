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
`server.respond(request, options)`. This is a framework build/runtime integration,
not merely choosing a similarly named entry file.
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
it in `head` and `Scripts` in `body` can avoid extracting hoisted tags; the current
fragment/root-div layout still needs a template/head integration.
[Head management](https://tanstack.com/router/latest/docs/guide/document-head-management).

Limitations: these SSR APIs are documented as experimental. Installed server
exports transitively import `node:stream`, including string rendering's HTML
transform; streaming explicitly uses Node streams. Prove bundling, serialization,
abort handling, and browser hydration in Goja before replacing the working path.
Source inspection establishes available APIs, not runtime compatibility.
