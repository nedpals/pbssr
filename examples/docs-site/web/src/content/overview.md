# Overview

This site renders Markdown docs with `pbssr`. One Vite build (`web/dist`) and one `*pbssr.Site` setup run under `/pbssr/` either as a live `net/http` server or as static HTML exported by `prerender.Export`.

`web/src/content/docs.json` lists every page for both the React sidebar and the export route list.

## How it works

1. Vite builds client assets with `base: '/pbssr/'` and writes the Goja SSR bundle to `web/dist/server/ssr/`.
2. The Go binary creates one `*pbssr.Site` with caching and streaming disabled (the `SiteConfig` defaults).
3. `docs-site serve` handles live SSR requests and client assets over `net/http`.
4. `docs-site export` passes the manifest routes to `prerender.Export` to write one `index.html` per route plus public client assets.

> Note: `web/docs-plugin.mjs` parses Markdown and highlights code at build time in Node, so Goja and browsers render the same compiled data without shipping a runtime parser.

## Where to go next

- Follow [Getting started](/getting-started/) to build, serve, and export the site from the repository root.
- Read [Static export](/guides/static-export/) for `prerender.Export` setup and how it differs from `prerender.Generate`.
- Check [Authoring docs](/guides/authoring/) to add pages or edit navigation.
