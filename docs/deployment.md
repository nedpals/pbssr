# Deployment recipes

These recipes cover packaging a built `pbssr` application: embedding `dist/` in the Go binary, a multi-stage Docker build, Linux ARM targets, and serving more than one frontend from one process. They assume the Vite build has already produced the canonical per-target layout under `dist/client/` and `dist/server/<target>/` as described in the [standalone quickstart](getting-started.md#standalone-nethttp-application).

For the runtime limits, origin rules, and security responsibilities that apply in production, see [host deadlines and memory](../DOCS.md#host-deadlines-memory-and-admission), [canonical origin and trusted proxies](../DOCS.md#canonical-origin-and-trusted-proxies), and the [developer security guide](security.md). The [compatibility report](../COMPATIBILITY.md#versioned-compatibility-report) records which versions and fixtures have been exercised.

## Check the bundle before packaging

Run `pbssr-check` against the production build in CI or before `docker build` / `go build`. It executes the compiled bundle in Goja and fails on manifest, syntax, capability, status, or render errors.

```sh
# From pbssr/ in this repository:
go run ./cmd/pbssr-check -dir ../myapp/web/dist -fixture ../myapp/fixtures.json
```

The CLI reads the requested target manifest (`server/ssr/pbssr-manifest.json`, `server/email/pbssr-manifest.json`, or `server/library/pbssr-manifest.json`). With no `-target`, it auto-detects a single target manifest (preferring SSR when a co-hosted build has multiple targets); pass `-target ssr|email|library` to choose explicitly. For SSR it loads the template and renders the default `http://127.0.0.1/` URL unless `-url` is given. Fixture data is only for in-process `GET`/`HEAD` subrequests; outbound Fetch is denied by the CLI. See [testing](testing.md#frontend-developers) for the fixture schema and flags.

Keep `dist/server/`, all target manifests, source maps, and `.pbssr-generations/` directories out of public static directories and container health checks. `pbssr.Site` serves only the SSR manifest's `clientDir` and treats every path under `server/` as private (HTTP 404), including `/server/ssr/.pbssr-generations/<id>/...` and `/server/email/...`. Caller-supplied filesystems such as `embed.FS` are trusted inputs: control who can change `dist/` before it enters the image or binary.

## Embed the build in a Go binary

Use `//go:embed` with `all:` so hidden generation directories such as `dist/server/ssr/.pbssr-generations/` are included. Convert the embedded tree to an `fs.FS` rooted at the build directory and pass it as `PublicFS`. In production, leave `Dev` false; embedded builds are fixed at startup.

```go
// main.go
package main

import (
	"embed"
	"encoding/json"
	"io/fs"
	"log"
	"net/http"
	"time"

	"github.com/nedpals/playground/pbssr"
	"github.com/nedpals/playground/pbssr/fetch"
)

//go:embed all:web/dist
var embedded embed.FS

func main() {
	distFS, err := fs.Sub(embedded, "web/dist")
	if err != nil {
		log.Fatal(err)
	}

	api := http.NewServeMux()
	api.HandleFunc("GET /api/hello", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"message": "Hello from embedded Go"})
	})
	allow, err := fetch.AllowRoutes("GET /api/hello")
	if err != nil {
		log.Fatal(err)
	}

	site, err := pbssr.NewSite(pbssr.SiteConfig{
		PublicFS: distFS,
		Origin:   "https://example.com",
		Handler:  api,
		Renderer: pbssr.Config{
			Fetch: fetch.Config{AllowFetch: allow},
		},
	})
	if err != nil {
		log.Fatal(err)
	}
	defer site.Close()

	mux := http.NewServeMux()
	mux.Handle("/api/", api)
	mux.Handle("/", site)

	server := &http.Server{
		Addr:              ":8080",
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       time.Minute,
	}
	log.Fatal(server.ListenAndServe())
}
```

`//go:embed all:web/dist` includes the private target bundles, manifests, and source maps in the binary. `NewSite` reads `server/ssr/pbssr-manifest.json` and serves only client assets over HTTP. The same embedding pattern works with `runtime.BundleFS(distFS, "server/library/entry-library.cjs")` for runtime-only bundles and `email.Config{FS: distFS}` (manifest-driven from `server/email/pbssr-manifest.json`) or `email.Config{Runtime: runtime.Config{Bundle: runtime.BundleFS(distFS, "server/email/entry-email.cjs")}}` for explicit email bundle selection.

Build a CGO-free static binary that carries Go's timezone database for Go-backed `Intl` timezones on minimal images:

```sh
CGO_ENABLED=0 go build -tags timetzdata -trimpath -ldflags='-s -w' -o app .
```

`-tags timetzdata` embeds the `time/tzdata` database so `Intl.DateTimeFormat` can load IANA zones without `/usr/share/zoneinfo` in the container. Leave CGO disabled unless another dependency requires it; the core, PocketBase adapter, Node compatibility, and runtime helpers are pure Go. Run the binary from a directory that does not contain `web/dist` to confirm the assets are embedded.

## Docker multi-stage build

This recipe uses one Node build stage, one Go build stage, and a scratch runtime image. It expects a Go module at the build context root with `//go:embed all:web/dist` in the main package, a `web/` Vite project with a lockfile, and dependencies available to `go mod download`.

```dockerfile
# syntax=docker/dockerfile:1

FROM node:24 AS web
WORKDIR /src
RUN npm install -g pnpm@11.9.0
COPY web/package.json web/pnpm-lock.yaml ./web/
RUN cd web && pnpm install --frozen-lockfile
COPY web ./web
RUN cd web && pnpm run build

FROM --platform=$BUILDPLATFORM golang:1.27 AS build
ARG TARGETOS
ARG TARGETARCH
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
COPY --from=web /src/web/dist ./web/dist
RUN CGO_ENABLED=0 GOOS=${TARGETOS:-linux} GOARCH=${TARGETARCH:-$(go env GOARCH)} \
    go build -tags timetzdata -trimpath -ldflags='-s -w' -o /out/app .

FROM scratch
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=build /out/app /app
USER 65532:65532
EXPOSE 8080
ENTRYPOINT ["/app"]
```

The Dockerfile uses BuildKit's `TARGETOS` and `TARGETARCH` platform arguments, which current Docker enables by default. Add a `.dockerignore` next to the Dockerfile so local build output and dependency trees do not enter the context:

```text
**/node_modules
**/dist
.git
.pbssr-*
```

Build and run:

```sh
docker build -t myapp .
docker run --rm -p 8080:8080 myapp
```

The runtime image has no shell, package manager, or Node process. The binary copies the CA certificate bundle from the Go build image for outbound HTTPS; timezone data is already in the binary from `-tags timetzdata`. If your application needs additional runtime files (PocketBase data directory, uploaded files, or TLS certificates), copy them explicitly or mount volumes. A `replace` directive that points outside the Docker build context will fail; include the local module in the context or use a resolved module version.

## ARM and cross-compilation

The core Go modules have no CGO dependency. Cross-compile for Linux ARM64 or AMD64 from any Go host by setting `GOOS`, `GOARCH`, and `CGO_ENABLED=0`:

```sh
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 \
  go build -tags timetzdata -trimpath -ldflags='-s -w' -o dist/myapp-linux-arm64 .

CGO_ENABLED=0 GOOS=linux GOARCH=amd64 \
  go build -tags timetzdata -trimpath -ldflags='-s -w' -o dist/myapp-linux-amd64 .
```

For 32-bit ARMv7, use `GOARCH=arm GOARM=7` and verify against your target because dependency support varies. If you use PocketBase, its pure-Go SQLite driver is compiled for the target architecture by the same command; keep the PocketBase dependency version pinned in `go.mod`.

For a multi-architecture container image, build the same Dockerfile with BuildKit:

```sh
docker buildx build --platform linux/amd64,linux/arm64 -t myapp:latest .
```

The Dockerfile's `TARGETOS` and `TARGETARCH` arguments select the Go target for each platform. Cross-compiled binaries are build artifacts; run the resulting image on the target architecture or in a compatible emulator before release. CI native checks for PBSSR itself are listed in [contributing](../CONTRIBUTING.md#running-checks).

## Multiple mounts

A `pbssr.Site` owns one frontend build, its renderer, and its cache. Use a separate `Site` with `MountPath` for each build, and build each frontend with Vite's matching `base` option.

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
package main

import (
	"encoding/json"
	"log"
	"net/http"

	"github.com/nedpals/playground/pbssr"
	"github.com/nedpals/playground/pbssr/fetch"
)

func mountSites(mux *http.ServeMux, api http.Handler) ([]*pbssr.Site, error) {
	allowMain, err := fetch.AllowRoutes("GET /api/hello")
	if err != nil {
		return nil, err
	}
	allowConsole, err := fetch.AllowRoutes("GET /api/console/summary")
	if err != nil {
		return nil, err
	}

	mainSite, err := pbssr.NewSite(pbssr.SiteConfig{
		PublicDir: "./web/dist",
		Origin:    "https://example.com",
		Handler:   api,
		Renderer: pbssr.Config{
			Fetch: fetch.Config{AllowFetch: allowMain},
		},
	})
	if err != nil {
		return nil, err
	}

	console, err := pbssr.NewSite(pbssr.SiteConfig{
		MountPath: "/console",
		PublicDir: "./console/dist",
		Origin:    "https://example.com",
		Handler:   api,
		Renderer: pbssr.Config{
			Fetch: fetch.Config{AllowFetch: allowConsole},
		},
	})
	if err != nil {
		_ = mainSite.Close()
		return nil, err
	}

	mux.Handle("/api/", api)
	mux.Handle("/console/", console)
	mux.Handle("/", mainSite)
	return []*pbssr.Site{mainSite, console}, nil
}

func closeSites(sites []*pbssr.Site) {
	for _, site := range sites {
		_ = site.Close()
	}
}

func main() {
	api := http.NewServeMux()
	api.HandleFunc("GET /api/hello", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"message": "Hello from the main app"})
	})
	api.HandleFunc("GET /api/console/summary", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
	})

	mux := http.NewServeMux()
	sites, err := mountSites(mux, api)
	if err != nil {
		log.Fatal(err)
	}
	defer closeSites(sites)
	log.Fatal(http.ListenAndServe(":8080", mux))
}
```

The console site receives the full public URL, such as `https://example.com/console/login`, in the bundle's `request.url`. Its assets resolve under `/console/assets/...` because of Vite's `base`. API routes stay shared on `/api/` and remain subject to your application's authorization middleware. Each `Site` has independent renderer limits, pool, and cache; tune them separately or apply process-wide limits in the server or proxy.

