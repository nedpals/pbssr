# @nedpals/pbssr

**Peanut Butter Sandwich Spread Renderer (aka PocketBase SSR).**

Add server-side rendering to a Go or PocketBase app without running a separate Node.js server. PBSSR builds your frontend with Vite and renders compatible React, Preact, Vue, Svelte 5, Solid, and plain JavaScript apps inside your Go process using [Goja](https://github.com/dop251/goja).

This npm package provides the Vite plugin (`@nedpals/pbssr/vite`), server document helpers (`/server`, `/react-server`), client hydration helpers (`/client`, `/react`), and email template helpers (`/email`). Your Go or PocketBase application hosts the built frontend and owns routing, authentication, and data access.

## Get started

Install the package alongside Vite and your frontend framework:

```sh
npm install @nedpals/pbssr
```

Add `pbssr()` to your Vite configuration:

```ts
import { defineConfig } from 'vite';
import { pbssr } from '@nedpals/pbssr/vite';

export default defineConfig({ plugins: [pbssr()] });
```

The plugin builds public browser assets under `dist/client/` and private server bundles under `dist/server/`. Follow [Get started with SSR](https://github.com/nedpals/pbssr/blob/master/guides/getting-started.md) to set up a React frontend and serve it from Go, or see [Host with PocketBase](https://github.com/nedpals/pbssr/blob/master/guides/hosting/pocketbase.md).

## What runs where

Node.js runs Vite during development and builds. In production, your Go binary runs the compiled ES2020 bundle in Goja with no separate Node.js server. Because the default Vite dev mode renders in Node, verify production bundles in real Goja with `pbssr-check` before deploying:

```sh
go run github.com/nedpals/pbssr/cmd/pbssr-check@latest -dir ./dist -url https://example.com/
```

Goja executes trusted application code inside your Go process. Your bundle must fit its supported APIs and the host capabilities you configure; arbitrary Node.js APIs, native addons, React Server Components, and full metaframework server adapters need a runtime that provides them. Both in-process and outbound `fetch()` start denied until the Go host grants access. See [Compatibility and limits](https://github.com/nedpals/pbssr/blob/master/guides/compatibility.md) and the [security guide](https://github.com/nedpals/pbssr/blob/master/guides/security.md).

## Package guides

- [Vite plugin and build targets](https://github.com/nedpals/pbssr/blob/master/guides/frontend/vite.md): `@nedpals/pbssr/vite`, build configuration, stubs, and dev modes.
- [Document rendering and hydration](https://github.com/nedpals/pbssr/blob/master/guides/frontend/rendering-and-hydration.md): `@nedpals/pbssr/server`, `@nedpals/pbssr/client`, `@nedpals/pbssr/react`, and `@nedpals/pbssr/react-server`.
- [Test frontend code and built bundles](https://github.com/nedpals/pbssr/blob/master/guides/testing/frontend-and-cli.md): Vitest, `pbssr-check`, and browser verification.
- [Render email templates](https://github.com/nedpals/pbssr/blob/master/guides/runtime/email.md): `@nedpals/pbssr/email` helpers and the Go email renderer.

For the Go host, examples, and full project overview, see the [repository README](https://github.com/nedpals/pbssr/blob/master/README.md).

## Development

From the repository root, install the workspace and run its checks:

```sh
pnpm install --frozen-lockfile
pnpm run typecheck
pnpm run build
./scripts/with-workspace.sh nodejs bash -c 'cd "$1" && pnpm test' _ "$PWD"
./scripts/verify-pack.sh
```

The workspace wrapper supplies the local Go modules required by the integration tests. The package is built and packed from `js/`; see the [release procedure](https://github.com/nedpals/pbssr/blob/master/reports/maintenance/releasing.md) for publication checks.
