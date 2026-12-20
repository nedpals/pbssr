# TanStack Router with Goja

A Vite application with TanStack Router, TanStack Query, and a Go `net/http`
server. Goja renders the complete HTML document. The browser restores the router
through `RouterClient`; `@tanstack/react-router-ssr-query` handles Query state.

The example has its own JavaScript dependencies and Go module. Its dependency files are kept separate from the other examples.

## Run

Use Node 24, pnpm 11.9.0, and Go 1.27 or later. Run these commands from the repository root:

```sh
make -C examples/tanstack-router install
make -C examples/tanstack-router build
./examples/tanstack-router/tanstack-router
```

Open <http://localhost:8080>. The Go server supplies `/api/notes` and
`/api/notes/{id}`. The initial render calls these handlers inside the Go process.
Browser navigation calls the same endpoints over HTTP.

For development, run `make -C examples/tanstack-router dev` and open <http://localhost:5173>. Vite proxies
`/api` to the Go server on port 8080 and renders pages through its SSR middleware.

## Check the integration

Build before running the checks:

```sh
make -C examples/tanstack-router test
make -C examples/tanstack-router check
make -C examples/tanstack-router e2e
```

`make -C examples/tanstack-router test` runs the Go integration tests with the race detector. They check
route content, redirects, 404 responses, response headers, metadata-only pages,
and access to private server artifacts. `make -C examples/tanstack-router check` runs the bundle directly
in Goja with the API responses in `fixtures.json`.

`make -C examples/tanstack-router e2e` installs Chromium and starts a temporary Go server. The browser checks
cover rendering without JavaScript, CSS delivery, query filtering, client
navigation, and storage restoration. Hydration runs with aligned clocks and
with the browser ten minutes ahead or behind. They also mount a cached note from
the bare shell while API access is blocked. Linux may need Playwright's system
dependencies: run `pnpm --dir examples/tanstack-router/web exec playwright install --with-deps chromium`.
The `tanstack-router` CI job runs these checks as a separate example job.

## Routes

| URL | Behavior |
| --- | --- |
| `/` | Render the note list, then hydrate it without fetching the list again |
| `/notes/1` | Render a note and its document title |
| `/old` | Return a 307 redirect to `/notes/1` |
| `/notes/missing` | Return a 404 page |
| `/notes/1?headOnly=1` | Render metadata and an empty root, then mount on the client |
| `/index.html` | Serve the bare shell with `Cache-Control: no-cache` |

The counter starts at zero on the server. Its browser effect restores the saved
value after hydration commits. The note cache follows the same timing rule for
SSR; a shell restores its cache before route loaders run.

## Files

- `main.go` owns the Go API, SSR fetch allowlist, and PBSSR host.
- `web/src/entry-server.tsx` creates a router for each request and returns its
  rendered response. The official Query integration registers server cleanup;
  the metadata-only branch omits router bootstrap scripts.
- `web/src/router.tsx` owns the route tree, full-document layout, and router
  integration hooks. The official package supplies Query transport and provider
  wrapping. Routes are code-defined to keep this example small.
- `web/src/cache.ts` selects public note queries and
  persists the browser cache. Mutation state is excluded.
- `web/src/main.tsx` hydrates the complete document or renders the same document
  layout from an empty shell. React replaces stale head metadata in the latter
  case and preserves the existing scripts and stylesheets.

The starter uses vanilla `@tanstack/react-router` and `@tanstack/react-router-ssr-query`
APIs directly, with `@nedpals/pbssr/vite` and `extractTemplateAssets` from
`@nedpals/pbssr/server`. Query selection and
localStorage persistence remain application policy.

The Query allowlist excludes an internal fixture value seeded on the server.
Removing that option made the Go regression fail because the value appeared in
HTML. The localStorage cache still uses JSON and contains public notes only.

The [Vite config](web/vite.config.ts) maps TanStack's `node:stream` imports to
`readable-stream` and targets ES2017 to lower its async generators for Goja.
SSR uses React's Web Streams renderer. The end-to-end suite checks classic
`PassThrough` behavior separately in Goja.

See [the integration recipe](../../guides/frontend/tanstack-router.md) for the rendering sequence,
auth and cache policies, and full-document setup.
