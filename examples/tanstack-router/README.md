# TanStack Router with Goja

A Vite application with TanStack Router, TanStack Query, and a Go `net/http`
server. Goja renders the complete HTML document. The browser restores the router
through `RouterClient`; `@tanstack/react-router-ssr-query` handles Query state.

The example has its own JavaScript dependencies and Go module. It uses the local
PBSSR checkout and does not need Place App's dependencies.

## Run

Use Node 24, pnpm 11.9.0, and Go 1.26 or later. From this directory:

```sh
make install
make build
./tanstack-router
```

Open <http://localhost:8080>. The Go server supplies `/api/notes` and
`/api/notes/{id}`. The initial render calls these handlers inside the Go process.
Browser navigation calls the same endpoints over HTTP.

For development, run `make dev` and open <http://localhost:5173>. Vite proxies
`/api` to the Go server on port 8080 and renders pages through its SSR middleware.

## Check the integration

Build before running the checks:

```sh
make test
make check
make e2e
```

`make test` runs the Go integration tests with the race detector. They check
route content, redirects, 404 responses, response headers, metadata-only pages,
and access to private server artifacts. `make check` runs the bundle directly
in Goja with the API responses in `fixtures.json`.

`make e2e` installs Chromium and starts a temporary Go server. The browser checks
cover rendering without JavaScript, CSS delivery, query filtering, client
navigation, and storage restoration. Hydration runs with aligned clocks and
with the browser ten minutes ahead or behind. They also mount a cached note from
the bare shell while API access is blocked. Linux may need Playwright's system
dependencies: run `pnpm --dir web exec playwright install --with-deps chromium`.
The `tanstack-router` CI job runs these checks independently of Place App.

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
- `web/src/cache.ts` selects public note queries, adjusts query timestamps, and
  persists the browser cache. Mutation state is excluded.
- `web/src/main.tsx` hydrates the complete document or renders the same document
  layout from an empty shell. React replaces stale head metadata in the latter
  case and preserves the existing scripts and stylesheets.

The official integration replaces the manual Query SSR transport and composes the
router's existing hooks for Vite assets and the render timestamp. The remaining
clock correction runs after the official hydration hook through public Query
cache methods. A negative control reproduced a duplicate fetch when that
correction was removed with the browser clock ten minutes ahead.

The Query allowlist excludes an internal fixture value seeded on the server.
Removing that option made the Go regression fail because the value appeared in
HTML. The localStorage cache still uses JSON and contains public notes only.

The server build stubs `node:stream` for TanStack's unused Node fallback imports.
It uses React's Web Streams build in Goja. This example exercises non-streaming
SSR and does not include TanStack Start, authentication, or a service worker.

See [the integration recipe](../../TANSTACK.md) for the rendering sequence,
auth and cache policies, and lessons from RouteTwelve.
