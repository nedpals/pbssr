# Static export

The `github.com/nedpals/pbssr/prerender` package renders a curated list of routes through an existing `*pbssr.Site` and writes static HTML directories plus public client assets to disk.

## Configure the Site

The caller owns the `*pbssr.Site`. Pass the public origin, normalized mount path, and built `web/dist` directory with both response caching and streaming disabled (the same configuration also serves live SSR requests directly via `net/http`):

```go title="main.go"
package main

import (
	"context"
	"log"
	"net/http"
	"time"

	"github.com/nedpals/pbssr"
	"github.com/nedpals/pbssr/prerender"
)

func exportDocs(ctx context.Context, distDir, outDir string, routes []string) error {
	site, err := pbssr.NewSite(pbssr.SiteConfig{
		MountPath: "/pbssr",
		PublicDir: distDir,
		Origin:    "https://example.com",
		Dev:       false,
		Cache:     nil,   // response cache disabled
		Stream:    false, // streaming disabled
		OnError: func(req *http.Request, err error) {
			log.Printf("SSR %s: %v", req.URL.Path, err)
		},
	})
	if err != nil {
		return err
	}
	defer func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = site.Shutdown(shutdownCtx)
	}()

	return prerender.Export(ctx, site, prerender.Options{
		BaseURL:     "https://example.com/pbssr/",
		Routes:      routes,
		Destination: outDir,
	})
}
```

## Contract rules

- Each exported route must return an uncompressed HTTP `200` HTML response with an explicit `Cache-Control: public` header (for example, `public, max-age=300`) and no redirects, cookies, private/request-dependent headers, or `Content-Encoding` other than `identity`.
- `BaseURL` must be an absolute `http://` or `https://` URL including the site mount path, such as `https://example.com/pbssr/`.
- `Routes` must be canonical, site-relative, slash-terminated directories such as `/` or `/guides/static-export/`.
- `Options` on `prerender.Options` is optional and reuses `SiteConfig.Options` when your app builds per-request `pbssr.FetchOptions`.
- Only public client assets and rendered HTML files are written to `Destination`; server bundles stay out of the export.

## Serving under a subpath

Mount the exported directory directly at `/pbssr/` on any static host. Because Vite compiles asset URLs with `base: '/pbssr/'` and the app prefixes internal links with the same base path, direct loads of nested pages like `/pbssr/guides/static-export/` work without rewrites or a fallback shell.

Unknown routes under `/pbssr/` and paths outside the prefix return HTTP `404`. See [Getting started](/getting-started/) for the verification script that enforces this contract.
