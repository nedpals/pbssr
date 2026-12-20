# Vite plugin and build targets

`@nedpals/pbssr/vite` exports the target-based `pbssr()` Vite plugin for building Goja-compatible ES2020 bundles, manifests, and private source maps across `ssr`, `email`, and `library` targets. It is tested across Vite 5, 6, 7, and 8.

## Target configuration (`pbssr()`)

`pbssr()` and `pbssr({})` enable `{ ssr: true }` by default. Once you specify any target key (`ssr`, `email`, or `library`), omitted targets are disabled; nothing is inferred from `index.html` or other plugins, and enabling zero targets (such as `{ ssr: false }`) fails configuration validation.

All seven non-empty target combinations are supported (`ssr`, `email`, `library`, and any pair or all three). Email-only and library-only builds do not require `index.html` or produce a browser client build, and generic library builds pull in no React or email dependencies.

```ts
import { defineConfig } from 'vite';
import { nodeStreamStubs, pbssr } from '@nedpals/pbssr/vite';

export default defineConfig({
  plugins: [
    pbssr({
      defaults: {
        sourcemap: true, // target overrides replace this value
      },
      ssr: {
        entry: 'src/entry-server.tsx', // probes src/entry-server.{tsx,ts,jsx,js}
        outFile: 'server/ssr/entry-server.cjs',
        globalName: '__PB_SSR__',
        target: 'es2020',
        conditions: ['worker', 'browser', 'module', 'import', 'default'],
        // Optional independent SSR plugin factory (avoids sharing mutable state with client plugins):
        // plugins: () => [react()],
        clientOnlyPackages: ['mapbox-gl'],
        clientStubs: {
          ...nodeStreamStubs(),
          'browser-sdk': { exports: ['init'], reason: 'Call only inside client effects.' },
        },
        // polyfills: { 'node:events': 'events' },
        // nativeModules: { 'app:kv': { exports: ['get', 'has'], devShimPath: './src/dev-kv.ts' } },
        requires: ['web.fetch', 'web.streams.readable'],
        enforceBoundaries: true,
      },
      email: true, // probes src/entry-email.{tsx,ts,jsx,js}
      // email: { preview: '/__emails', requires: ['web.url'], sourcemap: false },
      library: {
        entry: 'src/entry-library.ts', // probes src/entry-library.{tsx,ts,jsx,js}
        globalName: '__PB_MY_LIB__',   // default: __PB_LIBRARY__
      },
      dev: {
        mode: 'node', // 'node' fast default or 'native' Goja watch/rebuild
        fallbackToSpa: false, // opt in to SPA shell fallback on dev SSR errors
        context: (req) => ({ requestId: req.headers['x-request-id'] }),
      },
      enableInTest: false,
    }),
  ],
});
```

Default per-target outputs and globals:

| Target | Entry probe | Default output file | Default global | Manifest |
| --- | --- | --- | --- | --- |
| `ssr` | `src/entry-server.{tsx,ts,jsx,js}` | `server/ssr/entry-server.cjs` | `__PB_SSR__` | `server/ssr/pbssr-manifest.json` |
| `email` | `src/entry-email.{tsx,ts,jsx,js}` | `server/email/entry-email.cjs` | `__PB_EMAIL__` | `server/email/pbssr-manifest.json` |
| `library` | `src/entry-library.{tsx,ts,jsx,js}` | `server/library/entry-library.cjs` | `__PB_LIBRARY__` | `server/library/pbssr-manifest.json` |

Validation and inheritance rules:

- Before building, the plugin verifies that every target's output path, global name, manifest path, target directory, and generation directory are unique, rejecting `..` path traversal, cross-target collisions, and overlaps with `clientDir`.
- Authority-bearing options (`nativeModules` and `clientStubs`) must be configured per target; placing them in `defaults` is rejected.
- When both `defaults` and a target specify `requires`, `clientStubs`, or `nativeModules`, the target value replaces the default value instead of merging.
- Configure build options inside their target block (`ssr`, `email`, `library`) or `defaults`; flattened top-level build keys (such as top-level `entry`, `outFile`, `globalName`, or `global`) are rejected with an error.

## Stubs, polyfills, native imports, and module boundaries

