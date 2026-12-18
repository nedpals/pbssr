package ssrfixtures_test

import (
	"encoding/json"
	"github.com/nedpals/playground/pbssr/fetch"
	"github.com/nedpals/playground/pbssr/runtime"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nedpals/playground/pbssr"
)

func buildTanStackExperimentBundle(t *testing.T) string {
	t.Helper()

	modulesDir, err := filepath.Abs("node_modules")
	if err != nil {
		t.Fatalf("resolve fixture node_modules: %v", err)
	}
	if _, err := os.Stat(modulesDir); err != nil {
		t.Skip("fixture node_modules not installed; run pnpm install in pbssr/examples/ssr-fixtures")
	}
	for _, dependency := range []string{"esbuild", "@tanstack/react-router", "@tanstack/react-query"} {
		if _, err := os.Stat(filepath.Join(modulesDir, dependency)); err != nil {
			t.Fatalf("%s not installed in fixture node_modules; run pnpm install --frozen-lockfile in pbssr/examples/ssr-fixtures: %v", dependency, err)
		}
	}

	outFile := filepath.Join(t.TempDir(), "tanstack-app.cjs")
	script := `
const esbuild = require('./node_modules/esbuild');
const stubNodeStream = {
  name: 'stub-node-stream',
  setup(build) {
    build.onResolve({ filter: /^node:stream$/ }, (args) => ({
      path: args.path,
      namespace: 'stub-node-stream',
    }));
    build.onLoad({ filter: /.*/, namespace: 'stub-node-stream' }, () => ({
      contents: 'export const Readable = {}; export const PassThrough = {};',
      loader: 'js',
    }));
  },
};
esbuild.build({
  entryPoints: ['src/tanstack-app.tsx'],
  outfile: process.argv[1],
  bundle: true,
  format: 'iife',
  globalName: '__PB_SSR__',
  target: 'es2020',
  platform: 'browser',
  conditions: ['worker', 'browser', 'module', 'import', 'default'],
  nodePaths: [process.argv[2]],
  jsx: 'automatic',
  define: { 'process.env.NODE_ENV': '"production"' },
  plugins: [stubNodeStream],
  footer: {
    js: "if (typeof globalThis !== 'undefined' && typeof __PB_SSR__ !== 'undefined') { globalThis.__PB_SSR__ = __PB_SSR__; }",
  },
}).catch((err) => {
  console.error(err);
  process.exit(1);
});
`
	cmd := exec.Command("node", "-e", script, outFile, modulesDir)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("failed to bundle tanstack-app.tsx: %v\n%s", err, string(out))
	}
	return outFile
}

