# Test frontend code and built bundles

Use Vitest for fast JavaScript unit tests in Node or `jsdom`, `pbssr-check` to smoke-test compiled bundles inside real Goja, and a browser runner such as Playwright to verify hydration, CSS, forms, and client navigation.

## Vitest unit tests

Vitest runs JavaScript helpers in Node. Add `// @vitest-environment jsdom` for `@nedpals/pbssr/client` mounting and `@nedpals/pbssr/react` hydration tests; keep `@nedpals/pbssr/server` and `@nedpals/pbssr/email` tests in Node unless they touch DOM APIs. From the repository root, `pnpm test` runs the repository's own Vitest suite covering document assembly, escaping, React hydration, email rendering, and Vite builds.

Example consumer test for the server document and client mount seam:

```ts
// src/document.test.ts
// @vitest-environment jsdom
import { afterEach, describe, expect, it } from 'vitest';
import { renderDocument } from '@nedpals/pbssr/server';
import { mountDocument } from '@nedpals/pbssr/client';

afterEach(() => {
  document.head.innerHTML = '';
  document.body.innerHTML = '';
});

describe('document helpers', () => {
  it('assembles SSR markup and hydrates the root', async () => {
    const response = renderDocument(
      '<!doctype html><html><head><!--pbssr-head--></head><body><div id="root"></div></body></html>',
      {
        html: '<p>Ready</p>',
        headHtml: '<title>Ready</title>',
        bootstrap: { ready: true },
      },
    );
    const html = await response.text();
    expect(html).toContain('<title>Ready</title>');
    expect(html).toContain('id="__PB_SSR_DATA__"');

    document.body.innerHTML =
      '<div id="root"><p>Ready</p></div><script id="__PB_SSR_DATA__" type="application/json">{"ready":true}</script>';
    const mode = await mountDocument({
      parse: (raw) => JSON.parse(raw) as { ready: boolean },
      hydrate: (root, state) => {
        expect(root.textContent).toBe('Ready');
        expect(state.ready).toBe(true);
        return 'hydrated' as const;
      },
      render: () => 'client' as const,
    });
    expect(mode).toBe('hydrated');
  });
});
```

Vitest executes in Node/jsdom rather than Goja. Pair it with `pbssr-check` or Go tests to verify Goja compatibility of the compiled bundle.

## Vite dev diagnostics

In fast Node dev mode (`dev.mode: 'node'`), Vite dev SSR runs in Node.js and logs a one-line startup notice. Successful SSR responses include `X-PBSSR-Runtime: node-dev`. When SSR fails (a thrown error, a missing Fetch handler export, or a non-Response return), PBSSR logs the fixed stack trace, sends Vite's error overlay event, and returns an HTTP 500 error page with `Content-Type: text/html; charset=utf-8` and `X-PBSSR-Runtime: node-dev-error`. The page lists the stack, import chain, and suggested fixes, and includes `/@vite/client` so saving a fix reloads it automatically. Set `dev.fallbackToSpa: true` to restore SPA shell fallback; fallback responses carry `X-PBSSR-Runtime: node-dev-fallback` and `X-PBSSR-Dev-Error: 1`.

