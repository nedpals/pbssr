# Export a static site

`github.com/nedpals/pbssr/prerender` renders selected routes from a `*pbssr.Site` at build time and includes its public browser assets.

- Live serving keeps `*pbssr.Site` behind `net/http` and renders requests on demand.
- `prerender.Export` stages the files, then publishes a directory you can deploy to a static host.
- `prerender.Generate` passes each file to a Go callback for packaging or publishing.

## Export routes with `prerender.Export`

Create a `*pbssr.Site` with caching and streaming disabled, then pass it to `prerender.Export`. You keep ownership of `site` and close or shut it down after `Export` returns.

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

Build the frontend first. If you deploy under `/pbssr/`, use that same prefix in Vite's `base`, `SiteConfig.MountPath`, and `prerender.Options.BaseURL`. A route such as `/guides/getting-started/` then renders at `https://example.com/pbssr/guides/getting-started/` and writes to `guides/getting-started/index.html`. Create the parent directory of `Destination` before calling `Export`.

Pick routes and build-time data intended for public hosting. Each route must return an uncompressed `200` `text/html` response with an explicit `Cache-Control: public` header. Ordinary links work between exported pages, while browser-side loaders still need an endpoint the browser can reach after deployment.

`Export` sets the published root directory to mode `0755` on Unix. To reuse a per-request callback from your live server, pass it as `prerender.Options.Options`.

For validation rules, ownership marker checks, locking, replacement semantics, and cancellation, read [GoDoc for `pbssr/prerender`](https://pkg.go.dev/github.com/nedpals/pbssr/prerender) (or run `go doc ./prerender` from a checkout).

## Stream entries with `prerender.Generate`

Use `prerender.Generate` to feed a ZIP archive, an object store, or another destination. The callback receives one file at a time. Your code decides what to publish if generation stops with an error. Run `go doc ./prerender Generate` from a checkout for the callback contract. [GoDoc and ZIP example](https://pkg.go.dev/github.com/nedpals/pbssr/prerender#Generate)

## Run the docs-site example

Run the docs-site verification from the repository root. It compares live SSR with the static export under `/pbssr/`.

```sh
make -C examples/docs-site verify
```

See the [docs-site README](../../examples/docs-site/README.md) for `serve`, `export`, and `BASE_URL` overrides. Running `verify` requires `go`, `node`, `pnpm`, and `make` matching [Compatibility and limits](../compatibility.md#toolchains-and-support).

## Next steps

- [Host with `net/http`](net-http.md) for `pbssr.NewSite`, `MountPath`, and `SiteConfig.Options`.
- [Deploy a PBSSR application](../deployment.md) for dynamic single-binary Go hosting.