func TestTanStackRouterInGoja(t *testing.T) {
	bundlePath := buildTanStackExperimentBundle(t)

	apiHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/hello" {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{"message": "from-go-api"})
			return
		}
		http.NotFound(w, r)
	})

	r := pbssr.New(pbssr.Config{
		Runtime: runtime.Config{
			Bundle:        runtime.BundleFile(bundlePath).WithDevReload(),
			MaxConcurrent: 4,
		},
		Fetch: fetch.Config{
			AllowFetch: allowFixtureRoutes("GET /api/hello"),
			Handler:    apiHandler,
		},
	})
	defer r.Close()

	// 1. Home route with loader fetch('/api/hello'), head tags, and router dehydration.
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/", nil)
	resp, err := r.Fetch(req, pbssr.FetchOptions{})
	if err != nil {
		t.Fatalf("Fetch /: %v", err)
	}
	body := string(readBody(t, resp))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", resp.StatusCode, body)
	}
	if !strings.Contains(body, "Home: <!-- -->from-go-api") && !strings.Contains(body, "Home: from-go-api") {
		t.Fatalf("expected loader data in body, got:\n%s", body)
	}
	if !strings.Contains(body, "<title>Home - TanStack Goja</title>") {
		t.Fatalf("expected route head title in body, got:\n%s", body)
	}
	if !strings.Contains(body, `$_TSR.router=`) || !strings.Contains(body, `"from-go-api"`) {
		t.Fatalf("expected dehydrated router state in body, got:\n%s", body)
	}
	if !strings.Contains(body, "queryClientState") {
		t.Fatalf("expected dehydrated queryClientState in $_TSR.router, got:\n%s", body)
	}

	// 1b. Verify real browser hydration via JSDOM + React 19 hydrateRoot + <RouterClient />.
	verifyTanStackJSDOMHydration(t, body)

	// 2. Explicit redirect route (/old -> /).
	req = httptest.NewRequest(http.MethodGet, "http://127.0.0.1/old", nil)
	resp, err = r.Fetch(req, pbssr.FetchOptions{})
	if err != nil {
		t.Fatalf("Fetch /old: %v", err)
	}
	_ = readBody(t, resp)
	if resp.StatusCode != http.StatusTemporaryRedirect && resp.StatusCode != http.StatusFound {
		t.Fatalf("expected 307 or 302 on /old, got %d", resp.StatusCode)
	}
	if loc := resp.Header.Get("Location"); loc != "/" {
		t.Fatalf("expected Location=/, got %q", loc)
	}

	// 3. validateSearch canonicalization redirect (/search?q=bad -> /search).
	req = httptest.NewRequest(http.MethodGet, "http://127.0.0.1/search?q=bad", nil)
	resp, err = r.Fetch(req, pbssr.FetchOptions{})
	if err != nil {
		t.Fatalf("Fetch /search?q=bad: %v", err)
	}
	_ = readBody(t, resp)
	if resp.StatusCode != http.StatusTemporaryRedirect {
		t.Fatalf("expected 307 on /search?q=bad, got %d", resp.StatusCode)
	}
	if loc := resp.Header.Get("Location"); loc != "/search" {
		t.Fatalf("expected Location=/search, got %q", loc)
	}

	// 4. 404 notFound route (/missing).
	req = httptest.NewRequest(http.MethodGet, "http://127.0.0.1/missing", nil)
	resp, err = r.Fetch(req, pbssr.FetchOptions{})
	if err != nil {
		t.Fatalf("Fetch /missing: %v", err)
	}
	mBody := string(readBody(t, resp))
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 on /missing, got %d: %s", resp.StatusCode, mBody)
	}
	if !strings.Contains(mBody, "404 Not Found") {
		t.Fatalf("expected 404 Not Found component in body, got:\n%s", mBody)
	}
}