- **Fail-fast stubs (`clientOnlyPackages`, `clientStubs`):** Object entries (`{ exports?, reason? }`) generate stubs that throw `PBSSR_CLIENT_STUB_CALLED` if accessed, called, or constructed in Goja, rather than silently doing nothing.
- **Dead `node:stream` imports (`nodeStreamStubs()`):** For libraries that transitively import `node:stream` from a barrel file without executing Node streams under `browser`/`worker` conditions, spread `nodeStreamStubs()` into `clientStubs` (or alias `node:stream` to `@nedpals/pbssr/node-stream-stub` in other bundlers). Any runtime call throws `PBSSR_NODE_STREAM_UNSUPPORTED`. When a dependency actually executes Node streams in Goja, alias `node:stream` to upstream `readable-stream` via `polyfills` instead.
- **Named native imports (`nativeModules`):** Bridges declared specifiers (such as `'app:kv'`) to `globalThis.require(id)` in Goja builds (paired with `nodejs.New(nodejs.Options{ NativeModules: ... })`) and validates every declared export on bundle load. In Node dev mode (`dev.mode: 'node'`), supply `devShim` or `devShimPath`; otherwise the specifier throws `PBSSR_NATIVE_MODULE_UNAVAILABLE`. Importing native modules or `app:*` specifiers in browser code is rejected when `enforceBoundaries: true`.
- **`.server.*` / `.client.*` boundaries (`enforceBoundaries`):** Enabled by default per target. Statically rejects `.server.*` imports entering the browser client graph and `.client.*` imports entering server, email, or library graphs, including transitive and statically analyzable dynamic imports. Compatibility errors share one diagnostic format: a `pbssr:` headline, the project-relative import chain from the entry to the offending module, why the module is unavailable in that graph, and tailored suggested fixes. This is a build-time filename guard, not a runtime sandbox.
- **Node dev app guards (`dev.mode: 'node'`):** App-source imports of Node built-ins (`node:fs`, `fs`, `child_process`, and similar) and `.client.*` modules fail immediately with the same unified diagnostic. The guard skips Node built-in checks for importers inside `node_modules` or with no importer, so Vite-externalized packages such as `react-dom/server` keep working during Node dev SSR. Set `enforceBoundaries: false` to opt out.

## Optional `reactAdapter`

For simple fragment React apps that do not need hand-written `entry-server.tsx` and `main.tsx` files, `@nedpals/pbssr/vite` exports `reactAdapter`:

```ts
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

- **Thin virtual entries:** `reactAdapter` generates virtual entries calling `defineReactServer` (`@nedpals/pbssr/react-server`) and `mountReact` (`@nedpals/pbssr/react`). Moving to manual entries means creating `src/entry-server.tsx` and `src/main.tsx` directly.
- **Explicit bootstrap opt-in:** `load` returns `{ data?, bootstrap?, head?, response? }` (or a short-circuit `Response`). Only an explicitly returned `bootstrap` value is serialized into HTML.
- **Override precedence:**
  - Server entry: explicit `ssr.entry` > on-disk `src/entry-server.*` > `adapter.serverEntry`.
  - Client entry: existing `<script type="module" src="...">` in `index.html` > explicit `ssr.clientEntry` > `adapter.clientEntry`.
  - `email` and `library` targets ignore browser and React adapter code.

## Atomic publication during `vite build`

During `vite build`, all enabled targets build into private `.stage-*` directories before anything publishes.

For SSR builds, Vite writes browser assets to `dist/client/` with `emptyOutDir: false` by default so old hashed files remain available during rolling deploys. Each enabled target is validated (non-empty bundle, valid v3 source map, valid v2 manifest) and moved into an immutable directory under `dist/server/<target>/.pbssr-generations/<id>/` holding the bundle, private source map (unless `sourcemap: false`), manifest snapshot, and (for SSR) template copy.

Publication commits each target by atomically replacing `dist/server/<target>/pbssr-manifest.json`, then atomically updating the stable convenience files (`entry-*.cjs`, its `.map` hardlinked to the immutable generation map where supported, and the client template).

- If any client or target build fails, Vite exits non-zero, removes staging directories, and leaves all previously published manifests and generations untouched.
- If a stable-file update fails after manifest commit, metadata-only hardlink backups restore the prior manifest and stable files.
- Identical output reuses the active generation without advancing the revision, so rebuilding an `email` target never invalidates the SSR response cache.
- Interrupted `.stage-*` directories older than a day are cleaned up opportunistically on the next build.

See [deployment](../deployment.md#6-target-layout-and-artifact-abi) for the v2 manifest ABI table, rolling deploys, rollbacks, and safe generation pruning.

## Development modes (`vite dev`)

`@nedpals/pbssr/vite` supports two SSR development modes plus an email preview server:

- **Fast Node dev mode (`dev: { mode: 'node' }`, default):** Logs a one-line startup notice that Vite dev SSR runs in Node.js and points to `dev: { mode: 'native' }` or `pbssr-check` for production Goja verification. It intercepts HTML navigations, transforms `index.html`, runs your server entry in Node via `ssrLoadModule`, merges `dev.context(req)` with `{ template }`, resolves root-relative `fetch('/api/...')` calls against the Vite dev origin (so `server.proxy` forwards them to Go with same-origin cookies), and marks successful SSR responses with `X-PBSSR-Runtime: node-dev`. On an SSR failure (a thrown error, a missing Fetch handler export, or a non-Response return), PBSSR logs the fixed stack trace to the Vite logger, sends Vite's error overlay event, and returns HTTP 500 with `Content-Type: text/html; charset=utf-8` and `X-PBSSR-Runtime: node-dev-error`. The self-contained error page shows the error, stack, import chain, and suggested fixes, includes `<script type="module" src="/@vite/client"></script>`, and reloads when you save a fix. Set `dev.fallbackToSpa: true` to restore SPA shell fallback; fallback responses carry `X-PBSSR-Runtime: node-dev-fallback` and `X-PBSSR-Dev-Error: 1`. `GET /index.html` continues to serve the bare SPA shell.
- **Native Goja dev mode (`dev: { mode: 'native' }`):** Disables Node SSR middleware completely with no silent fallback to Node. Vite serves client assets and HMR while watching sources and running the production Goja ES2020 bundler and atomic generation publisher into `dev.outDir` (default `dist/`). Failed rebuilds keep the last valid generation active. Pair this with `SiteConfig{ Dev: true }` in Go so each request pins one consistent generation.
- **Email preview server:** When the `email` target is enabled, `vite dev` serves a Node-rendered template gallery at `/__emails` (configurable via `email.preview`, or `false` to disable). The SSR dev middleware never hijacks `/__emails`; when SSR is disabled, `/` redirects to the preview gallery.

### Node dev mode vs production Goja

Because fast `dev.mode: 'node'` runs in V8/Node while production runs in Goja, verify builds with `dev.mode: 'native'` or `pbssr-check` before shipping. `pbssr-check` also appends concise `hint:` lines for common Goja runtime failures; see [Test frontend code and built bundles](../testing/frontend-and-cli.md#goja-runtime-diagnostics).

| Dimension | Vite dev (`mode: 'node'`) | Production (Goja) |
| --- | --- | --- |
| JS engine | V8 with JIT compilation | Pure-Go ECMAScript interpreter (no JIT) |
| Syntax target | Native Node ESM (ES2022+) | Compiled ES2020 IIFE bundle |
| Node built-ins | App-source imports fail fast through the compatibility guard; `node_modules` imports are skipped for Vite-externalized packages | Disabled by default; selected APIs require `pbssr/nodejs` |
| Runtime marker | `X-PBSSR-Runtime: node-dev`, `node-dev-error`, or `node-dev-fallback` | No dev header; host owns response headers |
| Timers | Wall-clock timers on a persistent event loop | Execution-scoped timers with positive delays, clamping, and budgets; cleared at run end; no `ref`/`unref` |
| `Intl` / CLDR | Full ICU data from Node | Go-backed `Intl` with common locales and English month/weekday fallback |
| `fetch()` routing | Root-relative URLs via Vite `server.proxy` over loopback | Explicit `AllowFetch` + handler in-process; explicit `AllowOutboundFetch` + dial-time IP checks outbound |
| Errors | Logs fixed stack, sends Vite overlay, returns HTTP 500 error page (or SPA fallback with `dev.fallbackToSpa: true`) | Redacted HTTP error by default; `OnError` and opt-in `Fallback` |

## Next steps

- [Document rendering, streaming, and hydration](rendering-and-hydration.md) for `@nedpals/pbssr/server`, `@nedpals/pbssr/client`, `@nedpals/pbssr/react`, and `@nedpals/pbssr/react-server`.
- [Test frontend code and built bundles](../testing/frontend-and-cli.md) to verify built bundles with `pbssr-check`.
- [Call JavaScript without SSR](../runtime/direct-calls.md) or [Render email templates](../runtime/email.md) for non-SSR Vite targets.
