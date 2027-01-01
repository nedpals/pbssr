# Docs site example

A documentation site built with Vite, React 19, and `pbssr`. Both commands use
the same `web/dist` build and `*pbssr.Site` configuration. The prerender guide
also covers publishing files through a Go callback. [Export a static site](../../guides/hosting/static-export.md)

`web/src/content/docs.json` lists every page, feeding both the React sidebar
and the export route list. A Vite plugin (`web/docs-plugin.mjs`) parses
Markdown and highlights code at build time in Node, emitting structured nodes
that both Goja SSR and browser hydration read from the request path. Responses
for known docs routes send `Cache-Control: public, max-age=300`, and no
`#__PB_SSR_DATA__` bootstrap payload is emitted.

## Live serving vs static export

- `docs-site serve` mounts `*pbssr.Site` on `net/http` and renders pages from
  `web/dist` on demand. It listens on `127.0.0.1:8080` by default.
- `docs-site export` reads the embedded manifest and calls `prerender.Export`
  to publish HTML directories and public assets to `out/` (override with
  `-out <dir>`).

## What is included

- `web/src/content/docs.json`: shared document list for sidebar links and export routes.
- `web/src/content/*.md`: sample documentation pages, including nested `/guides/.../` routes.
- `web/docs-plugin.mjs`: build-time Markdown and syntax-highlighting Vite plugin (watches files in dev).
- `main.go`: shared `*pbssr.Site` setup for the `serve` and `export` commands.
- `web/scripts/verify.mjs`: HTTP test harness for live SSR, static export, and HTML/asset parity.

## Verify end-to-end (CI)

From the repository root, run the same target used by
`.github/workflows/pbssr.yml`:

```sh
make -C examples/docs-site verify
```

`verify` installs dependencies, builds the site, runs the Go tests, and exports
the pages. Then `web/scripts/verify.mjs` runs both HTTP checks against that build.

- The live server starts in an empty directory. The verifier checks rendered
  pages, public cache headers, missing routes, and a clean shutdown.
- The static preview serves only `out/`. The verifier checks that public assets
  are available and that server bundles and manifests stay private.
- Both modes must resolve internal links and heading anchors. The verifier
  compares titles, descriptions, asset URLs, and rendered `#root` markup.

## Individual commands

Run from the repository root:

```sh
make -C examples/docs-site install
make -C examples/docs-site build
make -C examples/docs-site serve
make -C examples/docs-site export
make -C examples/docs-site test
```

Set `ADDR` to change the `serve` listen address (default `127.0.0.1:8080`).
The build, server, and verifier all use the mount path in `BASE_URL`.

```sh
make -C examples/docs-site serve BASE_URL=http://127.0.0.1:8080/pbssr/
make -C examples/docs-site verify BASE_URL=https://example.com/docs/
make -C examples/docs-site verify BASE_URL=https://example.com/
```

`export` targets `examples/docs-site/out/` without deleting it first, so
repeated runs exercise `prerender.Export` replacement and keep the previous
export intact if a run fails.

## Limitations

- `verify.mjs` checks HTTP responses and rendered HTML parity, and does not run
  a headless browser to test interactive hydration.
- Live `pbssr.Site` accepts the bare mount prefix (for example `/pbssr`) as
  `/`, while static directory hosting under `/pbssr/` returns `404` without a
  trailing slash.

## Clean generated artifacts

```sh
make -C examples/docs-site clean
```
