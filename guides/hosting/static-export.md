# Export a static site

Use `github.com/nedpals/pbssr/prerender` to render an explicit list of routes at build time. The resulting directory contains the generated HTML and browser assets and can be served by a static host.

## Export routes with `prerender.Export`

Create a `*pbssr.Site` with caching and streaming disabled, then pass it to `prerender.Export`. The caller keeps ownership of `site` and closes or shuts it down after `Export` returns.

```go
package main

import (
	"context"
	"log"

	"github.com/nedpals/pbssr"
	"github.com/nedpals/pbssr/prerender"
)

func main() {
	site, err := pbssr.NewSite(pbssr.SiteConfig{
		MountPath: "/pbssr",
		PublicDir: "./web/dist",
		Origin:    "https://example.com",
		Stream:    false,
		Cache:     nil,
	})
	if err != nil {
		log.Fatal(err)
	}
	defer site.Close()

	err = prerender.Export(context.Background(), site, prerender.Options{
		BaseURL: "https://example.com/pbssr/",
		Routes: []string{
			"/",
			"/guides/getting-started/",
		},
		Destination: "./dist-static",
	})
	if err != nil {
		log.Fatal(err)
	}
}
```

## Build and publish

Build the frontend first. For a site deployed under `/pbssr/`, use that prefix in Vite's `base`, the site's mount, and the deployment URL. The route `/guides/getting-started/` then renders at `https://example.com/pbssr/guides/getting-started/` and exports as `guides/getting-started/index.html`. The destination's parent directory must already exist.

Choose pages and build-time data intended for public delivery. Each exported route must return an uncompressed `200` HTML response with `Cache-Control: public` (no redirects, cookies, private/request-dependent headers, or `Content-Encoding` other than `identity`). Ordinary links work between exported pages. Browser-side loaders still need a data source accessible from the browser after deployment.

The published destination directory is created readable and traversable (`0755` on Unix). If you share a per-request callback with the live site, pass it as `prerender.Options.Options` so it runs for each exported page.

For the authoritative contract on validation rules, error handling, and cancellation, see [GoDoc for `pbssr/prerender`](https://pkg.go.dev/github.com/nedpals/pbssr/prerender).

## Stream entries with `prerender.Generate`

Use `prerender.Generate` to send generated HTML and public assets directly to a ZIP archive, object store, or custom publisher. The callback receives one file at a time, and the caller controls when to publish the result. [GoDoc and ZIP example](https://pkg.go.dev/github.com/nedpals/pbssr/prerender#Generate)

## Run the docs-site example

The repository includes a static-export example at [`examples/docs-site/`](../../examples/docs-site/) configured under `/pbssr/`. From the repository root, run:

```sh
make -C examples/docs-site verify
```

Running that target requires `go`, `node`, `pnpm`, and `make` matching the toolchain versions in [Compatibility and limits](../compatibility.md#toolchains-and-support).

## Next steps

- [Host with `net/http`](net-http.md) for `pbssr.NewSite`, `MountPath`, and `SiteConfig.Options`.
- [Deploy a PBSSR application](../deployment.md) for dynamic single-binary Go hosting.