For PocketBase, call `RegisterSite` once per build with `MountPath`, for example `""` for the main app and `"/console"` for the console app. PocketBase reserves `/api`, `/_`, `.vite`, and `server` as mount prefixes; register API routes before `RegisterSite`, and build each frontend for its base path. The PocketBase adapter shuts down its sites through `app.OnTerminate()`.

## Target layout and artifact ABI

`pbssr()` is one explicit target-based Vite plugin. `pbssr()` / `pbssr({})` defaults to `{ ssr: true }`; once any target key is provided, omitted targets are disabled (nothing is inferred from `index.html` or plugin names). All enabled targets share a collision-checked layout and publish independent manifests and immutable generations:

```text
dist/
├── client/                                    # public immutable hashed assets + SSR shell (SSR builds)
└── server/
    ├── ssr/
    │   ├── pbssr-manifest.json
    │   ├── entry-server.cjs                   # stable compatibility copy
    │   └── .pbssr-generations/<gen-id>/...    # immutable bundle, private .map, template copy
    ├── email/
    │   ├── pbssr-manifest.json
    │   ├── entry-email.cjs
    │   └── .pbssr-generations/<gen-id>/...
    └── library/
        ├── pbssr-manifest.json
        ├── entry-library.cjs
        └── .pbssr-generations/<gen-id>/...
```

