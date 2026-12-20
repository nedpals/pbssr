# Deploy a PBSSR application

Ship your Go or PocketBase server and prebuilt Vite frontend as a single `CGO_ENABLED=0` binary or minimal `scratch` container with zero Node.js process at runtime. This guide covers verifying a built bundle before packaging, embedding `dist/` in a static Go binary, building a multi-stage Docker image, cross-compiling for Linux ARM/AMD64, serving multiple frontends, and managing v2 artifact rollouts, rollbacks, and private generation pruning.

**Prerequisites:** A frontend built with `@nedpals/pbssr/vite` producing `dist/client/` and `dist/server/<target>/` as described in [Get started with SSR](getting-started.md). For production limits, origin rules, and security boundaries, see [limits and deadlines](runtime/limits-and-errors.md), [canonical origins](hosting/fetch-and-origins.md#canonical-origin-and-trusted-proxies), and the [security guide](security.md).

## 1. Smoke-test the bundle before packaging

Run `pbssr-check` in CI or before `go build` / `docker build` to execute the compiled bundle in real Goja and catch manifest, syntax, capability, status, or render errors early:

```sh
go run ./cmd/pbssr-check -dir /path/to/myapp/web/dist \
  -url https://example.com/health -fixture /path/to/myapp/fixtures.json
```

`pbssr-check` reads `server/ssr/pbssr-manifest.json`, `server/email/pbssr-manifest.json`, or `server/library/pbssr-manifest.json` (pass `-target ssr|email|library` to pick explicitly, or `-compile-only` to check manifest and initialization without rendering a URL). See [Test frontend code and built bundles](testing/frontend-and-cli.md#bundle-smoke-tests-with-pbssr-check) for all flags and the JSON fixture format.

Keep `dist/server/` (target manifests, bundles, source maps, and `.pbssr-generations/`) out of public static directories and container health checks. `pbssr.Site` serves only `clientDir` and returns HTTP `404` for all `/server/...` paths. Treat caller-supplied filesystems such as `embed.FS` as trusted inputs and control write access to `dist/` before building the binary or image.

## 2. Embed `dist/` in a static Go binary

Use `//go:embed all:web/dist` so hidden `.pbssr-generations/` directories are included, then pass the `fs.Sub` tree as `PublicFS` with `Dev: false`:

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

	"github.com/nedpals/pbssr"
	"github.com/nedpals/pbssr/fetch"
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

The same `distFS` works with `pocketbase.RegisterSite(app, pbadapter.SiteConfig{PublicFS: distFS})`, `email.Config{FS: distFS}`, and `runtime.BundleFS(distFS, "server/library/entry-library.cjs")`.

Compile a CGO-free static binary with Go's embedded timezone database so Go-backed `Intl.DateTimeFormat` works in minimal Alpine or `scratch` containers without `/usr/share/zoneinfo`:

```sh
CGO_ENABLED=0 go build -tags timetzdata -trimpath -ldflags='-s -w' -o app .
```

All core PBSSR modules, `pbssr/pocketbase`, `pbssr/nodejs`, and `pbssr/cache/redis` are pure Go. Run `./app` from a directory without `web/dist` to confirm assets are embedded.

For multi-replica deployments (for example Kubernetes), attach `pbssr/cache/redis` to `SiteConfig.Cache.Store` with an explicit `Namespace`. Replicas with identical builds share cached public pages across pods, while rolling upgrades isolate old and new builds automatically via `Site`'s computed `ArtifactIdentity` and bundle digest. Invalidation is acknowledged on the active primary only; asynchronous replication, failover and restore can lose rotations. See [Caching, privacy, and VM isolation](hosting/caching-and-isolation.md#shared-external-cache-cachestore-and-pbssrcacheredis) for rollout and recovery limits.

## 3. Docker multi-stage build

This Dockerfile builds the Vite app in Node, compiles the static Go binary with embedded `web/dist`, and ships a `scratch` image with no shell or Node runtime:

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

Add a `.dockerignore` next to the Dockerfile so local build trees and `node_modules` stay out of the build context:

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

Copy or mount any runtime data your app requires separately (such as PocketBase `pb_data`, uploaded files, or TLS certs). Any Go `replace` directive pointing outside the Docker build context will fail; resolve modules normally or copy local modules inside the context.

## 4. ARM and cross-compilation

Cross-compile pure-Go binaries for Linux ARM64 or AMD64 from any Go host:

```sh
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 \
  go build -tags timetzdata -trimpath -ldflags='-s -w' -o dist/myapp-linux-arm64 .

CGO_ENABLED=0 GOOS=linux GOARCH=amd64 \
  go build -tags timetzdata -trimpath -ldflags='-s -w' -o dist/myapp-linux-amd64 .
```

For 32-bit ARMv7, set `GOARCH=arm GOARM=7` and verify your dependencies on target hardware. PocketBase's pure-Go SQLite driver cross-compiles with the same flags. For multi-architecture container images:

```sh
docker buildx build --platform linux/amd64,linux/arm64 -t myapp:latest .
```

Test cross-compiled binaries on the target architecture or a compatible emulator before release. Maintainer CI checks for PBSSR itself are documented in [maintainer testing](../reports/maintenance/testing.md).

## 5. Multiple mounts

Each `pbssr.Site` owns one frontend build, renderer, and cache. Mount multiple frontends in one Go process by creating one `Site` per build with matching Vite `base` and `SiteConfig.MountPath`:

```ts
// console/vite.config.ts
import { defineConfig } from 'vite';
import react from '@vitejs/plugin-react';
import { pbssr } from '@nedpals/pbssr/vite';

export default defineConfig({
  base: '/console/',
  plugins: [react(), pbssr()],
});
```

```go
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
		Renderer:  pbssr.Config{Fetch: fetch.Config{AllowFetch: allowMain}},
	})
	if err != nil {
		return nil, err
	}

	console, err := pbssr.NewSite(pbssr.SiteConfig{
		MountPath: "/console",
		PublicDir: "./console/dist",
		Origin:    "https://example.com",
		Handler:   api,
		Renderer:  pbssr.Config{Fetch: fetch.Config{AllowFetch: allowConsole}},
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
```

API routes stay shared on `/api/`, while each `Site` keeps independent limits, VM pools, and caches. For PocketBase, call `RegisterSite` once per build (PocketBase reserves `/api`, `/_`, `.vite`, and `server`).

## 6. Target layout and artifact ABI

Enabled Vite targets share one collision-checked `dist/` tree with independent schema v2 manifests and immutable generation directories:

| ABI surface | Writer | Reader | Compatibility rules |
| --- | --- | --- | --- |
| Manifest schema v2 | `@nedpals/pbssr/vite` publisher | `pbssr.LoadTargetManifest`, `LoadBuildManifest` (SSR), `Site`, `email.New`, `pbssr-check` | Only `version: 2` is accepted. Unknown versions, invalid kinds, traversal, client overlap, and target-kind mismatches fail with structured errors; there is no fallback across targets. |
| Target manifest paths | `@nedpals/pbssr/vite` | `pbssr.Site` / PocketBase (`server/ssr/pbssr-manifest.json`), `email.New` (`server/email/pbssr-manifest.json`), `pbssr-check -target` | Canonical per target. Library callers can read `server/library/pbssr-manifest.json` or point directly at the stable bundle. |
| Immutable generations | `@nedpals/pbssr/vite` atomic publisher | Generation-aware Go readers (`EffectiveEntry`, `EffectiveMap`, `EffectiveTemplate`, Site dev pins) | Every generation path is a portable relative path under `server/`. Publication commits by atomically replacing the manifest; old generations stay on disk for pinned readers. |
| Stable compatibility files | `@nedpals/pbssr/vite` | Direct `runtime.BundleFile`/`BundleFS` callers and email readers using the fallback path | Replaced atomically after manifest commit and linked to their immutable generation source map. Convenience path, not the revision pointer. |
| Capability declarations (`requires`) | `@nedpals/pbssr/vite` target options | `Site`, `email.New`, `pbssr-check` | Checked against the configured runtime; never grant runtime permissions or Fetch access. |
| Client asset names | Vite client build | Browser HTML from current or pinned generations | Hashed assets under `client/` are additive (`emptyOutDir: false` by default) so older HTML continues loading during rolling deploys. |

## 7. Rollout, rollback, and safe private-generation pruning

- **All-or-nothing staging:** `vite build` stages all enabled targets in private `.stage-*` directories before publishing. Any failed client or target build exits non-zero, deletes staging directories, and leaves existing published manifests untouched.
- **Independent target revisions:** Rebuilding `email` touches only `server/email/`, leaving the SSR manifest, generation, and `ResponseCache` untouched. Identical output reuses the active generation.
- **Rolling deploys:** Keep prior hashed files in `dist/client/assets/` across deploys so browsers or in-flight SSR responses referencing old HTML keep loading cleanly.
- **Rollback:** Restore the prior `server/<target>/pbssr-manifest.json` pointer and its immutable generation directory (or deploy the previous complete `client/` + `server/` build tree). Keep the corresponding hashed `client/` assets available.
- **Safe private-generation pruning:** Old generations under `dist/server/<target>/.pbssr-generations/` are retained intentionally for pinned requests and source maps. Prune only as an explicit operator action after old processes have drained:
  1. Inspect `generation.dir` in every live `server/<target>/pbssr-manifest.json` and never delete the active generation.
  2. Never delete `.pbssr-generations/`, manifests, or stable `entry-*.cjs` / `.map` files. Remove only unreferenced sibling `<gen-id>/` directories older than your rollout grace window (for example 24 to 48 hours).
  3. Never delete `.stage-*` directories while a build is active.
  4. Never symlink private files into `client/`, and run `pbssr-check` after manual filesystem operations.

```sh
# Inspect the active SSR generation, then remove unreferenced directories older than 48 hours:
jq -r '.generation.dir' dist/server/ssr/pbssr-manifest.json
find dist/server/ssr/.pbssr-generations -mindepth 1 -maxdepth 1 -type d \
  ! -name "$(basename "$(jq -r '.generation.dir' dist/server/ssr/pbssr-manifest.json)")" \
  -mmin +2880 -exec rm -rf {} +
```

Repeat per target (`ssr`, `email`, `library`) once no running process or browser depends on older generations.

## 8. Production checklist

- Set `Origin` explicitly, or configure `TrustedProxy` with exact peer IPs and approved origins.
- Configure `http.Server` read, write, header, and idle timeouts, and size `MaxConcurrent`, `AcquireTimeout`, HTTP/Fetch limits, and container memory together (byte limits are not a hard Go heap quota).
- Keep sensitive routes on fresh VMs and outside `Cache.Allow`. Test authenticated requests, public `CachePartition` variants and downstream `Cache-Control` headers before deployment.
- Run `pbssr-check` on built output in CI, run `go test -race ./...` against built bundles, and verify hydration in a real browser.
- Keep `dist/server/`, `/__emails` preview routes, and `Dev: true` out of production, and use synthetic data in dev logs and previews.
- Preserve old hashed `client/assets/*` across rolling deploys and prune stale generations only after grace windows expire.
- Call `Shutdown(ctx)` on renderers, sites, email renderers, and caches alongside `http.Server.Shutdown(ctx)` so in-flight renders and SWR refreshes drain cleanly.
- Review the [security guide](security.md) before exposing a deployment.

## 9. Performance tuning notes from local measurements

These notes summarize the 2026-12-18 local benchmark on the 1,000-item React
SSR fixture with Goja `33019b5bd0fd` and Go 1.27.0 on an Apple M3. The full
method, tables, and limitations are in
[compiled SSR and tuning benchmarks](../reports/performance/compiled-ssr-and-tuning.md).
Measurements are workload-specific and do not change PBSSR correctness,
compatibility, or security guarantees; measure your own bundle, concurrency,
and memory budget before changing production settings. Go runtime behavior is
documented in the [Go GC guide](https://go.dev/doc/gc-guide) and
[PGO guide](https://go.dev/doc/pgo).

- **Framework choice had the largest effect.** On the 1,000-item listing,
  Vue 3 compiled SFC (9.1 ms wall p50), Svelte 5 (10.1 ms), and SolidJS
  (14.8 ms) rendered 10x to 16x faster than React 19 (150.7 ms) and used
  roughly 11 MB to 14 MB per render versus 64.7 MB. Precompiled Preact reduced
  the Preact route from 85.8 ms to 22.4 ms. Check DOM and hydration behavior
  after switching; response bytes can differ because of framework markers.
- **Cache repeatable public responses.** In-process `ResponseCache`
  benchmarks that fully drain response bodies to `io.Discard` measured an
  immutable production bundle at about 2.2 µs per hit single-threaded and
  about 1.4 µs amortized `ns/op` in the parallel benchmark (aggregate
  throughput, not per-request latency). These benchmarks exclude HTTP
  transport and network, so derived rates are benchmark rates rather than
  real HTTP throughput. `WithDevReload()` checks the bundle revision on every
  hit and measured about 0.24 to 0.25 ms; keep it for development and serve
  built bundles without it in production. The recorded-response `Site` cache
  benchmark measured about 37.7 µs per hit and 508,740 `B/op`. The report's
  separate ~150 ms uncached figure is a historical wall p50 from a different
  measurement mode; see the
  [cached response comparison](../reports/performance/compiled-ssr-and-tuning.md#cached-response-comparison).
- **Start with Go's runtime defaults.** Go runs with `GOGC=100` and no
  `GOMEMLIMIT` unless you set them; PBSSR does not change those defaults.
  Raising `GOGC` allows a larger heap target between collections, lowering GC
  CPU cost and potentially raising throughput while retaining more heap and
  raising RSS; the [Go GC guide](https://go.dev/doc/gc-guide#GOGC) notes that
  doubling `GOGC` roughly doubles heap memory overhead and halves GC CPU cost.
  On 4 parallel 1,000-item React renders, `GOGC=200` improved throughput from
  19.4 to 20.8 renders/s (+7.4%) while peak RSS rose from 98.2 MiB to
  128.7 MiB; `GOGC=400` reached 23.6 renders/s (+21.7%) at 244.0 MiB. Treat
  higher values as optional workload-specific tuning, not a PBSSR default, and
  check p95 latency, throughput, peak RSS, and sustained heap under your own
  concurrency.
- **Treat `GOMEMLIMIT` as a soft runtime limit.** `GOMEMLIMIT` guides the Go
  runtime's total memory (`Sys - HeapReleased` in `runtime.MemStats`); it is
  not a hard cap on process RSS or on memory outside the Go runtime. The
  runtime can exceed it during live-heap growth, and a limit set too low can
  cause GC thrashing and higher latency. In the fixture, `GOGC=200` with
  `GOMEMLIMIT=256MiB` sampled a peak RSS of 126.9 MiB, below the configured
  256 MiB, and throughput was similar to `GOGC=200`; the benchmark did not
  measure `Sys - HeapReleased` or limiter activity, so whether the limit bound
  is unknown and the run does not demonstrate limit behavior. Set it below
  your container memory budget with headroom for non-Go memory, and verify
  RSS and latency under production load. See the Go GC guide's
  [memory limit guidance](https://go.dev/doc/gc-guide#Memory_limit).
- **Keep PGO opt-in.** Go's [PGO guide](https://go.dev/doc/pgo#collecting-profiles)
  recommends CPU profiles from representative production load and notes that
  microbenchmarks are usually poor candidates. The fixture profile showed no
  repeatable gain: a 1.5% lower median in one run, a 0.5% higher median in
  another, and a 0.6% lower median in an alternating 12-sample comparison with
  overlapping ranges and unchanged allocations. PBSSR does not commit or
  enable a fixture profile. Collect a representative profile (for example with
  `net/http/pprof`), build with `go build -pgo=/path/to/cpu.pprof`, and compare
  repeated runs against `-pgo=off` before enabling it.

To rerun the local PGO and GC tuning measurements from the repository root:

```sh
./scripts/bench-pgo-gc.sh
```

The report's
[environment and reproduction notes](../reports/performance/compiled-ssr-and-tuning.md#environment-and-reproduction)
lists the script's defaults, overrides, output files, and fixture limits. If
you override `PBSSR_PGO_GC_DIR`, use an absolute path because the script
changes directories. The script measures a synthetic fixture with four fixed
render slots and reports benchmark medians, allocations, and peak process RSS
sampled with `ps -o rss=`; it does not record p95 latency or sustained heap.

For sustained representative load, measure p95 latency, throughput, process
RSS, and periodic Go runtime metrics such as `/gc/heap/live:bytes` and
`/memory/classes/heap/objects:bytes` through production telemetry. The
existing [`scripts/profile-1000-items.sh`](../scripts/profile-1000-items.sh) /
`TestProfileItems1000` report is supplementary only: it records sequential
p50/p95 and two post-forced-GC `HeapAlloc` snapshots.

## Out of scope

Kubernetes manifests, reverse-proxy configs, TLS termination, secret management, container registry publishing, and PocketBase database/storage persistence depend on your infrastructure. Verify your packaged app in a staging environment before release.