App-source imports of Node built-ins (`node:fs`, `fs`, `child_process`, and similar) and `.client.*` modules fail fast in Node dev mode with the same unified diagnostic used by production builds: a `pbssr:` headline, project-relative import chain, why the module is unavailable in Goja, and tailored suggested fixes. Imports inside `node_modules` are skipped for Node built-in checks so Vite-externalized packages such as `react-dom/server` continue to work. See [Vite plugin and build targets](../frontend/vite.md#stubs-polyfills-native-imports-and-module-boundaries) and [Development modes](../frontend/vite.md#development-modes-vite-dev).

## Bundle smoke tests with `pbssr-check`

Because Vite's default dev mode (`dev.mode: 'node'`) runs your server entry in Node.js/V8, code that works in `vite dev` can still fail when Goja executes the compiled bundle in production. `pbssr-check` is a standalone Go CLI that loads a built `dist/` tree into a real Goja VM (with no Node process, browser, or running Go backend) to catch manifest, syntax, capability, status, and runtime errors right after `vite build` or in CI.

**When to use `pbssr-check` vs. `go test`:** Use `pbssr-check` as a fast post-build or CI smoke test for bundles that run on PBSSR's core runtime. `pbssr-check` always uses core PBSSR Web APIs with default per-render limits (8 MiB response body, 32 fetches) and outbound `fetch()` disabled. If your app relies on `pbssr/nodejs`, `pbssr/asynccontext`, custom `runtime.Module` extensions, or real Go auth and caching middleware, test it with `go test` using [`pbssrtest` and `fetchtest`](go-tests.md) instead.

Run `pbssr-check` with `go run` (or `go run ./cmd/pbssr-check` inside a checkout of this repository; pass `-h` for flag help and examples):

```sh
# Render an SSR route using the manifest and an in-process JSON fixture:
go run github.com/nedpals/pbssr/cmd/pbssr-check@latest -dir ./web/dist \
  -url https://example.com/ -fixture ./fixtures.json

# Validate manifest, template, bundle init, and callable SSR entry without rendering a URL:
go run github.com/nedpals/pbssr/cmd/pbssr-check@latest -dir ./web/dist -compile-only

# Validate a compiled email bundle (checks manifest + callable render/list exports) or library bundle:
go run github.com/nedpals/pbssr/cmd/pbssr-check@latest -dir ./web/dist -target email
go run github.com/nedpals/pbssr/cmd/pbssr-check@latest -dir ./lib/dist -target library
```

### Fixture JSON format

A fixture file maps request paths to mock responses for in-process `GET` and `HEAD` subrequests (`pbssr-check` always denies outbound Fetch):

```json
{
  "/api/hello": {
    "status": 200,
    "headers": { "Content-Type": "application/json" },
    "body": { "message": "Hello from fixture" }
  }
}
```

- Keys are exact request URIs or paths. Lookup checks the exact URI first and falls back to the path, so `"/api/hello"` also matches `"/api/hello?lang=en"`.
- A string `body` is sent as raw UTF-8 bytes. Any other JSON value is serialized as trimmed JSON with `Content-Type: application/json` when no `Content-Type` header is set.
- `fetch/fetchtest` accepts the same JSON schema, adds method-qualified patterns (such as `"GET /api/hello"` and `"POST /api/posts"`), and matches query strings strictly unless `WithPathFallback()` is enabled.

### CLI flags and output

| Flag | Behavior |
| --- | --- |
| `-dir` | Reads a target manifest (`server/ssr/pbssr-manifest.json`, `server/email/pbssr-manifest.json`, or `server/library/pbssr-manifest.json`), resolving effective generation paths, global name, and `requires` capabilities. Without `-target`, auto-detects a single manifest or prefers SSR in a co-hosted build. |
| `-target` | Selects `ssr`, `email`, or `library` explicitly. Mismatched manifest kinds fail with a `manifest:` error. |
| `-url` | One or more `GET` URLs to render (repeatable or comma-separated; default `http://127.0.0.1/`; pair with `-fixture` when the route calls `fetch()`). Rejected for `email` and `library` targets. |
| `-fixture` | Loads a JSON fixture map for in-process `GET`/`HEAD` subrequests (satisfies `web.fetch.inprocess`). |
| `-status` | Expected HTTP status code for every `-url` in the run (default `200`). Run separate invocations when checking mixed status codes such as `200` and `404`. |
| `-timeout` | Maximum total check duration (default `3s`). |
| `-compile-only` | Validates the manifest, capabilities, Goja initialization, and callable SSR entry without rendering a URL. |
| `-bundle`, `-template` | Override resolved entry and template paths for custom layouts (default bundle without `-dir`: `dist/server/ssr/entry-server.cjs`). |

Output behavior:

- Prints `PASS: Goja rendered HTTP 200 (<bytes> bytes, <duration>ms)` on SSR renders (or `PASS: Goja compiled and initialized ...` for `-compile-only`, `email`, and `library`).
- Prints stage-labeled failures (`manifest:`, `bundle:`, `fixture:`, `render:`, `status:`) and exits non-zero. JavaScript failures include source-mapped TS/JSX frames when the private `.map` file is present.
- Writes `[capability.partial]` notices and JS `[console.warn]` / `[console.error]` output to stderr.

### Goja runtime diagnostics

`pbssr-check` appends a concise `hint:` line after stage errors for common Goja runtime failures:

- **Browser-only globals** (`window`, `document`, `localStorage`, `navigator`, `HTMLElement`): move browser-only code into `useEffect` or a client mount, or stub the dependency with `clientOnlyPackages`/`clientStubs`.
- **Node-only globals** (`Buffer`, `process`, `__dirname`, `__filename`, `require`): use `pbssr/nodejs` for `Buffer`/`process` support or move Node and OS work to your Go host.
- **Denied `fetch()` or network errors**: configure `fetch.AllowRoutes` / `fetch.Config.AllowFetch` on the Go host, or pass `-fixture` to `pbssr-check` for in-process subrequests.
- **`PBSSR_CLIENT_STUB_CALLED` / `PBSSR_NODE_STREAM_UNSUPPORTED`**: a stubbed client-only dependency or `node:stream` API executed during SSR. Gate it behind a client lifecycle or replace it with a server-compatible implementation (for streams, use Web Streams or alias `node:stream` to `readable-stream` via `ssr.polyfills`).

## Browser verification

`pbssr-check` and Go tests do not execute browser JavaScript, apply CSS, or detect hydration mismatches. Run a browser suite (such as Playwright) against both the compiled Go server and Vite dev server to verify:

- SSR HTML with JavaScript disabled
- CSS delivery and hydration without console errors or duplicate fetches
- Client navigation, back/forward history, forms, and offline shell behavior

See [examples/react-vite](../../examples/react-vite/README.md), [examples/routing](../../examples/routing/README.md), [examples/tanstack-router](../../examples/tanstack-router/README.md), and [examples/ssr-fixtures/document_browser_test.go](../../examples/ssr-fixtures/document_browser_test.go) for working Playwright setups.

## Next steps

- [Test Go applications and fixtures](go-tests.md) for `httptest`, `pbssrtest`, `fetchtest`, and `emailtest`.
- [Deploy a PBSSR application](../deployment.md) to run `pbssr-check` in CI before packaging.
