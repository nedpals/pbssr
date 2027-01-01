# Overview

This site renders Markdown documentation through `pbssr`, builds the client and Goja server bundle with Vite, and supports either live SSR over `net/http` or optional static HTML export under `/pbssr/`.

`web/src/content/docs.json` defines every document in the site. The React sidebar reads it for navigation, and the `export` command reads it for prerender routes.

## How it works

1. Vite builds client assets with `base: '/pbssr/'` and emits the Goja SSR bundle under `web/dist/server/ssr/`.
2. The Go command configures the same `*pbssr.Site` (with `Cache: nil` and `Stream: false`) for both live serving and static export.
3. `docs-site serve` serves live SSR pages and assets over `net/http` from `web/dist`.
4. `docs-site export` calls `prerender.Export` to write an `index.html` for each route alongside the public client assets.

> Note: Markdown parsing and syntax highlighting run at build time in Node via Vite (`web/docs-plugin.mjs`) using `remark`/`rehype`, so Goja and browsers render the exact same compiled document data with no runtime parser bundle.

## Where to go next

- Follow [Getting started](/getting-started/) to build and export the sample site from the repository root.
- Read [Static export](/guides/static-export/) for the `pbssr.Site` and `prerender.Export` contract.
- Check [Authoring docs](/guides/authoring/) to add pages or adjust navigation.
