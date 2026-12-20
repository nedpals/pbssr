import fs from 'node:fs';
import { execFileSync } from 'node:child_process';
import { fileURLToPath } from 'node:url';
import os from 'node:os';
import path from 'node:path';
import vm from 'node:vm';
import { build, createLogger, createServer, type Plugin } from 'vite';
import { afterEach, describe, expect, it, vi } from 'vitest';
import pbssrDefault, {
  createFailFastStubSource,
  createNodeStreamStubSource,
  nodeStreamStubs,
  PBSSR_CLIENT_STUB_CALLED,
  PBSSR_NATIVE_MODULE_UNAVAILABLE,
  pbssr,
  type PbSsrNativeBuildEvent,
} from '../vite.js';
import nodeStreamStubDefault, {
  addAbortSignal,
  compose,
  destroy,
  Duplex,
  finished,
  NODE_STREAM_UNSUPPORTED_CODE,
  PassThrough,
  pipeline,
  Readable,
  Stream,
  Transform,
  Writable,
} from '../node-stream-stub.js';
import {
  createBoundaryGuardPlugin,
  createClientStubPlugin,
  createGojaStageDir,
  extractFetchHandler,
  filterInheritedPlugins,
  matchesPattern,
  resolveEntryPath,
  shouldHandleDevRequest,
} from '../vite-internal.js';
import { createNodeDevSupport } from '../vite-dev.js';
import { resolvePbSsrConfig } from '../vite-config.js';

const tempDirs: string[] = [];

function makeTempDir(): string {
  const dir = fs.realpathSync(fs.mkdtempSync(path.join(os.tmpdir(), 'pbssr-vite-plugin-test-')));
  tempDirs.push(dir);
  return dir;
}

afterEach(() => {
  while (tempDirs.length > 0) {
    const dir = tempDirs.pop();
    if (dir && fs.existsSync(dir)) {
      fs.rmSync(dir, { recursive: true, force: true });
    }
  }
});

function expectGenerationManifest(
  manifest: Record<string, unknown>,
  distDir: string,
  expected: Record<string, unknown>,
  options: { template?: boolean; map?: boolean; targetDir?: string } = {},
): void {
  expect(manifest).toMatchObject(expected);
  const generation = manifest.generation as Record<string, unknown> | undefined;
  expect(generation).toBeDefined();
  expect(generation!.id).toMatch(/^gen-/);
  expect(generation!.dir).toBe(`${options.targetDir ?? 'server/ssr'}/.pbssr-generations/${generation!.id as string}`);
  expect(typeof generation!.entry).toBe('string');
  expect((generation!.entry as string).startsWith(`${generation!.dir as string}/`)).toBe(true);
  expect(fs.existsSync(path.join(distDir, generation!.entry as string))).toBe(true);
  if (options.map === false) {
    expect(generation!.map).toBeUndefined();
  } else {
    expect(generation!.map).toBe(`${generation!.entry as string}.map`);
    expect(fs.existsSync(path.join(distDir, generation!.map as string))).toBe(true);
  }
  if (options.template === false) {
    expect(generation!.template).toBeUndefined();
  } else {
    expect(generation!.template).toBe(`${generation!.dir as string}/index.html`);
    expect(fs.existsSync(path.join(distDir, generation!.template as string))).toBe(true);
  }
}

describe('generation staging housekeeping', () => {
  it('removes stale interrupted stage directories while leaving fresh stages', () => {
    const root = makeTempDir();
    const generationsRoot = path.join(root, 'dist/server/ssr/.pbssr-generations');
    const stale = path.join(generationsRoot, '.stage-stale');
    const fresh = path.join(generationsRoot, '.stage-fresh');
    fs.mkdirSync(stale, { recursive: true });
    fs.mkdirSync(fresh, { recursive: true });
    const old = new Date(Date.now() - 48 * 60 * 60 * 1000);
    fs.utimesSync(stale, old, old);

    const { stageDir } = createGojaStageDir(path.join(root, 'dist/server/ssr'), 'entry.cjs');
    expect(fs.existsSync(stale)).toBe(false);
    expect(fs.existsSync(fresh)).toBe(true);
    expect(fs.existsSync(stageDir)).toBe(true);
  });
});

