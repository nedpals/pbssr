# Static export

`github.com/nedpals/pbssr/prerender` renders selected routes from a `*pbssr.Site` and collects public client assets from the same build. `prerender.Export` publishes them to a directory. Use `prerender.Generate` to package or publish the files through a callback.

## Configure the Site

You own the `*pbssr.Site`. Pass the public origin, normalized mount path, and built `web/dist` directory with caching and streaming disabled. The same `Site` can also serve live SSR over `net/http`.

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

- Each route must return an uncompressed HTTP `200` `text/html` response with an explicit `Cache-Control: public` header (for example, `public, max-age=300`) and no redirects, cookies, private or request-dependent headers, or `Content-Encoding` other than `identity`.
- `BaseURL` must be an absolute `http://` or `https://` URL matching the site mount path, such as `https://example.com/pbssr/`.
- `Routes` must list canonical, site-relative, slash-terminated directories such as `/` or `/guides/static-export/`.
- `prerender.Options.Options` is optional and reuses `SiteConfig.Options` if your app builds per-request `pbssr.FetchOptions`.
- `Destination` contains the generated pages and public client assets.

For the full contract on validation, destination ownership, locking, replacement, and cancellation, run `go doc github.com/nedpals/pbssr/prerender` from the repository root.

## Serving under a subpath

Mount the exported directory at `/pbssr/` on a static host that serves `index.html` for directory URLs. Vite's `base: '/pbssr/'` and the app's links use the same prefix, so you can open `/pbssr/guides/static-export/` directly.

Unknown routes under `/pbssr/` and paths outside the prefix return `404`. See [Getting started](/getting-started/) to run the verifier.
