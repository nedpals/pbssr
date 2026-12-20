# pbssr

**Peanut Butter Sandwich Spread Renderer (aka PocketBase SSR).**

Add server-side rendering to a Go or PocketBase app without running a separate
Node.js server. PBSSR builds your frontend with Vite and renders compatible
React, Preact, Vue, Svelte, Solid, and plain JavaScript apps inside your Go
process using [Goja](https://github.com/dop251/goja).

The `@nedpals/pbssr` npm package provides the Vite plugin, document rendering helpers,
and client hydration helpers. Your Go or PocketBase application hosts the
built frontend and keeps control of routing, authentication, and data access.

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

The plugin builds public assets under `dist/client/` and private server bundles
under `dist/server/`. Follow [Get started with SSR](https://github.com/nedpals/pbssr/blob/master/guides/getting-started.md)
to set up a React frontend and serve it from Go, or see the
[PocketBase guide](https://github.com/nedpals/pbssr/blob/master/guides/hosting/pocketbase.md).

## What runs where

Node.js runs Vite during development and builds. In production, the Go host
runs the server bundle in Goja, with no separate Node.js server. The default
Vite development mode renders in Node, so test production bundles in Goja
with [pbssr-check](https://github.com/nedpals/pbssr/blob/master/guides/testing/frontend-and-cli.md).

Goja runs trusted application code inside your Go process. Your bundle must fit
its supported APIs and the capabilities enabled by your host. Arbitrary Node.js
APIs, native addons, React Server Components, and full metaframework server
adapters need a runtime that supports them. Both in-process and outbound
`fetch()` start denied; the Go host must explicitly grant access. See
[compatibility and limits](https://github.com/nedpals/pbssr/blob/master/guides/compatibility.md)
and the [security guide](https://github.com/nedpals/pbssr/blob/master/guides/security.md).

## Package guides

- [Vite plugin and build targets](https://github.com/nedpals/pbssr/blob/master/guides/frontend/vite.md): `@nedpals/pbssr/vite`, build configuration, and development modes.
- [Document rendering and hydration](https://github.com/nedpals/pbssr/blob/master/guides/frontend/rendering-and-hydration.md): `@nedpals/pbssr/server`, `@nedpals/pbssr/client`, `@nedpals/pbssr/react`, and `@nedpals/pbssr/react-server`.
- [Render email templates](https://github.com/nedpals/pbssr/blob/master/guides/runtime/email.md): the `@nedpals/pbssr/email` helpers and Go email renderer.

For the Go host, examples, and project overview, see the
[repository README](https://github.com/nedpals/pbssr/blob/master/README.md).

## Development

From the repository root, install the workspace and run its checks:

```sh
pnpm install --frozen-lockfile
pnpm run typecheck
pnpm run build
./scripts/with-workspace.sh nodejs bash -c 'cd "$1" && pnpm test' _ "$PWD"
./scripts/verify-pack.sh
```

The workspace wrapper supplies the local Go modules required by the integration
tests. The package is built and packed from `js/`; see the
[release procedure](https://github.com/nedpals/pbssr/blob/master/reports/maintenance/releasing.md)
for publication checks.