describe('matchesPattern', () => {
  it('matches exact strings and subpath prefixes without false positives', () => {
    const patterns = ['leaflet', /^@codemirror\//];
    expect(matchesPattern('leaflet', patterns)).toBe(true);
    expect(matchesPattern('leaflet/dist/leaflet.css', patterns)).toBe(true);
    expect(matchesPattern('leaflet-draw', patterns)).toBe(false);
    expect(matchesPattern('@codemirror/state', patterns)).toBe(true);
    expect(matchesPattern('react', patterns)).toBe(false);
  });
});

describe('createClientStubPlugin', () => {
  it('stubs clientOnlyPackages as fail-fast proxy modules that throw on runtime access', () => {
    const plugin = createClientStubPlugin(['browser-only', /^@browser\//]);
    const resolveId = plugin.resolveId as (id: string) => string | null;
    const load = plugin.load as (id: string) => string | null;

    const resolved = resolveId('browser-only/sub');
    expect(resolved).toBe('\0pbssr-stub:browser-only/sub');
    const source = load(resolved!);
    expect(source).toContain(PBSSR_CLIENT_STUB_CALLED);
    expect(source).toContain('browser-only/sub');

    expect(resolveId('@browser/widget')).toBe('\0pbssr-stub:@browser/widget');
    expect(resolveId('react')).toBeNull();
    expect(load('some-other-id')).toBeNull();
  });

  it('supports custom ESM source and structured fail-fast stubs via clientStubs', () => {
    const plugin = createClientStubPlugin([], {
      'my-client-lib': 'export const init = () => "ok"; export default {};',
      'fail-fast-lib': { exports: ['renderMap', 'MapWidget'], reason: 'Render placeholder on server.' },
    });
    const resolveId = plugin.resolveId as (id: string) => string | null;
    const load = plugin.load as (id: string) => string | null;

    const resolvedExact = resolveId('my-client-lib');
    expect(resolvedExact).toBe('\0pbssr-stub:my-client-lib');
    expect(load(resolvedExact!)).toBe('export const init = () => "ok"; export default {};');

    const resolvedSubpath = resolveId('my-client-lib/sub');
    expect(resolvedSubpath).toBe('\0pbssr-stub:my-client-lib/sub');
    expect(load(resolvedSubpath!)).toBe('export const init = () => "ok"; export default {};');

    const resolvedFailFast = resolveId('fail-fast-lib');
    expect(resolvedFailFast).toBe('\0pbssr-stub:fail-fast-lib');
    const failFastSource = load(resolvedFailFast!);
    expect(failFastSource).toContain('export const renderMap');
    expect(failFastSource).toContain('export const MapWidget');
    expect(failFastSource).toContain('Render placeholder on server.');
    expect(failFastSource).toContain(PBSSR_CLIENT_STUB_CALLED);
  });
});

describe('createBoundaryGuardPlugin', () => {
  it('rejects server-only entrypoints in client mode and allows browser entrypoints and ssr mode', () => {
    const plugin = createBoundaryGuardPlugin('client');
    const resolveId = plugin.resolveId as (
      id: string,
      importer?: string,
      opts?: { ssr?: boolean },
    ) => string | null;

    for (const specifier of ['@nedpals/pbssr/server', '@nedpals/pbssr/react-server', '@nedpals/pbssr/vite', 'server-only']) {
      expect(() => resolveId(specifier, '/app/src/client.ts', { ssr: false })).toThrow(
        new RegExp(`cannot import server-only module "${specifier}".*imported from /app/src/client\\.ts`),
      );
      expect(resolveId(specifier, '/app/src/entry-server.ts', { ssr: true })).toBeNull();
    }

    expect(resolveId('@nedpals/pbssr/client', '/app/src/client.ts', { ssr: false })).toBeNull();
    expect(resolveId('@nedpals/pbssr/react', '/app/src/client.ts', { ssr: false })).toBeNull();
    expect(resolveId('pbssr/nodejs', '/app/src/client.ts', { ssr: false })).toBeNull();
  });

  it('rejects unstubbed Node.js built-ins in ssr mode with actionable hints', () => {
    const plugin = createBoundaryGuardPlugin('ssr');
    const resolveId = plugin.resolveId as (id: string, importer?: string) => string | null;

    expect(() => resolveId('node:fs', '/app/src/entry-server.ts')).toThrow(
      /Goja SSR runtime does not include Node\.js built-in "node:fs".*imported from \/app\/src\/entry-server\.ts/,
    );
    expect(() => resolveId('node:fs', '/app/src/entry-server.ts')).toThrow(
      /Import chain: \/app\/src\/entry-server\.ts -> node:fs[\s\S]*Why:[\s\S]*Suggested fixes:[\s\S]*Go backend/,
    );
    expect(() => resolveId('fs', '/app/src/entry-server.ts')).toThrow(
      /Goja SSR runtime does not include Node\.js built-in "fs"/,
    );
    expect(() => resolveId('node:buffer', '/app/src/entry-server.ts')).toThrow(/pbssr\/nodejs/);
    expect(() => resolveId('node:stream', '/app/src/entry-server.ts')).toThrow(/nodeStreamStubs\(\).*readable-stream/);
    expect(() => resolveId('app:secret', '/app/src/entry-server.ts')).toThrow(
      /undeclared native import "app:secret"[\s\S]*Import chain: \/app\/src\/entry-server\.ts -> app:secret[\s\S]*Why:[\s\S]*Suggested fixes:[\s\S]*ssr\.nativeModules/,
    );
    expect(resolveId('\0pbssr-stub:node:stream', '/app/src/entry-server.ts')).toBeNull();
    expect(resolveId('react', '/app/src/entry-server.ts')).toBeNull();
  });
});

describe('resolveEntryPath', () => {
  it('auto-detects entry-server extension when entry is omitted', () => {
    const root = makeTempDir();
    fs.mkdirSync(path.join(root, 'src'), { recursive: true });
    const tsEntry = path.join(root, 'src/entry-server.ts');
    fs.writeFileSync(tsEntry, 'export default {};');

    expect(resolveEntryPath(root)).toBe(tsEntry);
  });

  it('throws a clear error when explicit or default entry is missing', () => {
    const root = makeTempDir();
    expect(() => resolveEntryPath(root)).toThrow(/server entry is missing/);
    expect(() => resolveEntryPath(root)).toThrow(/fetch\(request, context\)/);
    expect(() => resolveEntryPath(root)).toThrow(/pbssr\(\{ ssr: \{ entry: '\.\.\.' \} \}\)/);
    expect(() => resolveEntryPath(root, 'src/custom-ssr.ts')).toThrow(/custom-ssr\.ts/);
    expect(() => resolveEntryPath(root, 'src/custom-ssr.ts')).toThrow(/pbssr\(\{ ssr: \{ entry: '\.\.\.' \} \}\)/);
  });
});

describe('filterInheritedPlugins', () => {
  it('removes vite internal plugins and excluded plugin names', () => {
    const plugins: Plugin[] = [
      { name: 'vite:resolve' },
      { name: 'native:manifest-compatible' },
      { name: 'builtin:vite-json' },
      { name: 'pbssr' },
      { name: 'vite-plugin-pwa' },
      { name: 'custom-user-plugin' },
    ];

    const inherited = filterInheritedPlugins([plugins]);
    expect(inherited.map((p) => p.name)).toEqual(['custom-user-plugin']);
  });
});

describe('shouldHandleDevRequest and extractFetchHandler', () => {
  it('filters dev SSR requests to GET/HEAD HTML navigations without asset extensions', () => {
    expect(shouldHandleDevRequest('GET', '/about?foo=1', 'text/html,application/xhtml+xml')).toBe(true);
    expect(shouldHandleDevRequest('HEAD', '/', 'text/html')).toBe(true);
    expect(shouldHandleDevRequest('POST', '/about', 'text/html')).toBe(false);
    expect(shouldHandleDevRequest('GET', '/about', 'application/json')).toBe(false);
    expect(shouldHandleDevRequest('GET', '/api/users', 'text/html')).toBe(false);
    expect(shouldHandleDevRequest('GET', '/_/admin', 'text/html')).toBe(false);
    expect(shouldHandleDevRequest('GET', '/@vite/client', 'text/html')).toBe(false);
    expect(shouldHandleDevRequest('GET', '/src/main.ts', 'text/html')).toBe(false);
    expect(shouldHandleDevRequest('GET', '/node_modules/pkg/index.js', 'text/html')).toBe(false);
    expect(shouldHandleDevRequest('GET', '/__vite_ping', 'text/html')).toBe(false);
    expect(shouldHandleDevRequest('GET', '/favicon.ico', 'text/html')).toBe(false);
  });

  it('extracts default fn, default.fetch, or named fetch handlers', () => {
    const fn = () => new Response('ok');
    expect(extractFetchHandler({ default: fn })).toBe(fn);
    expect(extractFetchHandler({ fetch: fn })).toBe(fn);
    const objHandler = extractFetchHandler({ default: { fetch: fn } });
    expect(typeof objHandler).toBe('function');
    expect(extractFetchHandler({})).toBeUndefined();
  });
});

describe('pbssr plugin integration', () => {
  it('exports pbssr as both named and default export', () => {
    expect(pbssrDefault).toBe(pbssr);
  });

  it('builds client bundle, IIFE SSR bundle, and minimal pbssr-manifest.json', async () => {
    const root = makeTempDir();
    fs.mkdirSync(path.join(root, 'src'), { recursive: true });

    fs.writeFileSync(
      path.join(root, 'index.html'),
      `<!doctype html>
<html>
  <head><title>Test</title></head>
  <body>
    <div id="app"></div>
    <script type="module" src="/src/entry-client.ts"></script>
  </body>
</html>
`,
    );

    fs.writeFileSync(
      path.join(root, 'src/entry-client.ts'),
      `document.getElementById('app')!.textContent = 'client';\n`,
    );

    fs.writeFileSync(
      path.join(root, 'src/entry-server.ts'),
      `import browserOnly from 'some-browser-only-lib';
import { customHelper } from 'custom-browser-lib';

export function fetch(req: { url: string }) {
  return new Response(\`hello:\${customHelper()}:\${typeof browserOnly}:\${process.env.NODE_ENV}:\${req.url}\`);
}
`,
    );

    await build({
      configFile: false,
      root,
      logLevel: 'silent',
      plugins: [
        pbssr({
          enableInTest: true,
          ssr: {
            clientOnlyPackages: ['some-browser-only-lib'],
            clientStubs: {
              'custom-browser-lib': 'export const customHelper = () => "stubbed"; export default {};',
            },
          },
        }),
      ],
    });

    const distDir = path.join(root, 'dist');
    const clientDir = path.join(distDir, 'client');
    const ssrBundlePath = path.join(distDir, 'server/ssr/entry-server.cjs');

    expect(fs.existsSync(path.join(clientDir, 'index.html'))).toBe(true);
    expect(fs.existsSync(path.join(distDir, 'index.html'))).toBe(false);
    expect(fs.existsSync(ssrBundlePath)).toBe(true);
    expect(fs.existsSync(path.join(distDir, 'server/template.html'))).toBe(false);
    expect(fs.existsSync(path.join(clientDir, '.vite/manifest.json'))).toBe(false);

    const descriptor = JSON.parse(fs.readFileSync(path.join(distDir, 'server/ssr/pbssr-manifest.json'), 'utf8'));
    expectGenerationManifest(descriptor, distDir, {
      version: 2,
      kind: 'ssr',
      clientDir: 'client',
      entry: 'server/ssr/entry-server.cjs',
      global: '__PB_SSR__',
      template: 'client/index.html',
    });
    expect(fs.lstatSync(path.join(distDir, 'server/ssr/pbssr-manifest.json')).isSymbolicLink()).toBe(false);
    expect(fs.readFileSync(ssrBundlePath, 'utf8')).toContain(
      `//# sourceMappingURL=.pbssr-generations/${descriptor.generation.id}/entry-server.cjs.map`,
    );

    // Server builds emit private external source maps in server/ by default and never into client/.
    const ssrMapPath = `${ssrBundlePath}.map`;
    expect(fs.existsSync(ssrMapPath)).toBe(true);
    const parsedMap = JSON.parse(fs.readFileSync(ssrMapPath, 'utf8')) as { version: number; sources: string[] };
    expect(parsedMap.version).toBe(3);
    expect(parsedMap.sources.some((s) => s.includes('entry-server.ts'))).toBe(true);
    for (const entry of fs.readdirSync(clientDir, { recursive: true, withFileTypes: true })) {
      expect(entry.name.endsWith('.map')).toBe(false);
    }

    const bundleCode = fs.readFileSync(ssrBundlePath, 'utf8');
    const sandbox: Record<string, unknown> = { Response };
    sandbox.globalThis = sandbox;
    vm.runInNewContext(bundleCode, sandbox);

    const ssrGlobal = sandbox.__PB_SSR__ as {
      fetch: (req: { url: string }) => Response;
    };
    expect(ssrGlobal).toBeDefined();
    expect(typeof ssrGlobal.fetch).toBe('function');
    const response = ssrGlobal.fetch({ url: '/about' });
    expect(response.status).toBe(200);
    expect(await response.text()).toBe('hello:stubbed:object:production:/about');

    // Verify the actual Vite output executes inside Goja via pbssr-check -dir.
    const checked = execFileSync('go', ['run', './cmd/pbssr-check', '-dir', distDir], {
      cwd: fileURLToPath(new URL('../../', import.meta.url)),
      encoding: 'utf8',
      timeout: 120_000,
    });
    expect(checked).toContain('PASS: Goja rendered HTTP 200');
  }, 120_000);

  it('sets process.env.NODE_ENV to development when Vite mode is development', async () => {
    const root = makeTempDir();
    fs.writeFileSync(path.join(root, 'index.html'), '<div id="root"></div><script type="module" src="/client.js"></script>');
    fs.writeFileSync(path.join(root, 'client.js'), 'console.log("client")');
    fs.writeFileSync(path.join(root, 'handler.ts'), 'export default () => new Response(process.env.NODE_ENV);');

    await build({
      configFile: false,
      root,
      mode: 'development',
      logLevel: 'silent',
      plugins: [pbssr({ enableInTest: true, ssr: { entry: 'handler.ts' } })],
    });

    const bundleCode = fs.readFileSync(path.join(root, 'dist/server/ssr/entry-server.cjs'), 'utf8');
    const sandbox: Record<string, unknown> = { Response };
    sandbox.globalThis = sandbox;
    vm.runInNewContext(bundleCode, sandbox);
    const ssrGlobal = sandbox.__PB_SSR__ as (() => Response) | { default: () => Response };
    const handler = typeof ssrGlobal === 'function' ? ssrGlobal : ssrGlobal.default;
    expect(await handler().text()).toBe('development');
  }, 120_000);

  it('builds a portable createRequestHandler bundle that runs in an isolated VM', async () => {
    const root = makeTempDir();
    fs.writeFileSync(path.join(root, 'index.html'), '<div id="root"></div><script type="module" src="/client.js"></script>');
    fs.writeFileSync(path.join(root, 'client.js'), 'console.log("client")');
    const helper = fileURLToPath(new URL('../server.ts', import.meta.url));
    fs.writeFileSync(
      path.join(root, 'handler.ts'),
      `import { createRequestHandler } from ${JSON.stringify(helper)}; export default createRequestHandler(() => ({ html: '<p>portable</p>' }));`,
    );

    await build({
      configFile: false,
      root,
      logLevel: 'silent',
      plugins: [pbssr({ enableInTest: true, ssr: { entry: 'handler.ts' } })],
    });

    const bundleCode = fs.readFileSync(path.join(root, 'dist/server/ssr/entry-server.cjs'), 'utf8');
    const sandbox: Record<string, unknown> = { Response, Headers };
    sandbox.globalThis = sandbox;
    vm.runInNewContext(bundleCode, sandbox);
    const ssrGlobal = sandbox.__PB_SSR__ as
      | ((req: Request, ctx: { template: string }) => Promise<Response>)
      | { default: (req: Request, ctx: { template: string }) => Promise<Response> };
    const handler = typeof ssrGlobal === 'function' ? ssrGlobal : ssrGlobal.default;
    const template = fs.readFileSync(path.join(root, 'dist/client/index.html'), 'utf8');
    const res = await handler(new Request('https://example.test/'), { template });
    expect(res.status).toBe(200);
    expect(await res.text()).toContain('<div id="root"><p>portable</p></div>');

    // Verify createRequestHandler + pbssr-manifest.json + index.html template in real Goja.
    const checked = execFileSync('go', ['run', './cmd/pbssr-check', '-dir', path.join(root, 'dist')], {
      cwd: fileURLToPath(new URL('../../', import.meta.url)),
      encoding: 'utf8',
      timeout: 120_000,
    });
    expect(checked).toContain('PASS: Goja rendered HTTP 200');
  }, 120_000);

  it('serves SSR HTML in Vite dev server with X-PBSSR-Runtime and returns a 500 error page on failure by default', async () => {
    const root = makeTempDir();
    fs.mkdirSync(path.join(root, 'src'), { recursive: true });
    fs.writeFileSync(
      path.join(root, 'index.html'),
      '<!doctype html><html><head><title>App</title></head><body><div id="root"><!--ssr-outlet--></div></body></html>',
    );
    fs.writeFileSync(
      path.join(root, 'src/entry-server.ts'),
      `export default function (request: Request, context: { template: string }) {
  const url = new URL(request.url);
  if (url.pathname === '/boom') throw new Error('ssr boom <script>alert("xss")</script>');
  return new Response(context.template.replace('<!--ssr-outlet-->', '<p>dev:' + url.pathname + '</p>'), {
    status: 200,
    headers: { 'content-type': 'text/html; charset=utf-8', 'x-ssr': '1' },
  });
}`,
    );

    const logger = createLogger('info', { allowClearScreen: false });
    const infoLogs: string[] = [];
    const errorLogs: string[] = [];
    vi.spyOn(logger, 'info').mockImplementation((msg) => {
      infoLogs.push(String(msg));
    });
    vi.spyOn(logger, 'warn').mockImplementation(() => {});
    vi.spyOn(logger, 'error').mockImplementation((msg) => {
      errorLogs.push(String(msg));
    });
    const server = await createServer({
      configFile: false,
      root,
      customLogger: logger,
      server: { host: '127.0.0.1', port: 0 },
      plugins: [pbssr()],
    });
    await server.listen();
    const wsSendSpy = vi.spyOn(server.ws, 'send');
    try {
      expect(
        infoLogs.some(
          (msg) =>
            msg.includes('Vite dev SSR runs in Node.js') &&
            msg.includes('mode: "native"') &&
            msg.includes('pbssr-check'),
        ),
      ).toBe(true);

      const base = server.resolvedUrls!.local[0]!.replace(/\/$/, '');

      const ssrRes = await fetch(`${base}/hello`, { headers: { accept: 'text/html' } });
      expect(ssrRes.status).toBe(200);
      expect(ssrRes.headers.get('x-ssr')).toBe('1');
      expect(ssrRes.headers.get('x-pbssr-runtime')).toBe('node-dev');
      const ssrBody = await ssrRes.text();
      expect(ssrBody).toContain('<p>dev:/hello</p>');
      expect(ssrBody).toContain('/@vite/client');

      const errorRes = await fetch(`${base}/boom`, { headers: { accept: 'text/html' } });
      expect(errorRes.status).toBe(500);
      expect(errorRes.headers.get('content-type')).toBe('text/html; charset=utf-8');
      expect(errorRes.headers.get('x-pbssr-runtime')).toBe('node-dev-error');
      const errorBody = await errorRes.text();
      expect(errorBody).toContain('ssr boom');
      expect(errorBody).toContain('&lt;script&gt;alert(&quot;xss&quot;)&lt;/script&gt;');
      expect(errorBody).not.toContain('alert("xss")');
      expect(errorBody).toContain('<script type="module" src="/@vite/client"></script>');
      expect(errorBody).toContain('Suggested fixes');
      expect(errorBody).toContain('Server-side rendering failed');
      expect(errorBody).not.toContain('<!--ssr-outlet-->');
      expect(errorLogs.some((msg) => msg.includes('ssr boom'))).toBe(true);
      expect(wsSendSpy).toHaveBeenCalledWith(
        expect.objectContaining({
          type: 'error',
          err: expect.objectContaining({ message: expect.stringContaining('ssr boom') }),
        }),
      );

      // GET /index.html keeps serving the bare SPA shell even when SSR fails.
      const shellRes = await fetch(`${base}/index.html`, { headers: { accept: 'text/html' } });
      expect(shellRes.status).toBe(200);
      expect(shellRes.headers.get('x-pbssr-runtime')).toBeNull();
      expect(await shellRes.text()).toContain('<!--ssr-outlet-->');
    } finally {
      await server.close();
    }

  }, 120_000);

  it('resolves relative fetch(/api/...) with cookies and passes dev.context in Vite dev SSR', async () => {
    const root = makeTempDir();
    fs.mkdirSync(path.join(root, 'src'), { recursive: true });
    fs.writeFileSync(
      path.join(root, 'index.html'),
      '<!doctype html><html><head><title>App</title></head><body><div id="root"><!--ssr-outlet--></div></body></html>',
    );
    fs.writeFileSync(
      path.join(root, 'src/entry-server.ts'),
      `export default async function (_request: Request, context: { template: string; requestId?: string }) {
  const apiRes = await fetch('/api/greeting');
  const data = await apiRes.json() as { greeting: string };
  return new Response(
    context.template.replace('<!--ssr-outlet-->', \`<p>\${data.greeting}:\${context.requestId ?? 'missing'}</p>\`),
    { status: 200, headers: { 'content-type': 'text/html; charset=utf-8' } },
  );
}`,
    );

    const apiPlugin: Plugin = {
      name: 'test-api',
      configureServer(server) {
        server.middlewares.use('/api/greeting', (req, res) => {
          res.setHeader('content-type', 'application/json');
          res.end(JSON.stringify({ greeting: `cookie=${req.headers.cookie ?? 'none'}` }));
        });
      },
    };

    const server = await createServer({
      configFile: false,
      root,
      logLevel: 'silent',
      server: { host: '127.0.0.1', port: 0 },
      plugins: [
        apiPlugin,
        pbssr({
          dev: {
            context: (req) => ({ requestId: String(req.headers['x-req-id'] ?? 'none') }),
          },
        }),
      ],
    });
    await server.listen();
    try {
      const base = server.resolvedUrls!.local[0]!.replace(/\/$/, '');
      const res = await fetch(`${base}/`, {
        headers: {
          accept: 'text/html',
          cookie: 'pb_auth=secret123',
          'x-req-id': 'req-42',
        },
      });
      expect(res.status).toBe(200);
      const html = await res.text();
      expect(html).toContain('<p>cookie=pb_auth=secret123:req-42</p>');
    } finally {
      await server.close();
    }
  }, 120_000);

  it('returns 500 error pages with actionable diagnostics for missing Fetch handlers and non-Response returns', async () => {
    const root = makeTempDir();
    fs.mkdirSync(path.join(root, 'src'), { recursive: true });
    fs.writeFileSync(
      path.join(root, 'index.html'),
      '<!doctype html><html><head><title>App</title></head><body><div id="root"><!--ssr-outlet--></div></body></html>',
    );

    const cases = [
      {
        name: 'missing Fetch handler',
        source: 'export const notAHandler = 123;\n',
        wantBody: /does not export a Fetch handler/,
        wantLog: /default function.*default\.fetch.*named fetch/,
      },
      {
        name: 'non-Response return',
        source: 'export default () => "not a response";\n',
        wantBody: /instead of a Response/,
        wantLog: /instead of a Response/,
      },
    ];

    for (const tc of cases) {
      fs.writeFileSync(path.join(root, 'src/entry-server.ts'), tc.source);
      const logger = createLogger('warn', { allowClearScreen: false });
      const errorLogs: string[] = [];
      vi.spyOn(logger, 'warn').mockImplementation(() => {});
      vi.spyOn(logger, 'error').mockImplementation((msg) => {
        errorLogs.push(String(msg));
      });
      const server = await createServer({
        configFile: false,
        root,
        customLogger: logger,
        server: { host: '127.0.0.1', port: 0 },
        plugins: [pbssr()],
      });
      await server.listen();
      try {
        const base = server.resolvedUrls!.local[0]!.replace(/\/$/, '');
        const res = await fetch(`${base}/`, { headers: { accept: 'text/html' } });
        expect(res.status, tc.name).toBe(500);
        expect(res.headers.get('content-type')).toBe('text/html; charset=utf-8');
        expect(res.headers.get('x-pbssr-runtime')).toBe('node-dev-error');
        const body = await res.text();
        expect(body).toMatch(tc.wantBody);
        expect(body).toContain('Suggested fixes');
        expect(errorLogs.some((msg) => tc.wantLog.test(msg))).toBe(true);
      } finally {
        await server.close();
      }
    }
  }, 120_000);

  it('falls back to the SPA shell with headers when dev.fallbackToSpa is true', async () => {
    const root = makeTempDir();
    fs.mkdirSync(path.join(root, 'src'), { recursive: true });
    fs.writeFileSync(
      path.join(root, 'index.html'),
      '<!doctype html><html><head><title>App</title></head><body><div id="root"><!--ssr-outlet--></div></body></html>',
    );

    const cases = [
      {
        name: 'thrown error',
        source: 'export default () => { throw new Error("fallback boom"); };\n',
        wantLog: /fallback boom/,
      },
      {
        name: 'missing Fetch handler',
        source: 'export const nope = 1;\n',
        wantLog: /does not export a Fetch handler/,
      },
      {
        name: 'non-Response return',
        source: 'export default () => "not a response";\n',
        wantLog: /instead of a Response/,
      },
    ];

    for (const tc of cases) {
      fs.writeFileSync(path.join(root, 'src/entry-server.ts'), tc.source);
      const logger = createLogger('warn', { allowClearScreen: false });
      const errorLogs: string[] = [];
      vi.spyOn(logger, 'warn').mockImplementation(() => {});
      vi.spyOn(logger, 'error').mockImplementation((msg) => {
        errorLogs.push(String(msg));
      });
      const server = await createServer({
        configFile: false,
        root,
        customLogger: logger,
        server: { host: '127.0.0.1', port: 0 },
        plugins: [pbssr({ dev: { fallbackToSpa: true } })],
      });
      await server.listen();
      try {
        const base = server.resolvedUrls!.local[0]!.replace(/\/$/, '');
        const res = await fetch(`${base}/`, { headers: { accept: 'text/html' } });
        expect(res.status, tc.name).toBe(200);
        expect(res.headers.get('x-pbssr-runtime')).toBe('node-dev-fallback');
        expect(res.headers.get('x-pbssr-dev-error')).toBe('1');
        expect(await res.text()).toContain('<!--ssr-outlet-->');
        expect(errorLogs.some((msg) => tc.wantLog.test(msg))).toBe(true);
      } finally {
        await server.close();
      }
    }
  }, 120_000);

  it('keeps Vite-externalized Node packages such as react-dom/server working in node dev mode', async () => {
    const root = makeTempDir();
    fs.mkdirSync(path.join(root, 'src'), { recursive: true });
    fs.mkdirSync(path.join(root, 'node_modules'), { recursive: true });
    const pbssrRoot = fileURLToPath(new URL('../../', import.meta.url));
    fs.symlinkSync(path.join(pbssrRoot, 'node_modules/react'), path.join(root, 'node_modules/react'), 'dir');
    fs.symlinkSync(path.join(pbssrRoot, 'node_modules/react-dom'), path.join(root, 'node_modules/react-dom'), 'dir');
    fs.writeFileSync(
      path.join(root, 'index.html'),
      '<!doctype html><html><body><div id="root"><!--ssr-outlet--></div></body></html>',
    );
    fs.writeFileSync(
      path.join(root, 'src/entry-server.ts'),
      `import { createElement } from 'react';
import { renderToString } from 'react-dom/server';
export default () =>
  new Response(
    '<!doctype html><html><body>' + renderToString(createElement('p', null, 'react-dev-ok')) + '</body></html>',
    { headers: { 'content-type': 'text/html; charset=utf-8' } },
  );
`,
    );

    const logger = createLogger('error', { allowClearScreen: false });
    vi.spyOn(logger, 'info').mockImplementation(() => {});
    const server = await createServer({
      configFile: false,
      root,
      customLogger: logger,
      server: { host: '127.0.0.1', port: 0 },
      plugins: [pbssr()],
    });
    await server.listen();
    try {
      const base = server.resolvedUrls!.local[0]!.replace(/\/$/, '');
      const res = await fetch(`${base}/`, { headers: { accept: 'text/html' } });
      expect(res.status).toBe(200);
      expect(res.headers.get('x-pbssr-runtime')).toBe('node-dev');
      expect(await res.text()).toContain('<p>react-dev-ok</p>');
    } finally {
      await server.close();
    }
  }, 120_000);

  it('fails app-source node built-in and .client.* imports in Vite node dev mode with unified diagnostics', async () => {
    const cases: Array<{
      name: string;
      entry: string;
      extra?: Record<string, string>;
      want: string;
    }> = [
      {
        name: 'node:fs',
        entry: 'import fs from "node:fs";\nexport default () => new Response(String(typeof fs));\n',
        want: 'Goja SSR runtime does not include Node.js built-in',
      },
      {
        name: 'fs',
        entry: 'import fs from "fs";\nexport default () => new Response(String(typeof fs));\n',
        want: 'Goja SSR runtime does not include Node.js built-in',
      },
      {
        name: 'child_process',
        entry: 'import { exec } from "child_process";\nexport default () => new Response(String(typeof exec));\n',
        want: 'Goja SSR runtime does not include Node.js built-in',
      },
      {
        name: '.client.*',
        entry: 'import { value } from "./browser.client";\nexport default () => new Response(value);\n',
        extra: { 'src/browser.client.ts': 'export const value = typeof window;\n' },
        want: 'client-only .client.* module',
      },
    ];

    for (const tc of cases) {
      const root = makeTempDir();
      fs.mkdirSync(path.join(root, 'src'), { recursive: true });
      fs.writeFileSync(
        path.join(root, 'index.html'),
        '<!doctype html><html><body><div id="root"><!--ssr-outlet--></div></body></html>',
      );
      fs.writeFileSync(path.join(root, 'src/entry-server.ts'), tc.entry);
      for (const [rel, content] of Object.entries(tc.extra ?? {})) {
        fs.writeFileSync(path.join(root, rel), content);
      }

      const logger = createLogger('error', { allowClearScreen: false });
      const errorLogs: string[] = [];
      vi.spyOn(logger, 'info').mockImplementation(() => {});
      vi.spyOn(logger, 'error').mockImplementation((msg) => {
        errorLogs.push(String(msg));
      });
      const server = await createServer({
        configFile: false,
        root,
        customLogger: logger,
        server: { host: '127.0.0.1', port: 0 },
        plugins: [pbssr()],
      });
      await server.listen();
      try {
        const base = server.resolvedUrls!.local[0]!.replace(/\/$/, '');
        const res = await fetch(`${base}/`, { headers: { accept: 'text/html' } });
        expect(res.status, tc.name).toBe(500);
        expect(res.headers.get('x-pbssr-runtime')).toBe('node-dev-error');
        const body = await res.text();
        expect(body, tc.name).toContain(tc.want);
        expect(body).toContain('Import chain:');
        expect(body).toContain('Why:');
        expect(body).toContain('Suggested fixes:');
        expect(body).toContain('src/entry-server.ts');
        expect(errorLogs.some((msg) => msg.includes(tc.want) && msg.includes('Import chain:'))).toBe(true);
      } finally {
        await server.close();
      }
    }
  }, 120_000);

  it.each(['@nedpals/pbssr/server', '@nedpals/pbssr/react-server', 'server-only'])(
    'fails client build with actionable error when importing %s',
    async (specifier) => {
      const root = makeTempDir();
      fs.mkdirSync(path.join(root, 'src'), { recursive: true });
      fs.writeFileSync(
        path.join(root, 'index.html'),
        '<div id="root"></div><script type="module" src="/src/entry-client.ts"></script>',
      );
      fs.writeFileSync(
        path.join(root, 'src/entry-client.ts'),
        `import * as mod from ${JSON.stringify(specifier)}; console.log(mod);\n`,
      );
      fs.writeFileSync(path.join(root, 'src/entry-server.ts'), 'export default () => new Response("ok");\n');

      await expect(
        build({
          configFile: false,
          root,
          logLevel: 'silent',
          plugins: [pbssr({ enableInTest: true })],
        }),
      ).rejects.toThrow(new RegExp(`cannot import server-only module "${specifier}".*entry-client\\.ts`));
    },
    120_000,
  );

  it('fails SSR build with actionable error when importing an unstubbed Node.js built-in', async () => {
    const root = makeTempDir();
    fs.mkdirSync(path.join(root, 'src'), { recursive: true });
    fs.writeFileSync(
      path.join(root, 'index.html'),
      '<div id="root"></div><script type="module" src="/src/entry-client.ts"></script>',
    );
    fs.writeFileSync(path.join(root, 'src/entry-client.ts'), 'console.log("client");\n');
    fs.writeFileSync(
      path.join(root, 'src/entry-server.ts'),
      `import fs from 'node:fs'; export default () => new Response(String(typeof fs));\n`,
    );

    await expect(
      build({
        configFile: false,
        root,
        logLevel: 'silent',
        plugins: [pbssr({ enableInTest: true })],
      }),
    ).rejects.toThrow(/Goja SSR runtime does not include Node\.js built-in "node:fs".*entry-server\.ts/);
  }, 120_000);

  it('allows SSR build when node:stream is explicitly stubbed via clientStubs', async () => {
    const root = makeTempDir();
    fs.mkdirSync(path.join(root, 'src'), { recursive: true });
    fs.writeFileSync(
      path.join(root, 'index.html'),
      '<div id="root"></div><script type="module" src="/src/entry-client.ts"></script>',
    );
    fs.writeFileSync(path.join(root, 'src/entry-client.ts'), 'console.log("client");\n');
    fs.writeFileSync(
      path.join(root, 'src/entry-server.ts'),
      `import { Readable } from 'node:stream'; export default () => new Response(String(typeof Readable));\n`,
    );

    await build({
      configFile: false,
      root,
      logLevel: 'silent',
      plugins: [
        pbssr({
          enableInTest: true,
          ssr: {
            clientStubs: {
              'node:stream': 'export class Readable {}; export default { Readable };',
            },
          },
        }),
      ],
    });

    const bundleCode = fs.readFileSync(path.join(root, 'dist/server/ssr/entry-server.cjs'), 'utf8');
    const sandbox: Record<string, unknown> = { Response };
    sandbox.globalThis = sandbox;
    vm.runInNewContext(bundleCode, sandbox);
    const ssrGlobal = sandbox.__PB_SSR__ as (() => Response) | { default: () => Response };
    const handler = typeof ssrGlobal === 'function' ? ssrGlobal : ssrGlobal.default;
    expect(await handler().text()).toBe('function');
  }, 120_000);

  it('opts out of both client and SSR boundary checks when enforceBoundaries is false', async () => {
    const root = makeTempDir();
    fs.mkdirSync(path.join(root, 'src'), { recursive: true });
    fs.writeFileSync(
      path.join(root, 'index.html'),
      '<div id="root"></div><script type="module" src="/src/entry-client.ts"></script>',
    );
    fs.writeFileSync(
      path.join(root, 'src/entry-client.ts'),
      `import s from 'server-only'; console.log(s);\n`,
    );
    fs.writeFileSync(
      path.join(root, 'src/entry-server.ts'),
      `import fs from 'node:fs'; export default () => new Response(String(typeof fs));\n`,
    );

    const resolveVirtualModules: Plugin = {
      name: 'test-virtual-modules',
      enforce: 'pre',
      resolveId(id) {
        if (id === 'server-only') return '\0virtual-server-only';
        if (id === 'node:fs') return '\0virtual-node-fs';
        return null;
      },
      load(id) {
        if (id === '\0virtual-server-only' || id === '\0virtual-node-fs') return 'export default {};';
        return null;
      },
    };

    await build({
      configFile: false,
      root,
      logLevel: 'silent',
      plugins: [
        pbssr({ enableInTest: true, ssr: { enforceBoundaries: false } }),
        resolveVirtualModules,
      ],
    });

    expect(fs.existsSync(path.join(root, 'dist/server/ssr/entry-server.cjs'))).toBe(true);
  }, 120_000);

  it('rejects @nedpals/pbssr/server in client code even when pbssr is resolvable in node_modules', async () => {
    const root = makeTempDir();
    fs.mkdirSync(path.join(root, 'src'), { recursive: true });
    fs.mkdirSync(path.join(root, 'node_modules/@nedpals/pbssr'), { recursive: true });
    fs.writeFileSync(
      path.join(root, 'node_modules/@nedpals/pbssr/package.json'),
      JSON.stringify({
        name: '@nedpals/pbssr',
        type: 'module',
        exports: {
          './server': './server.js',
        },
      }),
    );
    fs.writeFileSync(
      path.join(root, 'node_modules/@nedpals/pbssr/server.js'),
      'export const createRequestHandler = (fn) => fn;\n',
    );
    fs.writeFileSync(
      path.join(root, 'index.html'),
      '<div id="root"></div><script type="module" src="/src/entry-client.ts"></script>',
    );
    fs.writeFileSync(
      path.join(root, 'src/entry-client.ts'),
      `import { createRequestHandler } from '@nedpals/pbssr/server'; console.log(createRequestHandler);\n`,
    );
    fs.writeFileSync(
      path.join(root, 'src/entry-server.ts'),
      'export default () => new Response("ok");\n',
    );

    await expect(
      build({
        configFile: false,
        root,
        logLevel: 'silent',
        plugins: [pbssr({ enableInTest: true })],
      }),
    ).rejects.toThrow(/cannot import server-only module "@nedpals\/pbssr\/server".*entry-client\.ts/);
  }, 120_000);

  it('skips the client boundary guard under Vitest unless enableInTest is true', () => {
    expect(pbssr().map((p) => p.name)).toEqual(['pbssr']);
    expect(pbssr({ enableInTest: true }).map((p) => p.name)).toEqual([
      'pbssr-import-boundary-client',
      'pbssr-boundary-guard-client',
      'pbssr',
    ]);
  });

  it('supports sourcemap: false opt-out, validates requires/outFile, and maps TS/JSX exceptions in Goja', async () => {
    // Reject invalid capability IDs immediately at plugin config time.
    expect(() => pbssr({ ssr: { requires: [''] } })).toThrow(/invalid capability ID/);
    expect(() => pbssr({ ssr: { requires: ['WEB.fetch'] } })).toThrow(/invalid capability ID/);
    expect(() => pbssr({ ssr: { requires: ['web'] } })).toThrow(/invalid capability ID/);

    // 1. sourcemap: false opt-out + explicit requires in v2 manifest.
    const optOutRoot = makeTempDir();
    fs.mkdirSync(path.join(optOutRoot, 'src'), { recursive: true });
    fs.writeFileSync(
      path.join(optOutRoot, 'index.html'),
      '<!doctype html><html><body><div id="root"></div><script type="module" src="/src/entry-client.ts"></script></body></html>',
    );
    fs.writeFileSync(path.join(optOutRoot, 'src/entry-client.ts'), 'console.log("client");\n');
    fs.writeFileSync(
      path.join(optOutRoot, 'src/entry-server.ts'),
      'export default () => new Response("ok");\n',
    );

    await build({
      configFile: false,
      root: optOutRoot,
      logLevel: 'silent',
      plugins: [
        pbssr({
          enableInTest: true,
          ssr: {
            sourcemap: false,
            requires: ['web.fetch', 'web.streams.readable', 'web.fetch'],
          },
        }),
      ],
    });

    const optOutDist = path.join(optOutRoot, 'dist');
    expect(fs.existsSync(path.join(optOutDist, 'server/ssr/entry-server.cjs'))).toBe(true);
    expect(fs.existsSync(path.join(optOutDist, 'server/ssr/entry-server.cjs.map'))).toBe(false);
    const optOutManifest = JSON.parse(fs.readFileSync(path.join(optOutDist, 'server/ssr/pbssr-manifest.json'), 'utf8'));
    expectGenerationManifest(optOutManifest, optOutDist, {
      version: 2,
      kind: 'ssr',
      clientDir: 'client',
      entry: 'server/ssr/entry-server.cjs',
      global: '__PB_SSR__',
      template: 'client/index.html',
      requires: ['web.fetch', 'web.streams.readable'],
    }, { map: false });

    const checkedOk = execFileSync('go', ['run', './cmd/pbssr-check', '-dir', optOutDist], {
      cwd: fileURLToPath(new URL('../../', import.meta.url)),
      encoding: 'utf8',
      timeout: 120_000,
    });
    expect(checkedOk).toContain('PASS: Goja rendered HTTP 200');

    // 2. Reject outFile targeting clientDir so server bundles and maps can never be placed publicly.
    await expect(
      build({
        configFile: false,
        root: optOutRoot,
        logLevel: 'silent',
        plugins: [
          pbssr({
            enableInTest: true,
            ssr: { outFile: 'client/entry-server.cjs' },
          }),
        ],
      }),
    ).rejects.toThrow(/must not be emitted inside clientDir/);

    // 3. Real Vite-compiled TS/JSX exception maps back to original .tsx file:line in Goja via pbssr-check.
    const jsxRoot = makeTempDir();
    fs.mkdirSync(path.join(jsxRoot, 'src'), { recursive: true });
    fs.writeFileSync(
      path.join(jsxRoot, 'index.html'),
      '<!doctype html><html><body><div id="root"></div><script type="module" src="/src/entry-client.ts"></script></body></html>',
    );
    fs.writeFileSync(path.join(jsxRoot, 'src/entry-client.ts'), 'console.log("client");\n');
    fs.writeFileSync(
      path.join(jsxRoot, 'src/BrokenView.tsx'),
      [
        '/* @jsxRuntime classic */ const React = { createElement: (tag: string, props: Record<string, unknown> | null) => ({ tag, props }) };',
        'export function renderBrokenView(name: string): string {',
        '  const label = `hello ${name}`;',
        '  const node = <section data-label={label}>broken</section>;',
        '  if (node.tag === "section") {',
        '    throw new Error("jsx-render-failure");',
        '  }',
        '  return label;',
        '}',
        '',
      ].join('\n'),
    );
    fs.writeFileSync(
      path.join(jsxRoot, 'src/entry-server.tsx'),
      [
        'import { renderBrokenView } from "./BrokenView";',
        'export function fetch() {',
        '  return new Response(renderBrokenView("goja"));',
        '}',
        '',
      ].join('\n'),
    );

    await build({
      configFile: false,
      root: jsxRoot,
      logLevel: 'silent',
      plugins: [pbssr({ enableInTest: true })],
    });

    const jsxDist = path.join(jsxRoot, 'dist');
    expect(fs.existsSync(path.join(jsxDist, 'server/ssr/entry-server.cjs.map'))).toBe(true);
    for (const entry of fs.readdirSync(path.join(jsxDist, 'client'), { recursive: true, withFileTypes: true })) {
      expect(entry.name.endsWith('.map')).toBe(false);
    }

    let checkFailure = '';
    try {
      execFileSync('go', ['run', './cmd/pbssr-check', '-dir', jsxDist], {
        cwd: fileURLToPath(new URL('../../', import.meta.url)),
        encoding: 'utf8',
        stdio: ['ignore', 'pipe', 'pipe'],
        timeout: 120_000,
      });
    } catch (err) {
      const execErr = err as { stderr?: string; stdout?: string; message?: string };
      checkFailure = `${execErr.stderr ?? ''}\n${execErr.stdout ?? ''}`;
    }
    expect(checkFailure).toContain('render:');
    expect(checkFailure).toContain('jsx-render-failure');
    expect(checkFailure).toMatch(/BrokenView\.tsx:6\b/);

    // 4. Unsupported required capability in manifest fails pbssr-check with manifest: error.
    const unsupportedRoot = makeTempDir();
    fs.mkdirSync(path.join(unsupportedRoot, 'src'), { recursive: true });
    fs.writeFileSync(
      path.join(unsupportedRoot, 'index.html'),
      '<!doctype html><html><body><div id="root"></div><script type="module" src="/src/entry-client.ts"></script></body></html>',
    );
    fs.writeFileSync(path.join(unsupportedRoot, 'src/entry-client.ts'), 'console.log("client");\n');
    fs.writeFileSync(path.join(unsupportedRoot, 'src/entry-server.ts'), 'export default () => new Response("ok");\n');
    await build({
      configFile: false,
      root: unsupportedRoot,
      logLevel: 'silent',
      plugins: [pbssr({ enableInTest: true, ssr: { requires: ['web.fetch', 'node.fs'] } })],
    });
    let capFailure = '';
    try {
      execFileSync('go', ['run', './cmd/pbssr-check', '-dir', path.join(unsupportedRoot, 'dist'), '-compile-only'], {
        cwd: fileURLToPath(new URL('../../', import.meta.url)),
        encoding: 'utf8',
        stdio: ['ignore', 'pipe', 'pipe'],
        timeout: 120_000,
      });
    } catch (err) {
      const execErr = err as { stderr?: string; stdout?: string };
      capFailure = `${execErr.stderr ?? ''}\n${execErr.stdout ?? ''}`;
    }
    expect(capFailure).toContain('manifest:');
    expect(capFailure).toContain('node.fs');
  }, 120_000);
});

describe('consolidated fail-fast node:stream compatibility helpers', () => {
  it('exports fail-fast classes and functions from @nedpals/pbssr/node-stream-stub with actionable errors', () => {
    expect(Readable.prototype).toBeInstanceOf(Stream);
    expect(Writable.prototype).toBeInstanceOf(Stream);
    expect(Duplex.prototype).toBeInstanceOf(Stream);
    expect(Transform.prototype).toBeInstanceOf(Duplex);
    expect(PassThrough.prototype).toBeInstanceOf(Transform);
    expect(nodeStreamStubDefault.PassThrough).toBe(PassThrough);
    expect(nodeStreamStubDefault.Readable).toBe(Readable);

    const calls: Array<[string, () => unknown]> = [
      ['Stream', () => new Stream()],
      ['Readable', () => new Readable()],
      ['Readable.from', () => Readable.from([])],
      ['Readable.fromWeb', () => Readable.fromWeb({} as never)],
      ['Readable.toWeb', () => Readable.toWeb({} as never)],
      ['Readable.isDisturbed', () => Readable.isDisturbed({} as never)],
      ['Readable.isErrored', () => Readable.isErrored({} as never)],
      ['Readable.isReadable', () => Readable.isReadable({} as never)],
      ['Writable', () => new Writable()],
      ['Writable.fromWeb', () => Writable.fromWeb({} as never)],
      ['Writable.toWeb', () => Writable.toWeb({} as never)],
      ['Duplex', () => new Duplex()],
      ['Duplex.from', () => Duplex.from({})],
      ['Duplex.fromWeb', () => Duplex.fromWeb({} as never)],
      ['Duplex.toWeb', () => Duplex.toWeb({} as never)],
      ['Transform', () => new Transform()],
      ['PassThrough', () => new PassThrough()],
      ['pipeline', () => pipeline()],
      ['finished', () => finished()],
      ['compose', () => compose()],
      ['addAbortSignal', () => addAbortSignal()],
      ['destroy', () => destroy()],
    ];

    for (const [api, fn] of calls) {
      let caught: (Error & { code?: string }) | undefined;
      try {
        fn();
      } catch (err) {
        caught = err as Error & { code?: string };
      }
      expect(caught).toBeInstanceOf(Error);
      expect(caught?.code).toBe(NODE_STREAM_UNSUPPORTED_CODE);
      expect(caught?.message).toContain(`"${api}"`);
      expect(caught?.message).toContain('readable-stream');
      expect(caught?.message).toContain('Web Streams');
    }
  });

  it('builds an SSR bundle with dead node:stream barrel imports via nodeStreamStubs() and fails fast on runtime calls', async () => {
    const root = makeTempDir();
    fs.mkdirSync(path.join(root, 'src'), { recursive: true });
    fs.writeFileSync(
      path.join(root, 'index.html'),
      '<!doctype html><html><body><div id="root"></div><script type="module" src="/src/entry-client.ts"></script></body></html>',
    );
    fs.writeFileSync(path.join(root, 'src/entry-client.ts'), 'console.log("client");\n');
    fs.writeFileSync(
      path.join(root, 'src/entry-server.ts'),
      [
        'import { PassThrough, Readable } from "node:stream";',
        'import { pipeline } from "stream";',
        'export default function fetch(request: Request) {',
        '  const pathname = new URL(request.url).pathname;',
        '  if (pathname === "/use-passthrough") {',
        '    new PassThrough();',
        '  }',
        '  if (pathname === "/use-fromweb") {',
        '    Readable.fromWeb(new ReadableStream());',
        '  }',
        '  if (pathname === "/use-pipeline") {',
        '    pipeline();',
        '  }',
        '  return new Response("web-only-ok:" + typeof PassThrough + ":" + typeof Readable.fromWeb);',
        '}',
        '',
      ].join('\n'),
    );

    const stubs = nodeStreamStubs({ reason: 'Use the Web renderer "renderToReadableStream".' });
    expect(Object.keys(stubs).sort()).toEqual(['node:stream', 'stream']);
    expect(createNodeStreamStubSource({ reason: 'line"\nquote' })).toContain('PBSSR_NODE_STREAM_UNSUPPORTED');

    await build({
      configFile: false,
      root,
      logLevel: 'silent',
      plugins: [pbssr({ enableInTest: true, ssr: { clientStubs: { ...stubs } } })],
    });

    const bundleSource = fs.readFileSync(path.join(root, 'dist/server/ssr/entry-server.cjs'), 'utf8');
    const sandbox: Record<string, unknown> = {
      URL,
      Request,
      Response,
      ReadableStream,
      Error,
      Symbol,
      console,
    };
    sandbox.globalThis = sandbox;
    vm.runInNewContext(bundleSource, sandbox);
    const rawGlobal = sandbox.__PB_SSR__ as
      | ((req: Request) => Response)
      | { default: (req: Request) => Response };
    const entry = typeof rawGlobal === 'function' ? rawGlobal : rawGlobal.default;

    const okRes = entry(new Request('https://example.test/ok'));
    expect(await okRes.text()).toBe('web-only-ok:function:function');

    for (const [route, expectedApi] of [
      ['/use-passthrough', 'PassThrough'],
      ['/use-fromweb', 'Readable.fromWeb'],
      ['/use-pipeline', 'pipeline'],
    ] as const) {
      let caught: (Error & { code?: string }) | undefined;
      try {
        entry(new Request(`https://example.test${route}`));
      } catch (err) {
        caught = err as Error & { code?: string };
      }
      expect(caught).toBeInstanceOf(Error);
      expect(caught?.code).toBe(NODE_STREAM_UNSUPPORTED_CODE);
      expect(caught?.message).toContain(`"${expectedApi}"`);
      expect(caught?.message).toContain('Use the Web renderer "renderToReadableStream".');
      expect(caught?.message).toContain('readable-stream');
    }
  }, 60_000);
});

describe('native Goja dev mode (dev: { mode: "native" })', () => {
  it('validates dev.mode, dev.debounceMs, and dev.fallbackToSpa options', () => {
    expect(() => pbssr({ dev: { mode: 'invalid' as 'node' } })).toThrow(/invalid dev\.mode/);
    expect(() => pbssr({ dev: { mode: 'native', debounceMs: -5 } })).toThrow(/debounceMs/);
    expect(() => pbssr({ dev: { fallbackToSpa: 'yes' as never } })).toThrow(/fallbackToSpa must be a boolean/);
  });

  it('enforces app-source node built-in and .client.* guards in createNodeDevSupport', async () => {
    const resolved = resolvePbSsrConfig({ enableInTest: true });
    const target = resolved.byKind.ssr!;
    const support = createNodeDevSupport(target, () => '/app');

    await expect(support.resolveId('./feature', '/app/src/entry-server.ts', { ssr: true })).resolves.toBeNull();
    await expect(support.resolveId('node:fs', '/app/src/feature.ts', { ssr: true })).rejects.toThrow(
      /Goja SSR runtime does not include Node\.js built-in "node:fs"[\s\S]*Import chain: src\/entry-server\.ts -> src\/feature\.ts -> node:fs[\s\S]*Why:[\s\S]*Suggested fixes:/,
    );
    for (const specifier of ['fs', 'child_process', 'node:path']) {
      await expect(support.resolveId(specifier, '/app/src/entry-server.ts', { ssr: true })).rejects.toThrow(
        new RegExp(`Goja SSR runtime does not include Node\\.js built-in "${specifier}"`),
      );
    }
    await expect(support.resolveId('./browser.client.ts', '/app/src/entry-server.ts', { ssr: true })).rejects.toThrow(
      /client-only \.client\.\* module[\s\S]*Import chain:[\s\S]*Why:[\s\S]*Suggested fixes:/,
    );

    // Vite-externalized Node packages import node built-ins from node_modules and must keep working.
    await expect(
      support.resolveId('node:fs', '/app/node_modules/react-dom/server.node.js', { ssr: true }),
    ).resolves.toBeNull();
    await expect(support.resolveId('node:fs', undefined, { ssr: true })).resolves.toBeNull();
    await expect(support.resolveId('react-dom/server', '/app/src/entry-server.ts', { ssr: true })).resolves.toBeNull();
  });

  it('atomically publishes watched Goja builds, preserves last valid bundle on failure, and never falls back to Node SSR', async () => {
    const root = makeTempDir();
    fs.mkdirSync(path.join(root, 'src'), { recursive: true });
    fs.writeFileSync(
      path.join(root, 'index.html'),
      '<!doctype html><html><head><title>Native Dev</title></head><body><div id="root"><!--ssr-outlet--></div><script type="module" src="/src/entry-client.ts"></script></body></html>',
    );
    fs.writeFileSync(
      path.join(root, 'src/entry-client.ts'),
      'export const hydrated = "client-hmr-ready";\n',
    );
    const serverEntryPath = path.join(root, 'src/entry-server.ts');
    fs.writeFileSync(
      serverEntryPath,
      `export default function fetch(_req: Request, ctx: { template: string }) {
  return new Response(ctx.template.replace('<!--ssr-outlet-->', '<p>native-rev-1</p>'), {
    status: 200,
    headers: { 'content-type': 'text/html; charset=utf-8' },
  });
}\n`,
    );

    const buildEvents: PbSsrNativeBuildEvent[] = [];
    const waiters: Array<(event: PbSsrNativeBuildEvent) => void> = [];
    const nextBuildEvent = (timeoutMs = 15_000): Promise<PbSsrNativeBuildEvent> =>
      new Promise((resolve, reject) => {
        const timer = setTimeout(() => reject(new Error('timed out waiting for native dev rebuild')), timeoutMs);
        waiters.push((event) => {
          clearTimeout(timer);
          resolve(event);
        });
      });

    const logger = createLogger('info', { allowClearScreen: false });
    const errorLogs: string[] = [];
    vi.spyOn(logger, 'info').mockImplementation(() => {});
    vi.spyOn(logger, 'warn').mockImplementation(() => {});
    vi.spyOn(logger, 'error').mockImplementation((msg) => {
      errorLogs.push(msg);
    });

    let templateRevision = 'old-template';
    const server = await createServer({
      configFile: false,
      root,
      customLogger: logger,
      server: { host: '127.0.0.1', port: 0 },
      plugins: [
        {
          name: 'mark-native-template-revision',
          transformIndexHtml: (html) => html.replace('Native Dev', templateRevision),
        },
        pbssr({
          enableInTest: true,
          dev: {
            mode: 'native',
            debounceMs: 25,
            onBuild(event) {
              buildEvents.push(event);
              const waiter = waiters.shift();
              waiter?.(event);
            },
          },
        }),
      ],
    });
    const ssrLoadSpy = vi.spyOn(server, 'ssrLoadModule');
    await server.listen();

    const distDir = path.join(root, 'dist');
    const bundlePath = path.join(distDir, 'server/ssr/entry-server.cjs');
    const mapPath = `${bundlePath}.map`;
    const manifestPath = path.join(distDir, 'server/ssr/pbssr-manifest.json');
    const templatePath = path.join(distDir, 'client/index.html');
    const pbssrRoot = fileURLToPath(new URL('../../', import.meta.url));

    try {
      // 1. Initial startup atomically published rev 1 bundle + .map + manifest + dev-transformed client/index.html.
      expect(buildEvents.length).toBeGreaterThanOrEqual(1);
      expect(buildEvents[0]!.ok).toBe(true);
      expect(buildEvents[0]!.revision).toBe(1);
      expect(fs.existsSync(bundlePath)).toBe(true);
      expect(fs.existsSync(mapPath)).toBe(true);
      expect(fs.existsSync(manifestPath)).toBe(true);
      expect(fs.existsSync(templatePath)).toBe(true);
      expect(fs.readFileSync(templatePath, 'utf8')).toContain('/@vite/client');
      expect(fs.readFileSync(bundlePath, 'utf8')).toContain('native-rev-1');

      // No leftover staging or temp files in dist/ or dist/server/.
      for (const name of [...fs.readdirSync(distDir), ...fs.readdirSync(path.join(distDir, 'server'))]) {
        expect(name.startsWith('.pbssr-stage-')).toBe(false);
        expect(name.endsWith('.tmp')).toBe(false);
      }

      // Vite still serves client assets & HMR, and NEVER executes Node SSR (no silent fallback).
      const base = server.resolvedUrls!.local[0]!.replace(/\/$/, '');
      const clientAssetRes = await fetch(`${base}/src/entry-client.ts`);
      expect(clientAssetRes.status).toBe(200);
      expect(await clientAssetRes.text()).toContain('client-hmr-ready');

      const htmlRes = await fetch(`${base}/about`, { headers: { accept: 'text/html' } });
      expect(htmlRes.status).toBe(200);
      const htmlBody = await htmlRes.text();
      expect(htmlBody).toContain('<!--ssr-outlet-->');
      expect(htmlBody).not.toContain('native-rev-1');
      expect(ssrLoadSpy).not.toHaveBeenCalled();

      // Go executes the published rev 1 bundle in real Goja via pbssr-check -dir.
      const checkRev1 = execFileSync('go', ['run', './cmd/pbssr-check', '-dir', distDir], {
        cwd: pbssrRoot,
        encoding: 'utf8',
        timeout: 120_000,
      });
      expect(checkRev1).toContain('PASS: Goja rendered HTTP 200');

      // 2. Edit server entry -> watched atomic rebuild publishes rev 2.
      const rev2Promise = nextBuildEvent();
      fs.writeFileSync(
        serverEntryPath,
        `export default function fetch(_req: Request, ctx: { template: string }) {
  return new Response(ctx.template.replace('<!--ssr-outlet-->', '<p>native-rev-2</p>'), {
    status: 200,
    headers: { 'content-type': 'text/html; charset=utf-8' },
  });
}\n`,
      );
      const rev2 = await rev2Promise;
      expect(rev2.ok).toBe(true);
      expect(rev2.revision).toBe(2);
      const rev2BundleBytes = fs.readFileSync(bundlePath, 'utf8');
      const rev2MapBytes = fs.readFileSync(mapPath, 'utf8');
      const rev2ManifestBytes = fs.readFileSync(manifestPath, 'utf8');
      expect(rev2BundleBytes).toContain('native-rev-2');

      // 3. Introduce a build failure (unstubbed Node built-in / syntax error) -> rev 2 stays intact on disk!
      const failedPromise = nextBuildEvent();
      fs.writeFileSync(
        serverEntryPath,
        `import fs from 'node:fs';\nexport default () => new Response(String(typeof fs));\n`,
      );
      const failedEvent = await failedPromise;
      expect(failedEvent.ok).toBe(false);
      expect(failedEvent.revision).toBe(2);
      expect(failedEvent.error?.message).toContain('node:fs');
      expect(errorLogs.some((m) => m.includes('Last successful publication was rev 2'))).toBe(true);
      expect(errorLogs.some((m) => m.includes('does not fall back to Node SSR'))).toBe(true);

      // Published artifacts remain byte-for-byte identical to rev 2 and still pass Goja!
      expect(fs.readFileSync(bundlePath, 'utf8')).toBe(rev2BundleBytes);
      expect(fs.readFileSync(mapPath, 'utf8')).toBe(rev2MapBytes);
      expect(fs.readFileSync(manifestPath, 'utf8')).toBe(rev2ManifestBytes);
      const checkPreserved = execFileSync('go', ['run', './cmd/pbssr-check', '-dir', distDir], {
        cwd: pbssrRoot,
        encoding: 'utf8',
        timeout: 120_000,
      });
      expect(checkPreserved).toContain('PASS: Goja rendered HTTP 200');
      expect(ssrLoadSpy).not.toHaveBeenCalled();

      // 4. Fail the single atomic generation pointer swap. The prior generation stays live
      // byte-for-byte and the failed candidate generation is removed.
      const rev2TemplateBytes = fs.readFileSync(templatePath, 'utf8');
      expect(rev2TemplateBytes).toContain('old-template');
      const generationsDir = path.join(distDir, 'server/ssr/.pbssr-generations');
      const generationsBeforeFailure = fs.readdirSync(generationsDir).sort();
      const manifestBeforeFailure = fs.readFileSync(manifestPath, 'utf8');
      templateRevision = 'new-template';
      const rename = fs.renameSync;
      const renameSpy = vi.spyOn(fs, 'renameSync').mockImplementation((from, to) => {
        if (String(to) === manifestPath) throw new Error('injected manifest pointer rename failure');
        rename(from, to);
      });
      const publishFailure = nextBuildEvent();
      fs.writeFileSync(
        serverEntryPath,
        `export default function fetch(_req: Request, ctx: { template: string }) {
  return new Response(ctx.template.replace('<!--ssr-outlet-->', '<p>native-rev-3-recovered</p>'), {
    status: 200,
    headers: { 'content-type': 'text/html; charset=utf-8' },
  });
}\n`,
      );
      try {
        const failedPublish = await publishFailure;
        expect(failedPublish.ok).toBe(false);
        expect(failedPublish.revision).toBe(2);
        expect(failedPublish.error?.message).toContain('injected manifest pointer rename failure');
        expect(fs.readFileSync(bundlePath, 'utf8')).toBe(rev2BundleBytes);
        expect(fs.readFileSync(mapPath, 'utf8')).toBe(rev2MapBytes);
        expect(fs.readFileSync(manifestPath, 'utf8')).toBe(manifestBeforeFailure);
        expect(fs.readFileSync(templatePath, 'utf8')).toBe(rev2TemplateBytes);
        expect(fs.readdirSync(generationsDir).sort()).toEqual(generationsBeforeFailure);
        for (const dir of [distDir, path.dirname(bundlePath), path.dirname(templatePath), generationsDir]) {
          expect(fs.readdirSync(dir).some((name) => name.startsWith('.pbssr-stage-') || name.endsWith('.tmp') || name.endsWith('.bak'))).toBe(false);
        }
      } finally {
        renameSpy.mockRestore();
      }

      // 4b. Fail a compatibility write after the manifest commit. The previous
      // manifest, stable copies, and generation set are restored.
      const templateRenameSpy = vi.spyOn(fs, 'renameSync').mockImplementation((from, to) => {
        if (String(to) === templatePath) throw new Error('injected compatibility template rename failure');
        rename(from, to);
      });
      const compatibilityFailure = nextBuildEvent();
      server.watcher.emit('change', serverEntryPath);
      try {
        const failedCompat = await compatibilityFailure;
        expect(failedCompat.ok).toBe(false);
        expect(failedCompat.revision).toBe(2);
        expect(failedCompat.error?.message).toContain('injected compatibility template rename failure');
        expect(fs.readFileSync(bundlePath, 'utf8')).toBe(rev2BundleBytes);
        expect(fs.readFileSync(mapPath, 'utf8')).toBe(rev2MapBytes);
        expect(fs.readFileSync(manifestPath, 'utf8')).toBe(manifestBeforeFailure);
        expect(fs.readFileSync(templatePath, 'utf8')).toBe(rev2TemplateBytes);
        expect(fs.readdirSync(generationsDir).sort()).toEqual(generationsBeforeFailure);
        for (const dir of [distDir, path.dirname(bundlePath), path.dirname(templatePath), generationsDir]) {
          expect(fs.readdirSync(dir).some((name) => name.startsWith('.pbssr-stage-') || name.endsWith('.tmp') || name.endsWith('.bak'))).toBe(false);
        }
      } finally {
        templateRenameSpy.mockRestore();
      }

      // 5. Retry the build and publish all of rev 3.
      const rev3Promise = nextBuildEvent();
      server.watcher.emit('change', serverEntryPath);
      const rev3 = await rev3Promise;
      expect(rev3.ok).toBe(true);
      expect(rev3.revision).toBe(3);
      expect(fs.readFileSync(bundlePath, 'utf8')).toContain('native-rev-3-recovered');
      expect(fs.readFileSync(templatePath, 'utf8')).toContain('new-template');
    } finally {
      await server.close();
    }
  }, 120_000);

  it('supports custom dev.outDir in native mode without touching dist/', async () => {
    const root = makeTempDir();
    fs.mkdirSync(path.join(root, 'src'), { recursive: true });
    fs.writeFileSync(path.join(root, 'index.html'), '<!doctype html><html><body><div id="root"></div></body></html>');
    fs.writeFileSync(path.join(root, 'src/entry-server.ts'), 'export default () => new Response("custom-out");\n');

    const server = await createServer({
      configFile: false,
      root,
      logLevel: 'silent',
      server: { host: '127.0.0.1', port: 0 },
      plugins: [pbssr({ enableInTest: true, dev: { mode: 'native', outDir: '.pbssr-dev' } })],
    });
    try {
      expect(fs.existsSync(path.join(root, '.pbssr-dev/server/ssr/entry-server.cjs'))).toBe(true);
      expect(fs.existsSync(path.join(root, '.pbssr-dev/server/ssr/pbssr-manifest.json'))).toBe(true);
      expect(fs.existsSync(path.join(root, 'dist'))).toBe(false);
    } finally {
      await server.close();
    }
  }, 60_000);
});

describe('explicit SSR build customization (ssr options)', () => {
  it('uses ssr.plugins factory for isolated SSR plugins and respects ssr.conditions', async () => {
    const root = makeTempDir();
    fs.mkdirSync(path.join(root, 'src'), { recursive: true });
    fs.mkdirSync(path.join(root, 'node_modules/cond-pkg'), { recursive: true });
    fs.writeFileSync(
      path.join(root, 'node_modules/cond-pkg/package.json'),
      JSON.stringify({
        name: 'cond-pkg',
        type: 'module',
        exports: {
          '.': {
            'custom-ssr': './ssr.js',
            browser: './browser.js',
            default: './default.js',
          },
        },
      }),
    );
    fs.writeFileSync(path.join(root, 'node_modules/cond-pkg/ssr.js'), 'export const env = "from-custom-ssr-condition";\n');
    fs.writeFileSync(path.join(root, 'node_modules/cond-pkg/browser.js'), 'export const env = "from-browser-condition";\n');
    fs.writeFileSync(path.join(root, 'node_modules/cond-pkg/default.js'), 'export const env = "from-default";\n');

    fs.writeFileSync(
      path.join(root, 'index.html'),
      '<!doctype html><html><body><div id="root"></div><script type="module" src="/src/entry-client.ts"></script></body></html>',
    );
    fs.writeFileSync(
      path.join(root, 'src/entry-client.ts'),
      'import { env } from "cond-pkg"; console.log("__CLIENT_ONLY_MARKER__", env);\n',
    );
    fs.writeFileSync(
      path.join(root, 'src/entry-server.ts'),
      `import { env } from 'cond-pkg';
import { badge } from 'virtual:ssr-only-plugin';
export default function fetch() {
  return new Response(env + ':' + badge + ':__CLIENT_ONLY_MARKER__');
}\n`,
    );

    let clientPluginCalls = 0;
    const clientOnlyPlugin: Plugin = {
      name: 'client-mutating-plugin',
      transform(code) {
        clientPluginCalls += 1;
        return code.replace('__CLIENT_ONLY_MARKER__', 'CLIENT_TRANSFORMED');
      },
    };

    let ssrFactoryInvocations = 0;
    const ssrVirtualPluginFactory = (): Plugin[] => {
      ssrFactoryInvocations += 1;
      const instanceId = ssrFactoryInvocations;
      return [
        {
          name: 'isolated-ssr-virtual',
          resolveId(id) {
            return id === 'virtual:ssr-only-plugin' ? '\0virtual:ssr-only-plugin' : null;
          },
          load(id) {
            return id === '\0virtual:ssr-only-plugin' ? `export const badge = "ssr-factory-${instanceId}";` : null;
          },
        },
      ];
    };

    await build({
      configFile: false,
      root,
      logLevel: 'silent',
      plugins: [
        clientOnlyPlugin,
        pbssr({
          enableInTest: true,
          ssr: {
            plugins: ssrVirtualPluginFactory,
            conditions: ['custom-ssr', 'default'],
            target: 'es2020',
          },
        }),
      ],
    });

    expect(clientPluginCalls).toBeGreaterThan(0);
    expect(ssrFactoryInvocations).toBe(1);

    const bundleCode = fs.readFileSync(path.join(root, 'dist/server/ssr/entry-server.cjs'), 'utf8');
    const sandbox: Record<string, unknown> = { Response };
    sandbox.globalThis = sandbox;
    vm.runInNewContext(bundleCode, sandbox);
    const ssrGlobal = sandbox.__PB_SSR__ as (() => Response) | { default: () => Response };
    const handler = typeof ssrGlobal === 'function' ? ssrGlobal : ssrGlobal.default;
    // Client plugin did NOT run in SSR build because ssr.plugins() owns SSR plugins independently.
    expect(await handler().text()).toBe('from-custom-ssr-condition:ssr-factory-1:__CLIENT_ONLY_MARKER__');
  }, 60_000);

  it('enforces fail-fast clientStubs/clientOnlyPackages while supporting real ssr.polyfills', async () => {
    const root = makeTempDir();
    fs.mkdirSync(path.join(root, 'src'), { recursive: true });
    fs.writeFileSync(
      path.join(root, 'index.html'),
      '<!doctype html><html><body><div id="root"></div><script type="module" src="/src/entry-client.ts"></script></body></html>',
    );
    fs.writeFileSync(path.join(root, 'src/entry-client.ts'), 'console.log("client");\n');
    fs.writeFileSync(
      path.join(root, 'src/file-polyfill.ts'),
      'export function formatTag(x: string) { return `poly:${x}`; }\n',
    );
    fs.writeFileSync(
      path.join(root, 'src/entry-server.ts'),
      `import widget from 'browser-widget';
import { renderChart, Chart } from 'browser-charts';
import { EventEmitter } from 'node:events';
import { formatTag } from 'custom-poly';

export default function fetch(request: Request) {
  const pathname = new URL(request.url).pathname;
  if (pathname === '/call-fn') {
    renderChart();
  }
  if (pathname === '/call-ctor') {
    new Chart();
  }
  if (pathname === '/call-static') {
    (Chart as { create: () => void }).create();
  }
  if (pathname === '/call-default') {
    (widget as { mount: () => void }).mount();
  }
  const em = new EventEmitter();
  return new Response(formatTag(em.kind) + ':' + typeof widget + ':' + typeof renderChart);
}\n`,
    );

    await build({
      configFile: false,
      root,
      logLevel: 'silent',
      plugins: [
        pbssr({
          enableInTest: true,
          ssr: {
            clientOnlyPackages: ['browser-widget'],
            clientStubs: {
              'browser-charts': { exports: ['renderChart', 'Chart'], reason: 'Use SVG fallback on server.' },
            },
            polyfills: {
              'node:events': { source: 'export class EventEmitter { kind = "events-poly"; }' },
              'custom-poly': './src/file-polyfill.ts',
            },
          },
        }),
      ],
    });

    const bundleCode = fs.readFileSync(path.join(root, 'dist/server/ssr/entry-server.cjs'), 'utf8');
    const sandbox: Record<string, unknown> = { URL, Request, Response, Error, Proxy, Symbol };
    sandbox.globalThis = sandbox;
    vm.runInNewContext(bundleCode, sandbox);
    const rawGlobal = sandbox.__PB_SSR__ as
      | ((req: Request) => Response)
      | { default: (req: Request) => Response };
    const handler = typeof rawGlobal === 'function' ? rawGlobal : rawGlobal.default;

    // Safe SSR path using real polyfills without calling unreachable stubs succeeds.
    const okRes = handler(new Request('https://example.test/ok'));
    expect(await okRes.text()).toBe('poly:events-poly:object:function');

    // Calling any stubbed API throws explicit PBSSR_CLIENT_STUB_CALLED error (never silent no-op).
    for (const [route, expectedText] of [
      ['/call-fn', 'browser-charts.renderChart'],
      ['/call-ctor', 'browser-charts.Chart'],
      ['/call-static', 'browser-charts.Chart.create'],
      ['/call-default', 'browser-widget.mount'],
    ] as const) {
      let caught: (Error & { code?: string }) | undefined;
      try {
        handler(new Request(`https://example.test${route}`));
      } catch (err) {
        caught = err as Error & { code?: string };
      }
      expect(caught).toBeInstanceOf(Error);
      expect(caught?.code).toBe(PBSSR_CLIENT_STUB_CALLED);
      expect(caught?.message).toContain(expectedText);
    }

    // Also verify the built bundle executes cleanly in real Goja on the safe route and fails fast on /call-fn.
    const pbssrRoot = fileURLToPath(new URL('../../', import.meta.url));
    const checkOk = execFileSync('go', ['run', './cmd/pbssr-check', '-dir', path.join(root, 'dist'), '-url', 'http://127.0.0.1/ok'], {
      cwd: pbssrRoot,
      encoding: 'utf8',
      timeout: 120_000,
    });
    expect(checkOk).toContain('PASS: Goja rendered HTTP 200');

    let gojaStubFailure = '';
    try {
      execFileSync('go', ['run', './cmd/pbssr-check', '-dir', path.join(root, 'dist'), '-url', 'http://127.0.0.1/call-fn'], {
        cwd: pbssrRoot,
        encoding: 'utf8',
        stdio: ['ignore', 'pipe', 'pipe'],
        timeout: 120_000,
      });
    } catch (err) {
      const execErr = err as { stderr?: string; stdout?: string };
      gojaStubFailure = `${execErr.stderr ?? ''}\n${execErr.stdout ?? ''}`;
    }
    expect(gojaStubFailure).toContain('browser-charts.renderChart');
    expect(gojaStubFailure).toContain('Use SVG fallback on server.');

    // Direct helper check.
    expect(createFailFastStubSource('demo-pkg', { exports: ['init'] })).toContain(PBSSR_CLIENT_STUB_CALLED);
  }, 120_000);

  it('bridges ssr.nativeModules to globalThis.require in Goja, enforces client/undeclared boundaries, and handles Node dev shims', async () => {
    const root = makeTempDir();
    fs.mkdirSync(path.join(root, 'src'), { recursive: true });
    fs.writeFileSync(
      path.join(root, 'index.html'),
      '<!doctype html><html><body><div id="root"><!--ssr-outlet--></div><script type="module" src="/src/entry-client.ts"></script></body></html>',
    );
    fs.writeFileSync(path.join(root, 'src/entry-client.ts'), 'console.log("client");\n');
    fs.writeFileSync(
      path.join(root, 'src/dev-kv.ts'),
      'export const has = (k: string) => k === "theme"; export const get = async (k: string) => k === "theme" ? "dark" : null;\n',
    );
    fs.writeFileSync(
      path.join(root, 'src/entry-server.ts'),
      `import { get, has } from 'app:kv';
export default async function fetch(_req: Request, ctx?: { template?: string }) {
  const val = await get('theme');
  const body = \`kv:\${has('theme')}:\${val}\`;
  return new Response(ctx?.template ? ctx.template.replace('<!--ssr-outlet-->', body) : body, {
    headers: { 'content-type': 'text/html; charset=utf-8' },
  });
}\n`,
    );

    // 1. Goja production build bridges app:kv to globalThis.require("app:kv").
    await build({
      configFile: false,
      root,
      logLevel: 'silent',
      plugins: [
        pbssr({
          enableInTest: true,
          ssr: {
            nativeModules: {
              'app:kv': { exports: ['get', 'has'], devShimPath: './src/dev-kv.ts' },
            },
          },
        }),
      ],
    });

    const bundleCode = fs.readFileSync(path.join(root, 'dist/server/ssr/entry-server.cjs'), 'utf8');

    // Works when globalThis.require('app:kv') provides get & has.
    const okSandbox: Record<string, unknown> = {
      Response,
      require: (id: string) => {
        if (id === 'app:kv') {
          return { has: () => true, get: async () => 'from-goja-require' };
        }
        throw new Error(`unknown module ${id}`);
      },
    };
    okSandbox.globalThis = okSandbox;
    vm.runInNewContext(bundleCode, okSandbox);
    const okGlobal = okSandbox.__PB_SSR__ as
      | ((req: Request) => Promise<Response>)
      | { default: (req: Request) => Promise<Response> };
    const okHandler = typeof okGlobal === 'function' ? okGlobal : okGlobal.default;
    expect(await (await okHandler(new Request('https://example.test/'))).text()).toBe('kv:true:from-goja-require');

    // Fails fast when require() is absent.
    const noReqSandbox: Record<string, unknown> = { Response, Error };
    noReqSandbox.globalThis = noReqSandbox;
    expect(() => vm.runInNewContext(bundleCode, noReqSandbox)).toThrow(/requires pbssr\/nodejs/);

    // Fails fast when a required export is missing from the native module.
    const missingExportSandbox: Record<string, unknown> = {
      Response,
      Error,
      require: () => ({ get: async () => 'only-get' }),
    };
    missingExportSandbox.globalThis = missingExportSandbox;
    expect(() => vm.runInNewContext(bundleCode, missingExportSandbox)).toThrow(/missing required export has/);

    // 2. Fast Node dev mode uses devShimPath cleanly.
    const devServer = await createServer({
      configFile: false,
      root,
      logLevel: 'silent',
      server: { host: '127.0.0.1', port: 0 },
      plugins: [
        pbssr({
          enableInTest: true,
          ssr: {
            nativeModules: {
              'app:kv': { exports: ['get', 'has'], devShimPath: './src/dev-kv.ts' },
            },
          },
        }),
      ],
    });
    await devServer.listen();
    try {
      const base = devServer.resolvedUrls!.local[0]!.replace(/\/$/, '');
      const res = await fetch(`${base}/`, { headers: { accept: 'text/html' } });
      expect(res.status).toBe(200);
      expect(await res.text()).toContain('kv:true:dark');
    } finally {
      await devServer.close();
    }

    // 3. Fast Node dev mode without a dev shim fails explicitly (never emits an empty stub).
    const noShimServer = await createServer({
      configFile: false,
      root,
      logLevel: 'silent',
      server: { host: '127.0.0.1', port: 0 },
      plugins: [
        pbssr({
          enableInTest: true,
          ssr: {
            nativeModules: {
              'app:kv': { exports: ['get', 'has'] },
            },
          },
        }),
      ],
    });
    try {
      let devErr: (Error & { code?: string }) | undefined;
      try {
        await noShimServer.ssrLoadModule(path.join(root, 'src/entry-server.ts'));
      } catch (err) {
        devErr = err as Error & { code?: string };
      }
      expect(devErr).toBeInstanceOf(Error);
      expect(devErr?.code).toBe(PBSSR_NATIVE_MODULE_UNAVAILABLE);
      expect(devErr?.message).toContain('no dev shim is configured');
      expect(devErr?.message).toContain('mode: "native"');
    } finally {
      await noShimServer.close();
    }

    // 4. Client boundary rejects native imports in browser code.
    const badClientRoot = makeTempDir();
    fs.mkdirSync(path.join(badClientRoot, 'src'), { recursive: true });
    fs.writeFileSync(
      path.join(badClientRoot, 'index.html'),
      '<div id="root"></div><script type="module" src="/src/entry-client.ts"></script>',
    );
    fs.writeFileSync(
      path.join(badClientRoot, 'src/entry-client.ts'),
      'import { get } from "app:kv"; console.log(get);\n',
    );
    fs.writeFileSync(path.join(badClientRoot, 'src/entry-server.ts'), 'export default () => new Response("ok");\n');
    await expect(
      build({
        configFile: false,
        root: badClientRoot,
        logLevel: 'silent',
        plugins: [pbssr({ enableInTest: true, ssr: { nativeModules: { 'app:kv': ['get'] } } })],
      }),
    ).rejects.toThrow(/cannot import native module "app:kv" in browser code/);

    // 5. SSR boundary rejects undeclared app:* native imports.
    const undeclaredRoot = makeTempDir();
    fs.mkdirSync(path.join(undeclaredRoot, 'src'), { recursive: true });
    fs.writeFileSync(
      path.join(undeclaredRoot, 'index.html'),
      '<div id="root"></div><script type="module" src="/src/entry-client.ts"></script>',
    );
    fs.writeFileSync(path.join(undeclaredRoot, 'src/entry-client.ts'), 'console.log("ok");\n');
    fs.writeFileSync(
      path.join(undeclaredRoot, 'src/entry-server.ts'),
      'import { secret } from "app:secret"; export default () => new Response(String(secret));\n',
    );
    await expect(
      build({
        configFile: false,
        root: undeclaredRoot,
        logLevel: 'silent',
        plugins: [pbssr({ enableInTest: true })],
      }),
    ).rejects.toThrow(/undeclared native import "app:secret"/);
  }, 120_000);
});

describe('unified library target build mode', () => {
  it('validates target options, rejects zero enabled targets and removed global alias', () => {
    expect(() => pbssr({ ssr: false })).toThrow(/at least one build target/);
    expect(() => pbssr({ library: { global: '__A__' } as never })).toThrow(/removed "global" alias|does not accept/);
    expect(() => pbssr({ library: { globalName: '123bad' } })).toThrow(/valid JavaScript identifier/);
    expect(() => pbssr({ library: { requires: ['invalid'] } })).toThrow(/invalid capability ID/);
    expect(() => pbssr({ defaults: { nativeModules: {} } as never })).toThrow(/authority-bearing/);
    expect(() => pbssr({ defaults: { clientStubs: {} } as never })).toThrow(/authority-bearing/);
    expect(() => pbssr({ ssr: { globalName: '__SAME__' }, email: { globalName: '__SAME__' } })).toThrow(/duplicate globalName/);
    expect(() => pbssr({ ssr: { outFile: 'server/shared/entry-a.cjs' }, email: { outFile: 'server/shared/entry-b.cjs' } })).toThrow(/generation directory collision/);
    expect(() => pbssr({ ssr: { outFile: 'server/shared/entry.cjs' }, email: { outFile: 'server/shared/entry.cjs' } })).toThrow(/output path collision/);
    expect(() => pbssr({ library: { outFile: '../escape.cjs' } })).toThrow(/traversal|"\.\." segments/);
    for (const removed of [
      'entry',
      'outFile',
      'globalName',
      'target',
      'conditions',
      'sourcemap',
      'define',
      'clientOnlyPackages',
      'clientStubs',
      'polyfills',
      'nativeModules',
      'requires',
      'enforceBoundaries',
      'fresh',
    ]) {
      expect(() => pbssr({ [removed]: 'legacy' } as never), removed).toThrow(/top-level option.*was removed/);
    }
    expect(() => pbssr({ default: true } as never)).toThrow(/unknown top-level option/);
  });

  it('builds a pure TS library with kind:"library" manifest, private .map, no HTML/client, and executes via Go runtime.Call', async () => {
    const root = makeTempDir();
    fs.mkdirSync(path.join(root, 'src'), { recursive: true });
    fs.writeFileSync(
      path.join(root, 'src/entry-library.ts'),
      [
        'export function summarize(nums: number[], base: string, rel: string) {',
        '  const total = nums.reduce((acc, n) => acc + n, 0);',
        '  const encoded = new TextDecoder().decode(new TextEncoder().encode(`${total}:${rel}`));',
        '  return {',
        '    total,',
        '    encoded,',
        '    url: new URL(rel, base).href,',
        '    nodeEnv: process.env.NODE_ENV,',
        '    tags: ["library", "goja"],',
        '  };',
        '}',
        '',
        'export async function formatAsync(name: string, n: number): Promise<string> {',
        '  return `${name}#${n}`;',
        '}',
        '',
        'export function failWithSourceMap(): never {',
        '  throw new Error("library-sourcemap-boom");',
        '}',
        '',
      ].join('\n'),
    );

    await build({
      configFile: false,
      root,
      logLevel: 'silent',
      plugins: [
        pbssr({
          enableInTest: true,
          library: {
            entry: 'src/entry-library.ts',
            globalName: '__MY_LIB__',
            requires: ['web.url', 'web.encoding'],
          },
        }),
      ],
    });

    const distDir = path.join(root, 'dist');
    const bundlePath = path.join(distDir, 'server/library/entry-library.cjs');
    const mapPath = `${bundlePath}.map`;
    const manifestPath = path.join(distDir, 'server/library/pbssr-manifest.json');

    expect(fs.existsSync(bundlePath)).toBe(true);
    expect(fs.existsSync(mapPath)).toBe(true);
    expect(fs.existsSync(manifestPath)).toBe(true);
    expect(fs.existsSync(path.join(distDir, 'client'))).toBe(false);
    expect(fs.existsSync(path.join(distDir, 'index.html'))).toBe(false);
    expect(fs.existsSync(path.join(distDir, 'server/ssr'))).toBe(false);

    const parsedMap = JSON.parse(fs.readFileSync(mapPath, 'utf8')) as { version: number; sources: string[] };
    expect(parsedMap.version).toBe(3);
    expect(parsedMap.sources.some((s) => s.includes('src/entry-library.ts'))).toBe(true);

    const manifest = JSON.parse(fs.readFileSync(manifestPath, 'utf8'));
    expectGenerationManifest(manifest, distDir, {
      version: 2,
      kind: 'library',
      entry: 'server/library/entry-library.cjs',
      global: '__MY_LIB__',
      requires: ['web.url', 'web.encoding'],
    }, { template: false, targetDir: 'server/library' });

    const pbssrRoot = fileURLToPath(new URL('../../', import.meta.url));

    const checked = execFileSync('go', ['run', './cmd/pbssr-check', '-dir', distDir, '-target', 'library'], {
      cwd: pbssrRoot,
      encoding: 'utf8',
      timeout: 120_000,
    });
    expect(checked).toContain('PASS: Goja compiled and initialized library bundle');

    const checkedCompileOnly = execFileSync('go', ['run', './cmd/pbssr-check', '-dir', distDir, '-compile-only'], {
      cwd: pbssrRoot,
      encoding: 'utf8',
      timeout: 120_000,
    });
    expect(checkedCompileOnly).toContain('PASS: Goja compiled and initialized library bundle');

    execFileSync('go', ['test', './runtime', '-run', '^TestViteLibraryBundleCall$', '-count=1'], {
      cwd: pbssrRoot,
      env: { ...process.env, PBSSR_TEST_LIBRARY_DIR: distDir },
      encoding: 'utf8',
      timeout: 120_000,
    });

    // Verify sourcemap: false opt-out and default src/entry-library.* probing.
    const noMapRoot = makeTempDir();
    fs.mkdirSync(path.join(noMapRoot, 'src'), { recursive: true });
    fs.writeFileSync(path.join(noMapRoot, 'src/entry-library.ts'), 'export const ping = () => "pong";\n');
    await build({
      configFile: false,
      root: noMapRoot,
      logLevel: 'silent',
      plugins: [pbssr({ enableInTest: true, library: { sourcemap: false } })],
    });
    expect(fs.existsSync(path.join(noMapRoot, 'dist/server/library/entry-library.cjs'))).toBe(true);
    expect(fs.existsSync(path.join(noMapRoot, 'dist/server/library/entry-library.cjs.map'))).toBe(false);
  }, 120_000);

  it('builds a library bundle with nativeModules and executes it in real Goja with pbssr/nodejs', async () => {
    const root = makeTempDir();
    fs.mkdirSync(path.join(root, 'src'), { recursive: true });
    fs.writeFileSync(
      path.join(root, 'src/entry-library.ts'),
      `import { get, has } from 'app:kv';
export async function readKV(key: string) {
  return { exists: has(key), value: await get(key) };
}\n`,
    );

    await build({
      configFile: false,
      root,
      logLevel: 'silent',
      plugins: [
        pbssr({
          enableInTest: true,
          library: {
            entry: 'src/entry-library.ts',
            globalName: '__PB_NATIVE_LIB__',
            nativeModules: { 'app:kv': { exports: ['get', 'has'] } },
          },
        }),
      ],
    });

    const nodejsDir = fileURLToPath(new URL('../../nodejs', import.meta.url));
    execFileSync('go', ['test', '.', '-run', '^TestViteNativeModuleBridge$', '-count=1'], {
      cwd: nodejsDir,
      env: { ...process.env, PBSSR_TEST_NATIVE_LIB_DIR: path.join(root, 'dist') },
      encoding: 'utf8',
      timeout: 120_000,
    });
  }, 120_000);
});
