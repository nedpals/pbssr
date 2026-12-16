# Quickstarts

These guides cover the five starting points for `pbssr`: a standalone `net/http` server, an existing Go application, the JavaScript runtime without SSR, rendered email, and PocketBase.

Node.js, Vite, and pnpm are build-time tools. A running Go binary renders the prebuilt bundles in Goja without starting Node or a browser. Go tests can also run against prebuilt bundles without Node, a browser, or a listening HTTP server. A project that only needs the runtime API or email rendering can skip Vite by supplying bundle bytes or a prebuilt bundle file.

The repository is pre-release. Go examples use the current module path, `github.com/nedpals/playground/pbssr`. The standalone repository and published module paths are listed in [CONTRIBUTING.md](../CONTRIBUTING.md#release-and-standalone-distribution). Local examples use `replace` directives until those packages are published; the [React + Vite Makefile](../examples/react-vite/Makefile) shows the local install order.

Toolchain versions and tested fixtures are listed in [COMPATIBILITY.md](../COMPATIBILITY.md#supported-toolchain-versions).

## Standalone `net/http` application

This quickstart builds a Vite + React 19 frontend, renders it through an in-process Go API, and serves the result with `pbssr.NewSite`. The complete runnable project is in [examples/react-vite](../examples/react-vite/README.md). The [multi-page routing recipe](routing.md) extends this setup with shared route definitions, per-route data, 404 responses, and client navigation. The [vanilla starter](../examples/vanilla/README.md) serves HTML and native forms without Node or a bundler.

Project layout:

```text
myapp/
├── go.mod
├── main.go
└── web/
    ├── index.html
    ├── package.json
    ├── tsconfig.json
    ├── vite.config.ts
    └── src/
        ├── App.tsx
        ├── entry-server.tsx
        └── main.tsx
```

Install the frontend dependencies in `web/` (`pbssr`, React, React DOM, Vite, the React plugin, and TypeScript). The repository example's [`package.json`](../examples/react-vite/web/package.json) and [`tsconfig.json`](../examples/react-vite/web/tsconfig.json) are a working reference. Configure Vite with the `pbssr/vite` plugin:

```ts
// web/vite.config.ts
import { defineConfig } from 'vite';
import react from '@vitejs/plugin-react';
import { pbssr } from 'pbssr/vite';

export default defineConfig({
  plugins: [react(), pbssr()],
});
```

```json
// web/tsconfig.json
{
  "compilerOptions": {
    "target": "ES2020",
    "module": "ESNext",
    "moduleResolution": "bundler",
    "jsx": "react-jsx",
    "strict": true,
    "skipLibCheck": true,
    "noEmit": true
  },
  "include": ["src/**/*", "vite.config.ts"]
}
```

`pbssr()` probes `src/entry-server.{tsx,ts,jsx,js}` by default. The server entry calls the Go API with a root-relative `fetch()` URL:

```tsx
// web/src/entry-server.tsx
import { defineReactServer } from 'pbssr/react-server';
import { App } from './App';

interface HelloData {
  message: string;
}

export default defineReactServer<unknown, HelloData, HelloData>({
  load: async () => {
    const response = await fetch('/api/hello');
    if (!response.ok) {
      throw new Error(`GET /api/hello returned ${response.status}`);
    }
    return (await response.json()) as HelloData;
  },
  render: (data) => <App message={data.message} />,
  // Explicit opt-in: omit `bootstrap` to keep all data out of the HTML.
  bootstrap: (data) => data,
});
```

```tsx
// web/src/App.tsx
export function App({ message }: { message: string }) {
  return (
    <main>
      <title>PBSSR quickstart</title>
      <h1>{message}</h1>
    </main>
  );
}
```

```tsx
// web/src/main.tsx
import { mountReact } from 'pbssr/react';
import { App } from './App';

mountReact<{ message: string }>((data) => (
  <App message={data?.message ?? 'Loading'} />
));
```

`defineReactServer` + `mountReact` is the canonical pair for fragment apps mounted into `<div id="root">`. Full-document apps that own `<html>` (or hydrate with a framework router) use the same server handler and `mountReactDocument` from `pbssr/react` with an explicit `shouldHydrate` check, shared `wrap`, and optional `beforeRender`/`onMounted` hooks. Omitting `bootstrap` is the safe default: no `__PB_SSR_DATA__` script is emitted. Applications with per-request state should create fresh store instances per server request and provide them through React context; keep only one browser store instance and restore sanitized handoff state before hydration.

> **Optional zero-entry setup (`reactAdapter`):** If you prefer not to maintain `src/entry-server.tsx` and `src/main.tsx` for a fragment React app, pass `ssr: { adapter: reactAdapter({ app: './src/App.tsx', load: './src/load.server.ts' }) }` from `pbssr/vite`. It generates thin virtual entries around `defineReactServer` and `mountReact` without overriding `ssr.entry`, `ssr.clientEntry`, or existing `<script type="module" src="...">` tags in `index.html`. A `reveal` CLI command (post-v0.1 with `#144`) and Svelte/Solid adapters (post-v0.1) are intentionally deferred; ejecting is just creating `src/entry-server.tsx` / `src/main.tsx` as shown above.

```html
<!-- web/index.html -->
<!doctype html>
<html lang="en">
  <head>
    <meta charset="utf-8" />
    <meta name="viewport" content="width=device-width, initial-scale=1" />
    <!--pbssr-head-->
    <title>PBSSR quickstart</title>
    <!--/pbssr-head-->
  </head>
  <body>
    <div id="root"></div>
    <script type="module" src="/src/main.tsx"></script>
  </body>
</html>
```

The Go server mounts the API and the site on one `http.ServeMux`. `fetch.AllowRoutes` grants the root-relative route used by the bundle; the handler still performs its own authorization.

```go
// main.go
package main

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"time"

	"github.com/nedpals/playground/pbssr"
	"github.com/nedpals/playground/pbssr/fetch"
)

func main() {
	api := http.NewServeMux()
	api.HandleFunc("GET /api/hello", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"message": "Hello from Go"})
	})

	allow, err := fetch.AllowRoutes("GET /api/hello")
	if err != nil {
		log.Fatal(err)
	}

	site, err := pbssr.NewSite(pbssr.SiteConfig{
		PublicDir: "./web/dist",
		Origin:    "http://localhost:8080",
		Handler:   api,
		Renderer: pbssr.Config{
			Fetch: fetch.Config{AllowFetch: allow},
		},
	})
	if err != nil {
		log.Fatal(err)
	}
	defer site.Close()

	validateCtx, cancelValidate := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancelValidate()
	if err := site.Validate(validateCtx); err != nil {
		log.Fatal(err)
	}

	mux := http.NewServeMux()
	mux.Handle("/api/", api)
	mux.Handle("/", site)

	server := &http.Server{
		Addr:              "127.0.0.1:8080",
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       time.Minute,
	}
	stopping, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	go func() {
		<-stopping.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = server.Shutdown(shutdownCtx)
	}()

	log.Printf("listening on http://%s", server.Addr)
	if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
}
```

Build the frontend, then run the Go server:

```sh
cd web
pnpm install
pnpm run build
cd ..
go run .
```

Open <http://localhost:8080>. The built output is split into `web/dist/client/` for public assets and `web/dist/server/` for the private ES2020 bundle, template, manifest, and source maps. `NewSite` serves only the client directory and reads the template from the manifest's effective generation.

For live development with Vite HMR and Node-side SSR, the [React + Vite starter](../examples/react-vite/README.md) includes `make dev`, an API proxy, and a `dev.mode: 'native'` alternative that rebuilds the Goja bundle from Vite. See [Vite dev (Node) vs production (Goja)](../DOCS.md#vite-dev-node-vs-production-goja) for the capability differences between Node and Goja.

What is not included: `NewSite` does not configure authentication or CSRF protection for your API, and it does not host a separate Node server. Add those in your application middleware. See [deployment recipes](deployment.md) for timeouts, embedded assets, containers, and multiple sites.

## Add PBSSR to an existing Go application

An existing application has two mounting choices.

Use `pbssr.NewSite` with `MountPath` when PBSSR should serve a complete frontend under a path prefix, including its assets and fallback shell. Build that frontend with Vite's matching `base` setting:

```ts
// console/vite.config.ts
import { defineConfig } from 'vite';
import react from '@vitejs/plugin-react';
import { pbssr } from 'pbssr/vite';

export default defineConfig({
  base: '/console/',
  plugins: [react(), pbssr()],
});
```

```go
package app

import (
	"net/http"

	"github.com/nedpals/playground/pbssr"
	"github.com/nedpals/playground/pbssr/fetch"
)

func mountConsole(mux *http.ServeMux, api http.Handler) (*pbssr.Site, error) {
	allow, err := fetch.AllowRoutes("GET /api/console/summary")
	if err != nil {
		return nil, err
	}
	console, err := pbssr.NewSite(pbssr.SiteConfig{
		MountPath: "/console",
		PublicDir: "./console/dist",
		Origin:    "https://example.com",
		Handler:   api,
		Renderer: pbssr.Config{
			Fetch: fetch.Config{AllowFetch: allow},
		},
	})
	if err != nil {
		return nil, err
	}
	mux.Handle("/console/", console)
	return console, nil
}
```

The console build sees the public path, such as `/console/settings`, in `request.url`. Its SSR entry can still request `/api/console/summary` at the origin root, and the Go API handler authorizes that request. Keep the returned `*pbssr.Site` to call `Close` during shutdown.

Use `pbssr.Handler` when the existing application already serves its static assets and you want SSR only on one route prefix. The handler does not inject a template or serve static files. Supply `context.template` in `Options` if the bundle expects one, or make the bundle return a complete HTML `Response`.

```go
package app

import (
	"io/fs"
	"net/http"

	"github.com/nedpals/playground/pbssr"
	"github.com/nedpals/playground/pbssr/fetch"
	"github.com/nedpals/playground/pbssr/runtime"
)

func mountPages(mux *http.ServeMux, distFS fs.FS, api http.Handler, template string) (*pbssr.Renderer, error) {
	allow, err := fetch.AllowRoutes("GET /api/summary")
	if err != nil {
		return nil, err
	}
	renderer := pbssr.New(pbssr.Config{
		Runtime: runtime.Config{
			Bundle: runtime.BundleFS(distFS, "server/ssr/entry-server.cjs"),
		},
		Fetch: fetch.Config{Handler: api, AllowFetch: allow},
	})
	mux.Handle("/pages/", pbssr.Handler(renderer, pbssr.HandlerOptions{
		Origin: "https://example.com",
		Options: func(*http.Request) (pbssr.FetchOptions, error) {
			return pbssr.FetchOptions{
				Policy:  pbssr.RenderPolicy{Visibility: pbssr.Private},
				Context: map[string]any{"template": template},
			}, nil
		},
	}))
	return renderer, nil
}
```

Keep the server bundle and its source maps outside the public static directory. `pbssr.Handler` returns generic HTTP errors for render failures unless you configure `OnError` or `Fallback`. See [single-route adapter](../DOCS.md#single-route-adapter-pbssrhandler) and [page handlers](../DOCS.md#page-handlers-and-frontend-mounts).

## Runtime-only JavaScript

Use `pbssr/runtime` when Go needs to call JavaScript functions without HTML, a template, or an HTTP server. Build a JavaScript or TypeScript library with the `library` target of `pbssr()` from `pbssr/vite` or provide a prebuilt ES2020 IIFE bundle. The bundle exposes functions on a global object chosen by `globalName`.

```ts
// vite.config.ts
import { defineConfig } from 'vite';
import { pbssr } from 'pbssr/vite';

export default defineConfig({
  plugins: [
    pbssr({
      library: {
        entry: 'src/entry-library.ts',           // or default probe src/entry-library.*
        globalName: '__MY_LIB__',
        requires: ['web.url', 'web.encoding'],
      },
    }),
  ],
});
```

```ts
// src/index.ts
export function summarize(nums: number[], rel: string): { total: number; url: string } {
  const total = nums.reduce((sum, value) => sum + value, 0);
  const encoded = new TextDecoder().decode(new TextEncoder().encode(String(total)));
  return { total: Number(encoded), url: new URL(rel, 'https://example.test/base/').href };
}

export async function greet(name: string): Promise<string> {
  return `Hello, ${name}`;
}
```

`pnpm run build` writes `dist/server/library/entry-library.cjs`, a private source map, and a `kind: "library"` manifest at `dist/server/library/pbssr-manifest.json`. It does not create `index.html` or client assets. Validate the bundle in Goja with `pbssr-check -dir ./dist -target library`; see [testing](testing.md#frontend-developers) for the CLI invocation and flags.

Call exported functions from Go with the matching `GlobalName`. Direct runtime calls use a fresh VM by default.

```go
package main

import (
	"context"
	"fmt"
	"log"

	"github.com/nedpals/playground/pbssr/runtime"
)

type Summary struct {
	Total int    `json:"total"`
	URL   string `json:"url"`
}

func main() {
	ctx := context.Background()
	rt := runtime.New(runtime.Config{
		Bundle:     runtime.BundleFile("dist/server/library/entry-library.cjs"),
		GlobalName: "__MY_LIB__",
	})
	defer rt.Close()

	if err := rt.Validate(ctx); err != nil {
		log.Fatal(err)
	}

	summary, err := runtime.Call[Summary](rt, ctx, "summarize", []int{3, 7, 11}, "items")
	if err != nil {
		log.Fatal(err)
	}
	greeting, err := runtime.Call[string](rt, ctx, "greet", "Goja")
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("%s %s\n", greeting, summary.URL)
}
```

`runtime.CallWithOptions`, `Invoke`, `InvokeWithOptions`, `CallBytes`, and `CallBytesWithOptions` cover typed JSON results, side-effect calls, and binary results. Pass `runtime.CallOptions{AllowPooledVM: true}` only for a stateless workload you have audited for retained JavaScript state; `runtime.BundleBytes` and `runtime.BundleFS` load bundles from memory or an `embed.FS`. See [Go runtime API](../DOCS.md#go-runtime-api) and [extension authoring](extensions.md) for custom modules.

## Email rendering

`pbssr/email` renders React Email or JavaScript templates in fresh Goja VMs and returns an `email.Message` with `Subject`, `HTML`, and `Text`. The application owns delivery.

Configure an email target with `pbssr()` from `pbssr/vite` (co-host it with `ssr: true` or run it standalone without requiring `index.html`):

```ts
// vite.config.ts
import { defineConfig } from 'vite';
import { pbssr } from 'pbssr/vite';

export default defineConfig({
  plugins: [pbssr({ ssr: true, email: true })],
  // Standalone email build: plugins: [pbssr({ email: true })],
});
```

```tsx
// src/entry-email.tsx
import { Body, Head, Html, Text } from 'react-email';
import { defineEmails } from 'pbssr/email';

export default defineEmails({
  welcome: {
    component: ({ name }: { name: string }) => (
      <Html>
        <Head />
        <Body>
          <Text>Hello {name}</Text>
        </Body>
      </Html>
    ),
    subject: ({ name }) => `Welcome, ${name}`,
    previewProps: { name: 'Ada' },
  },
});
```

`pnpm run build` writes `dist/server/email/entry-email.cjs` and an `email` manifest at `dist/server/email/pbssr-manifest.json`; no `index.html` is required when only email/library targets are enabled. During `vite dev`, an enabled email target also serves a template gallery at `/__emails` (or `email.preview` base; `preview: false` disables it). The preview runs in Node during development.

Render templates from Go through an `email.Renderer`. `email.New` reads `server/email/pbssr-manifest.json` under `FS`/`Dir` (using its entry, global, generation path, and validated `requires`) and falls back to `server/email/entry-email.cjs` when no manifest exists; explicit `Runtime.Bundle`, `BundleBytes`, and `BundlePath` overrides still win.

```go
package main

import (
	"context"
	"fmt"
	"log"

	"github.com/nedpals/playground/pbssr/email"
)

type WelcomeProps struct {
	Name string `json:"name"`
}

var welcomeEmail = email.NewTemplate[WelcomeProps]("welcome")

func main() {
	ctx := context.Background()
	renderer := email.New(email.Config{Dir: "./dist"})
	defer renderer.Close()

	if err := renderer.ValidateTemplates(ctx, welcomeEmail.Name); err != nil {
		log.Fatal(err)
	}
	msg, err := welcomeEmail.Render(ctx, renderer, WelcomeProps{Name: "Ada"})
	if err != nil {
		log.Fatal(err)
	}
	if msg.Subject == "" {
		msg.Subject = "Welcome" // application-owned fallback
	}
	fmt.Printf("%s\n%s\n%s\n", msg.Subject, msg.Text, msg.HTML)
}
```

Build the email bundle before `go test` or deployment. Go tests can render the built bundle or an in-memory fixture without Node, SMTP, or a listening socket. `email.Message` is not an RFC 5322 message: recipients, sender, headers, MIME encoding, and delivery stay in your application. The [email guide](email.md) and [offline delivery examples](../examples/email-delivery/README.md) show standard-library MIME, `go-mail`, PocketBase mailer, and Resend recipes; [testing](testing.md#email-helpers) covers `emailtest`.

## PocketBase

`pbssr/pocketbase` is a separate Go module that adapts `pbssr` to PocketBase's router and lifecycle. It is not part of the core module.

```go
package main

import (
	"log"
	"time"

	"github.com/nedpals/playground/pbssr"
	"github.com/nedpals/playground/pbssr/fetch"
	pbadapter "github.com/nedpals/playground/pbssr/pocketbase"
	"github.com/pocketbase/pocketbase"
)

func main() {
	app := pocketbase.New()

	allow, err := fetch.AllowRoutes("GET /api/collections/posts/records")
	if err != nil {
		log.Fatal(err)
	}
	pbadapter.RegisterSite(app, pbadapter.SiteConfig{
		PublicDir: "./web/dist",
		Warmup:    2,
		Cache: &pbssr.CacheConfig{
			TTL:                  30 * time.Second,
			StaleWhileRevalidate: 2 * time.Minute,
		},
		InvalidateCollections: []string{"posts"},
		Renderer: pbssr.Config{
			Fetch: fetch.Config{AllowFetch: allow},
		},
	})

	if err := app.Start(); err != nil {
		log.Fatal(err)
	}
}
```

`RegisterSite` reads the same split `dist/` layout as `NewSite`, serves `dist/client/`, and keeps `dist/server/` private. In development it reloads the build from disk and disables caching. In production it uses a fixed bundle, uses PocketBase's Application URL as the origin when no origin is configured, and renders authenticated requests in a fresh VM. Register PocketBase API routes before calling `RegisterSite`; a conflicting catch-all logs a warning and skips the root site.

The example grants one PocketBase API route to `fetch()` through `SiteConfig.Renderer.Fetch.AllowFetch`. PocketBase's router still applies its collection rules and authentication middleware to that request. Events from `InvalidateCollections` purge the site cache after successful record changes.

Use `SiteConfig.Routes` with `site.Handle` for page routes that need Go-side checks before rendering, and register each frontend build separately with `MountPath` for multiple frontends. See [PocketBase integration](../DOCS.md#pocketbase-integration) and [multiple mounts](deployment.md#multiple-mounts).

For email through PocketBase's mail client, use `pbadapter.NewMailer` from the same adapter module. The [email guide](email.md#pocketbase-mailer-recipe-v0404) covers the mailer mapping and offline test setup.

## Next steps

- [Multi-page routing recipe](routing.md): shared route definitions, per-route server loaders, titles, a 404 status, and client navigation in a runnable React + Vite example.
- [Testing guide](testing.md): Go `httptest` patterns, SSR, Fetch, email, and runtime helpers, frontend tests, `pbssr-check`, and security and contributor checks.
- [Deployment recipes](deployment.md): embedded binaries, Docker build stages, ARM builds, and multiple mounts.
- [Compatibility and limits](../COMPATIBILITY.md): supported versions, tested fixtures, and capabilities that remain partial or unsupported.
- [Documentation index](../README.md#documentation): full Go, PocketBase, Vite, streaming, caching, and Web API reference.