func verifyTanStackJSDOMHydration(t *testing.T, ssrHTML string) {
	t.Helper()

	modulesDir, err := filepath.Abs("node_modules")
	if err != nil {
		t.Fatalf("resolve fixture node_modules: %v", err)
	}
	if _, err := os.Stat(filepath.Join(modulesDir, "jsdom")); err != nil {
		t.Fatalf("jsdom not installed in fixture node_modules; run pnpm install --frozen-lockfile in pbssr/examples/ssr-fixtures: %v", err)
	}

	clientBundlePath := filepath.Join(t.TempDir(), "tanstack-client.cjs")
	buildScript := `
const esbuild = require('./node_modules/esbuild');
const stubNodeStream = {
  name: 'stub-node-stream',
  setup(build) {
    build.onResolve({ filter: /^node:stream$/ }, (args) => ({
      path: args.path,
      namespace: 'stub-node-stream',
    }));
    build.onLoad({ filter: /.*/, namespace: 'stub-node-stream' }, () => ({
      contents: 'export const Readable = {}; export const PassThrough = {};',
      loader: 'js',
    }));
  },
};
esbuild.build({
  stdin: {
    contents: [
      "import React from 'react';",
      "import { hydrateRoot } from 'react-dom/client';",
      "import { RouterClient } from '@tanstack/react-router/ssr/client';",
      "import { createAppRouter } from './src/tanstack-app';",
      "const router = createAppRouter();",
      "const hydrationErrors = [];",
      "window.__PB_HYDRATION__ = { router, errors: hydrationErrors };",
      "hydrateRoot(document, React.createElement(RouterClient, { router }), {",
      "  onRecoverableError(error) {",
      "    hydrationErrors.push(error instanceof Error ? (error.stack || error.message) : String(error));",
      "  },",
      "});",
    ].join('\n'),
    resolveDir: process.cwd(),
    loader: 'tsx',
  },
  outfile: process.argv[1],
  bundle: true,
  format: 'iife',
  target: 'es2020',
  platform: 'browser',
  conditions: ['browser', 'module', 'import', 'default'],
  nodePaths: [process.argv[2]],
  define: { 'process.env.NODE_ENV': '"production"' },
  plugins: [
    stubNodeStream,
    {
      name: 'single-react',
      setup(build) {
        build.onResolve({ filter: /^(react|react-dom)(\/.*)?$/ }, (args) => {
          if (args.pluginData && args.pluginData.singleReact) return null;
          return build.resolve(args.path, {
            resolveDir: process.argv[2],
            kind: args.kind,
            pluginData: { singleReact: true },
          });
        });
      },
    },
  ],
}).catch((err) => {
  console.error(err);
  process.exit(1);
});
`
	buildCmd := exec.Command("node", "-e", buildScript, clientBundlePath, modulesDir)
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("failed to bundle tanstack client hydration entry: %v\n%s", err, string(out))
	}

	htmlPath := filepath.Join(t.TempDir(), "ssr.html")
	if err := os.WriteFile(htmlPath, []byte(ssrHTML), 0o600); err != nil {
		t.Fatalf("write ssr.html: %v", err)
	}

	jsdomScript := `
const fs = require('fs');
const path = require('path');
const { JSDOM } = require(path.join(process.argv[3], 'jsdom'));

const html = fs.readFileSync(process.argv[1], 'utf8');
const clientBundle = fs.readFileSync(process.argv[2], 'utf8');

const dom = new JSDOM(html, {
  url: 'http://127.0.0.1/',
  runScripts: 'dangerously',
});

const fetchCalls = [];
dom.window.fetch = async (input) => {
  const url = typeof input === 'string' ? input : input.url;
  fetchCalls.push(url);
  throw new Error('Unexpected fetch during hydration: ' + url);
};
if (!dom.window.TextEncoder) dom.window.TextEncoder = globalThis.TextEncoder;
if (!dom.window.TextDecoder) dom.window.TextDecoder = globalThis.TextDecoder;
if (!dom.window.MessageChannel) dom.window.MessageChannel = globalThis.MessageChannel;
if (!dom.window.structuredClone) dom.window.structuredClone = globalThis.structuredClone;
dom.window.scrollTo = () => {};

async function main() {
  if (!dom.window.$_TSR || !dom.window.$_TSR.router) {
    throw new Error('$_TSR.router was not initialized by SSR inline scripts');
  }
  dom.window.eval(clientBundle);

  // Wait for RouterClient hydrationPromise ($_TSR.h() deletes $_TSR) and React 19 hydrateRoot commit.
  const deadline = Date.now() + 3000;
  while (Date.now() < deadline) {
    const h = dom.window.__PB_HYDRATION__;
    const qc = h?.router?.options?.context?.queryClient;
    const cached = qc?.getQueryData(['hello']);
    const h1 = dom.window.document.querySelector('h1');
    if (!dom.window.$_TSR && cached && cached.message === 'from-go-api' && h1 && h1.textContent.includes('from-go-api')) {
      // Give React one extra macrotask turn to surface any recoverable hydration errors.
      await new Promise((r) => setTimeout(r, 50));
      break;
    }
    await new Promise((r) => setTimeout(r, 10));
  }

  const h = dom.window.__PB_HYDRATION__;
  if (!h) throw new Error('__PB_HYDRATION__ missing');
  if (dom.window.$_TSR) {
    throw new Error('$_TSR was not cleaned up; RouterClient hydration did not finish');
  }
  if (h.errors.length > 0) {
    throw new Error('Hydration errors detected:\n' + h.errors.join('\n---\n'));
  }
  if (fetchCalls.length > 0) {
    throw new Error('Unexpected duplicate fetch calls during hydration: ' + JSON.stringify(fetchCalls));
  }
  const qc = h.router.options.context.queryClient;
  const cached = qc.getQueryData(['hello']);
  if (!cached || cached.message !== 'from-go-api') {
    throw new Error('Query cache not restored from $_TSR.router: ' + JSON.stringify(cached));
  }
  const h1 = dom.window.document.querySelector('h1');
  if (!h1 || !h1.textContent.includes('from-go-api')) {
    throw new Error('Hydrated DOM missing from-go-api: ' + (h1 ? h1.textContent : 'no h1'));
  }
  qc.clear();
  dom.window.close();
  process.exit(0);
}

main().catch((err) => {
  console.error(err);
  process.exit(1);
});
`
	runCmd := exec.Command("node", "-e", jsdomScript, htmlPath, clientBundlePath, modulesDir)
	if out, err := runCmd.CombinedOutput(); err != nil {
		t.Fatalf("JSDOM hydration verification failed: %v\n%s", err, string(out))
	}
}