Each manifest uses schema version 2: `version`, `kind` (`"ssr" | "email" | "library"`), `entry`, `global`, optional `template` (SSR only), optional `clientDir` (SSR), optional `requires`, and `generation: { id, dir, entry, map?, template? }`. Manifest `kind` must match the requested reader kind; unknown versions, unknown kinds, mismatched kinds, traversal, and client-directory overlap are rejected.

| ABI surface | Writer | Reader | Compatibility rules |
| --- | --- | --- | --- |
| Manifest schema version 2 | `pbssr/vite` publisher | `pbssr.LoadTargetManifest`, `LoadBuildManifest` (SSR), `Site`, `email.New`, `pbssr-check` | Only `version: 2` is accepted. Unknown versions, invalid kinds, and target-kind mismatches fail with structured errors; there is no implicit fallback to another target's manifest. |
| Target manifest paths | `pbssr/vite` | `pbssr.Site` / PocketBase (`server/ssr/pbssr-manifest.json`), `email.New` (`server/email/pbssr-manifest.json`), `pbssr-check -target` | Paths are canonical per target. `runtime.New`/`runtime.Call` library consumers may read `server/library/pbssr-manifest.json` or point directly at the stable bundle. |
| Immutable generations | `pbssr/vite` atomic publisher | Generation-aware Go readers (`EffectiveEntry/Map/Template`, Site dev pins) | `generation.dir` and every generation path are portable relative paths under `server/`. Publication commits by atomically replacing the target manifest; old generations are retained for in-flight/pinned readers. |
| Stable compatibility files | `pbssr/vite` | Direct `runtime.BundleFile`/`BundleFS` and email `BundlePath` consumers | Stable copies are replaced atomically after the manifest commit and reference their immutable generation source map. They are convenience paths, not the revision pointer. |
| Capability declarations (`requires`) | `pbssr/vite` target options | `Site`, `email.New`, `pbssr-check` | Requirements are validated against the configured runtime. Manifest declarations never grant runtime permissions or outbound Fetch access. |
| Client asset names | Vite client build | Browser HTML from current or pinned generations | Hashed assets under `client/` are additive across builds; old hashed files are retained so old HTML/generation templates keep loading during rolling deploys. |

