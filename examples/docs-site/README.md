# Static docs site example

Minimal documentation site built with Vite, React 19, and `pbssr`, then exported
to static directory pages under `/pbssr/` via
`github.com/nedpals/pbssr/prerender`.

One manifest file (`web/src/content/docs.json`) drives both the React sidebar
navigation and the Go prerender route list. The Go binary embeds it directly so
navigation and exported routes cannot diverge. Markdown parsing and syntax
highlighting run at build time in Node via a Vite plugin (`web/docs-plugin.mjs`)
using `unified`, `remark-parse`, `remark-gfm`, `remark-rehype`, `rehype-slug`,
and `rehype-highlight`, emitting safe structured document nodes (no raw HTML
execution) so Goja SSR and browser hydration receive identical data without
shipping the parser or highlighter at runtime.

## What is included

- `web/src/content/docs.json` — single document list for nav and export routes
- `web/src/content/*.md` — sample documentation pages (including nested `/guides/.../` routes)
- `web/docs-plugin.mjs` — Vite plugin running `remark`/`rehype` at build time in Node (supports dev HMR)
- `main.go` — Go build/export command configuring `pbssr.Site` (cache and streaming disabled) and calling `prerender.Export`
- `web/scripts/verify.mjs` — HTTP verifier using `node:util.parseArgs`, `cheerio`, and `serve-static` (thin mount, no SPA fallback) that serves **only** the exported directory under the mount prefix

## Verify end-to-end (CI)

From a clean checkout, run from the repository root:

```sh
make -C examples/docs-site verify
```

`verify` runs `install`, `build`, `export`, `test`, and `web/scripts/verify.mjs` in
strict order (even under `make -j`). `web/scripts/verify.mjs` serves **only**
`examples/docs-site/out/` under `/pbssr/` and checks:

- Every route in `docs.json` returns HTTP 200 with HTML, `<title>`, and no leftover template markers
- Direct nested route `/pbssr/guides/static-export/` includes heading anchors and highlighted Go code tokens
- Every internal `<a href="/pbssr/...">` link resolves to HTTP 200 and every `#anchor` matches an element `id`
- Every referenced CSS/JS asset starts with `/pbssr/` and returns HTTP 200 with a valid MIME type
- Private server artifacts (`entry-server.cjs`, `pbssr-manifest.json`, `server/`) are absent from `out/` and return HTTP 404
- Unknown routes under `/pbssr/`, paths outside `/pbssr/`, and traversal attempts return HTTP 404 (or 400)

## Individual commands

Run from the repository root:

```sh
make -C examples/docs-site install
make -C examples/docs-site build
make -C examples/docs-site export
make -C examples/docs-site test
```

`export` writes directly to `examples/docs-site/out/` without deleting it
first, so repeated builds exercise exporter replacement and retain prior output
if a build fails.

Override `BASE_URL` to target a different mount path (Vite `base`, Go
`SiteConfig.MountPath`, `prerender.Options.BaseURL`, and the verifier prefix are
all derived from it):

```sh
make -C examples/docs-site verify BASE_URL=https://example.com/docs/
```

## Clean generated artifacts

```sh
make -C examples/docs-site clean
```
