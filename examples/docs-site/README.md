# Docs site example

Minimal documentation site built with Vite, React 19, and `pbssr`. The same
`web/dist` build and `*pbssr.Site` configuration support either ordinary live
SSR over `net/http` or optional static export via
`github.com/nedpals/pbssr/prerender`.

One manifest file (`web/src/content/docs.json`) drives both the React sidebar
navigation and the static export route list (`-out`). Markdown parsing and
syntax highlighting run at build time in Node via a Vite plugin
(`web/docs-plugin.mjs`) using `unified`, `remark-parse`, `remark-gfm`,
`remark-rehype`, `rehype-slug`, and `rehype-highlight`, emitting safe
structured document nodes (no raw HTML execution). Goja SSR and browser
hydration derive the same tree from the request pathname and the shared
manifest, so no bootstrap JSON payload (`#__PB_SSR_DATA__`) is emitted. Valid
docs responses send `Cache-Control: public, max-age=300` in both modes.

## Live serving vs static export

- **Live SSR (`docs-site`)** — default mode; mounts `*pbssr.Site` directly on
  `net/http` (loopback default `127.0.0.1:8080`, explicit read/write/idle
  timeouts, signal-driven graceful shutdown). Serves rendered HTML and public
  client assets straight from `web/dist` without enumerating `docs.json` routes
  or touching an export directory.
- **Static export (`docs-site -out <dir>`)** — embeds
  `web/src/content/docs.json` solely to enumerate routes for
  `prerender.Export`, which owns route, base URL, and destination validation
  and writes directory pages plus public client assets into `out/`.

## What is included

- `web/src/content/docs.json` — single document list for sidebar nav and static export routes
- `web/src/content/*.md` — sample documentation pages (including nested `/guides/.../` routes)
- `web/docs-plugin.mjs` — Vite plugin running `remark`/`rehype` at build time in Node (supports dev HMR)
- `main.go` — Go CLI using one `*pbssr.Site` config; serves over `net/http` by default or exports via `prerender.Export` when `-out` is set
- `web/scripts/verify.mjs` — HTTP verifier using `node:util.parseArgs`, `cheerio`, and `serve-static` (no SPA fallback) that checks live SSR (from an empty working directory with no exported files), static export, and HTML/asset parity

## Verify end-to-end (CI)

From a clean checkout, run from the repository root:

```sh
make -C examples/docs-site verify
```

`verify` runs `install`, `build`, `test`, `export`, and `web/scripts/verify.mjs`
in strict order (even under `make -j`). `web/scripts/verify.mjs` exercises both
modes from the same `web/dist` build and checks:

- **Live SSR** (`docs-site` on `127.0.0.1:0` in an empty temporary working directory with no exported files): every route returns HTTP 200 with `Cache-Control: public`, no template markers, no `#__PB_SSR_DATA__` bootstrap payload, heading anchors, highlighted Go tokens, valid links/anchors/assets, SSR 404 without `Cache-Control: public`, outside-prefix/private/dotfile 404, bare mount normalization, malformed/traversal rejection, `POST` 405, and clean `SIGTERM` shutdown with no files written
- **Static export** (`serve-static` mounted solely under the prefix): no leaked server artifacts, the same route/link/asset/security checks, and bare prefix 404
- **Parity**: identical asset URLs, `<title>`, `<meta name="description">`, and rendered `#root` HTML between live SSR and static export for every route

## Individual commands

Run from the repository root:

```sh
make -C examples/docs-site install
make -C examples/docs-site build
make -C examples/docs-site serve
make -C examples/docs-site export
make -C examples/docs-site test
```

Override `ADDR` to change the `serve` listen address (default `127.0.0.1:8080`).
Override `BASE_URL` to target a different mount path (Vite `base`, Go
`SiteConfig.MountPath`, `prerender.Options.BaseURL`, and the verifier prefix are
all derived from it):

```sh
make -C examples/docs-site serve BASE_URL=http://127.0.0.1:8080/pbssr/
make -C examples/docs-site verify BASE_URL=https://example.com/docs/
make -C examples/docs-site verify BASE_URL=https://example.com/
```

`export` writes directly to `examples/docs-site/out/` without deleting it
first, so repeated builds exercise exporter replacement and retain prior output
if a build fails.

## Limitations

- `verify.mjs` verifies rendered HTML, assets, absence of bootstrap JSON, and
  live/static markup parity over HTTP, but does not launch a headless browser
  to run interactive hydration clicks.
- Live `pbssr.Site.SitePath` normalizes the bare mount prefix (for example
  `/pbssr`) to `/`, whereas static directory hosting under `/pbssr/` returns
  `404` for `/pbssr` without a trailing slash.

## Clean generated artifacts

```sh
make -C examples/docs-site clean
```
