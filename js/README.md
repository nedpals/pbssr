# pbssr

Build JavaScript for server-side rendering inside a Go application. The `pbssr`
package provides a Vite plugin, framework-neutral document helpers, and optional
React integration. The Go host runs the resulting server bundle in Goja.

Follow [Get started with SSR](https://github.com/nedpals/pbssr/blob/master/guides/getting-started.md)
to build your first app.

## Frontend integration

Install the package in your frontend project with `npm install pbssr`. Add Vite
and any framework dependencies your project uses.
For an SSR build, add the plugin to your Vite configuration:

```ts
import { defineConfig } from 'vite';
import { pbssr } from 'pbssr/vite';

export default defineConfig({ plugins: [pbssr()] });
```

- [Vite plugin and build targets](https://github.com/nedpals/pbssr/blob/master/guides/frontend/vite.md)
  explains `pbssr/vite`, development modes, and Goja-compatible builds.
- [Document rendering and hydration](https://github.com/nedpals/pbssr/blob/master/guides/frontend/rendering-and-hydration.md)
  covers `pbssr/server`, `pbssr/client`, `pbssr/react`, and `pbssr/react-server`.
- [Frontend and bundle testing](https://github.com/nedpals/pbssr/blob/master/guides/testing/frontend-and-cli.md)
  explains how to verify a build in Goja. Vite's default development mode runs
  server rendering in Node, so check production bundles in Goja too.
- [Compatibility and limits](https://github.com/nedpals/pbssr/blob/master/guides/compatibility.md)
  describes tested versions and runtime constraints. Optional peer dependencies
  and their supported ranges are listed in the package metadata.

For email templates, see [Render email templates](https://github.com/nedpals/pbssr/blob/master/guides/runtime/email.md).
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
tests. The package itself is built and packed from `js/`; see the
[release procedure](https://github.com/nedpals/pbssr/blob/master/reports/maintenance/releasing.md)
for publication checks.