## Rollout, rollback and cache independence

- **All-or-nothing staging:** Vite builds every enabled target into private `.stage-*` directories first, then publishes each target's immutable generation. A failed client build or failed secondary target (for example an unstyled Node import in the library target) exits non-zero, cleans staging directories, and leaves every previously published manifest and generation untouched.
- **Independent revisions:** each target has its own manifest pointer and generation directory. Rebuilding email never rewrites `server/ssr/pbssr-manifest.json` or `server/ssr/.pbssr-generations/`, so the SSR renderer revision and its response cache are not invalidated. Identical staged output reuses the active generation instead of churning a new revision.
- **Rolling deploys and old HTML:** keep existing `client/assets/*` files when deploying a new build. New HTML may reference new hashed files while browsers or in-flight SSR responses still use an older HTML document that references old hashed files; both remain fetchable from the new `client/` directory. `pbssr()` leaves client output non-destructive (`emptyOutDir: false` by default) unless you explicitly opt into cleaning.
- **Rollback:** to roll back a target, restore its prior `server/<target>/pbssr-manifest.json` pointer and generation directory (or deploy the previous build's complete `client/` + `server/` tree). Generation paths are immutable, so a manifest pointer swap atomically changes the reader's entry, map, and template together. Keep the old `client/` hashed assets available for the rolled-back HTML.
- **No Node at runtime:** Go readers use only the embedded or on-disk build files. Node is required only by the Vite build, native dev rebuild pipeline, and Node-based email preview server.

## Safe private-generation pruning

Old generations are retained intentionally: an in-flight disk request pins a manifest snapshot, a rolling-deploy process may still serve an older generation, and source-map tooling may reference an older map. Prune only as an explicit operator action after old processes and requests have drained:

1. Never delete the generation referenced by the current `server/<target>/pbssr-manifest.json`. Resolve `generation.dir` from every live manifest before deleting anything.
2. Never delete `.pbssr-generations/` itself or stable files (`entry-*.cjs`, their `.map`, target manifests). Delete only sibling `<gen-id>/` directories older than your deploy grace window (for example 24-48h after rollout).
3. Keep `.stage-*` cleanup best-effort: the publisher removes failed staging directories immediately and prunes day-old interrupted staging directories on the next build. Do not prune a `.stage-*` directory while a build process is active.
4. Keep the build tree operator-controlled, never symlink private files into `client/`, and verify manifests with `pbssr-check` after any manual file operation.

```sh
# Example: inspect a target's active generation before pruning old sibling directories.
jq -r '.generation.dir' dist/server/ssr/pbssr-manifest.json
# Then remove only unreferenced generation directories older than your grace window.
find dist/server/ssr/.pbssr-generations -mindepth 1 -maxdepth 1 -type d \
  ! -name "$(basename "$(jq -r '.generation.dir' dist/server/ssr/pbssr-manifest.json)")" \
  -mmin +2880 -exec rm -rf {} +
```

Repeat the check per target (`ssr`, `email`, `library`) and only after confirming no old process/browser still depends on a retained generation.

## Production checklist

- Set `Origin` explicitly, or configure `TrustedProxy` with exact peer IPs and allowed origins. Do not treat client `Host` or forwarded headers as trusted origin input.
- Set HTTP server read, write, header, and idle deadlines, and choose `MaxConcurrent`, `AcquireTimeout`, `MaxResponseBodyBytes`, and Fetch budgets for the process. Limits use zero = documented safe default, positive = explicit bound, and negative = validation error unless the field documents a sentinel (`runtime.NoTimeout`, `runtime.Unlimited`, `runtime.FailFast`); call `ValidateConfig`/`Validate(ctx)`/`NewSite` to reject invalid bounds rather than silently defaulting. These limits cap work and I/O; they do not impose a hard Go heap quota. Size container memory and process limits for the whole application.
- Keep private routes on `Auto` or `Private` rendering. Set `Policy.Visibility: Public` only after verifying the route, context, and response can be shared, and add a `CachePartition` for public context variants. Review `Policy.Isolation: IsolationAllowPooled` separately from `Policy.Cache`.
- Serve `/api` and `/console` through the same canonical origin and check that reverse proxy headers, cookies, and caching rules match the Go configuration.
- Run `pbssr-check` on the built output in CI, run Go tests with `-race` against prebuilt bundles, and keep browser hydration tests in Playwright or another browser runner. See the [testing guide](testing.md).
- Keep `dist/server/` (all target manifests, bundles, source maps, and `.pbssr-generations/`), development preview routes such as `/__emails`, and `Dev: true` out of production. Use synthetic data in development logs and previews.
- Preserve old hashed `client/assets/*` files across rolling deploys and prune private generations only after the active manifest and live processes no longer reference them.
- Call `Shutdown(ctx)` on renderers, sites, email renderers, and PocketBase sites during graceful shutdown (or `Close()` for non-blocking stop/release). `Site.Shutdown(ctx)` cancels/drains cache background SWR work, dev generation renderers, and the underlying Renderer within the context deadline and closes only Site-owned static roots (never host-borrowed `PublicFS`). Run it alongside your HTTP server shutdown so in-flight renders can finish; call again with a fresh context after a deadline to finish waiting.
- Review the [security model](security-model.md) and [application security guide](security.md) before exposing a deployment. PBSSR runs trusted bundles in your Go process; Goja is not a hard memory or untrusted-code boundary.

## What is not covered

These recipes cover packaging only. Kubernetes manifests, reverse-proxy configuration, TLS termination, secret management, registry publishing, and PocketBase database or file persistence remain deployment-specific decisions. Run them in a staging environment with your bundled application before release.
