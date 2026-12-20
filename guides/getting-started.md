# Get started with SSR

This walkthrough builds a React 19 and Vite frontend and serves it from a Go `net/http` server. At runtime, Goja renders your React tree inside the Go process, dispatches `fetch('/api/hello')` directly to your Go handler with no TCP hop, and runs with zero Node process. Go examples use the canonical module path `github.com/nedpals/pbssr`. The npm package is published; the Go modules do not yet have tagged releases, so the examples use the repository checkout.

**Prerequisites:** Go 1.27 or later, Node.js 20 or later (Node 24 in repository CI), and pnpm 11.9.0. See [compatibility](compatibility.md) for tested toolchain and framework versions.

If you want to run PBSSR without Node or a frontend build step first, try the [plain JavaScript starter](../examples/vanilla/README.md). The complete project for this walkthrough is in [examples/react-vite](../examples/react-vite/README.md).

## 1. Project layout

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

Install the frontend packages in `web/`: `@nedpals/pbssr`, `react`, `react-dom`, `vite`, `@vitejs/plugin-react`, and `typescript`. The starter's [`package.json`](../examples/react-vite/web/package.json) and [`tsconfig.json`](../examples/react-vite/web/tsconfig.json) provide a working setup.

## 2. Configure Vite

Add `pbssr()` from `@nedpals/pbssr/vite` alongside the React plugin:

```ts
// web/vite.config.ts
import { defineConfig } from 'vite';
import react from '@vitejs/plugin-react';
import { pbssr } from '@nedpals/pbssr/vite';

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

`pbssr()` enables the SSR target by default and looks for `src/entry-server.{tsx,ts,jsx,js}`.

## 3. Write the template, server entry, and client entry

Create `web/index.html` with a `#root` container and an optional `<!--pbssr-head-->...<!--/pbssr-head-->` block so SSR replaces fallback head tags cleanly:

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

The server entry calls the Go API through a root-relative `fetch()` URL and returns the React tree through `defineReactServer`:

```tsx
// web/src/entry-server.tsx
import { defineReactServer } from '@nedpals/pbssr/react-server';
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
  // Explicit opt-in: omit `bootstrap` to keep loaded data out of the HTML.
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
import { mountReact } from '@nedpals/pbssr/react';
import { App } from './App';

mountReact<{ message: string }>((data) => (
  <App message={data?.message ?? 'Loading'} />
));
```

`defineReactServer` and `mountReact` are the standard pair for fragment apps mounted into `<div id="root">`. Omitting `bootstrap` emits no `__PB_SSR_DATA__` script. For apps that own the entire `<html>` document (such as TanStack Router), see [document rendering and hydration](frontend/rendering-and-hydration.md) and the [TanStack Router guide](frontend/tanstack-router.md).

## Optional: skip manual entry files with `reactAdapter`

The explicit `entry-server.tsx` and `main.tsx` files above are the canonical path and keep every request and hydration detail visible. For a simple fragment app, `@nedpals/pbssr/vite` also exports `reactAdapter`, which generates thin virtual entries around `defineReactServer` and `mountReact`:

```ts
// web/vite.config.ts
import { defineConfig } from 'vite';
import react from '@vitejs/plugin-react';
import { pbssr, reactAdapter } from '@nedpals/pbssr/vite';

export default defineConfig({
  plugins: [
    react(),
    pbssr({
      ssr: {
        adapter: reactAdapter({
          app: './src/App.tsx',
          load: './src/load.server.ts', // optional; kept out of the browser bundle
        }),
      },
    }),
  ],
});
```

The adapter accepts a default or named `App` export and an optional server-only loader that returns `{ data?, bootstrap?, head?, response? }`. To eject to the explicit files at any time, remove the `adapter` option and create `src/entry-server.tsx` and `src/main.tsx` directly; explicit entries take precedence over adapter entries. See [`reactAdapter`](frontend/vite.md#optional-reactadapter) for the complete load and bootstrap contract.

## 4. Serve the app from Go

Mount the API and the PBSSR site on one `http.ServeMux`. `fetch.AllowRoutes` grants the root-relative route used by the bundle; your Go handler still owns authentication and authorization.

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

	"github.com/nedpals/pbssr"
	"github.com/nedpals/pbssr/fetch"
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

## 5. Build and run

The complete [React + Vite starter](../examples/react-vite/README.md) wraps the build in a Makefile. From the repository root:

```sh
make -C examples/react-vite dev         # Go server + Vite dev in Node SSR mode
make -C examples/react-vite dev-native  # Go server + Vite watcher publishing Goja builds
make -C examples/react-vite check       # smoke-test web/dist in Goja against fixtures.json
make -C examples/react-vite build       # typecheck/build web, run the Goja check, build the embedded binary
```

`make -C examples/react-vite build` runs the frontend typecheck and build, verifies the built bundle with `pbssr-check`, then compiles a CGO-free `react-vite` binary with `web/dist` embedded. Copy the binary anywhere and run it without Node or a `web/dist` folder on disk:

```sh
cp examples/react-vite/react-vite /tmp/react-vite
cd /tmp
./react-vite
```

Open <http://localhost:8080>. Pass `-dev` when you want the Go server to reload on-disk files from `web/dist` during development. Vite splits the output into `web/dist/client/` for public browser assets and `web/dist/server/ssr/` for the private ES2020 bundle, template copy, manifest, and source map. `NewSite` serves only the client directory and rejects HTTP requests to `/server/...` with 404.

If you are following the minimal walkthrough above without the starter Makefile, build the frontend with `cd web && pnpm install && pnpm run build`, then run the Go server from the project directory with `go run .`. To embed the build in production, pass an `fs.Sub` tree over `//go:embed all:web/dist` as `PublicFS` instead of `PublicDir`; see [Deploy a PBSSR application](deployment.md#2-embed-dist-in-a-static-go-binary) for the embedding pattern.

For live development with Vite HMR, `make -C examples/react-vite dev` runs Vite's Node SSR middleware with an `/api` proxy, while `make -C examples/react-vite dev-native` rebuilds the Goja bundle on save with `dev: { mode: 'native' }`. See [Node dev mode vs production Goja](frontend/vite.md#node-dev-mode-vs-production-goja) for capability differences between the two modes.

`NewSite` does not add authentication or CSRF protection to your API; keep those in your Go middleware.

## Next steps

- [React + Vite starter](../examples/react-vite/README.md) for the complete single-binary `net/http` project with development, Goja smoke checks, and browser regression tests.
- [PocketBase + React starter](../examples/pocketbase-react/README.md) for a seeded PocketBase collection, Goja-rendered list and detail pages, per-record Open Graph tags, and record-hook cache invalidation in one embedded binary.
- [Add multi-page routing](frontend/routing.md) for shared routes, per-route data, 404s, and client navigation.
- [Host with `net/http`](hosting/net-http.md) to mount PBSSR under a path prefix or on a single route in an existing Go app.
- [Host with PocketBase](hosting/pocketbase.md) if your backend is PocketBase.
- [Deploy a PBSSR application](deployment.md) to embed `web/dist` into a single static binary or container image.
