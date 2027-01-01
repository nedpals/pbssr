# Overview

This site renders Markdown documentation through `pbssr`, builds the client and Goja server bundle with Vite, and exports static HTML directories mounted at `/pbssr/`.

One file — `web/src/content/docs.json` — defines every document in the site. The React sidebar reads it for navigation, and the Go exporter embeds it to supply `prerender.Options.Routes`.

## How it works

1. Vite builds client assets with `base: '/pbssr/'` and emits the Goja SSR bundle under `web/dist/server/ssr/`.
2. The Go command constructs a `pbssr.Site` with `Cache: nil` and `Stream: false`.
3. `prerender.Export` renders each slash-terminated route into a directory containing `index.html` alongside the public client assets.
4. Any static file server can mount the exported folder at `/pbssr/` with no Go process or Node runtime at serving time.

> Note: Markdown parsing and Go syntax highlighting are app-local modules in `web/src/lib/`. They require no external runtime dependencies and produce identical markup in Goja and in browsers.

## Where to go next

- Follow [Getting started](/getting-started/) to build and export the sample site from the repository root.
- Read [Static export](/guides/static-export/) for the `pbssr.Site` and `prerender.Export` contract.
- Check [Authoring docs](/guides/authoring/) to add pages or adjust navigation.
