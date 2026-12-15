import fs from 'node:fs';
import { execFileSync } from 'node:child_process';
import { fileURLToPath } from 'node:url';
import os from 'node:os';
import path from 'node:path';
import vm from 'node:vm';
import { build, createLogger, createServer, type Plugin } from 'vite';
import { afterEach, describe, expect, it, vi } from 'vitest';
import pbssrDefault, { createNodeStreamStubSource, nodeStreamStubs, pbssr } from '../js/vite.js';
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
} from '../js/node-stream-stub.js';
import {
  createBoundaryGuardPlugin,
  createClientStubPlugin,
  extractFetchHandler,
  filterInheritedPlugins,
  matchesPattern,
  resolveEntryPath,
  shouldHandleDevRequest,
} from '../js/vite-internal.js';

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
  it('stubs clientOnlyPackages as empty default export modules', () => {
    const plugin = createClientStubPlugin(['browser-only', /^@browser\//]);
    const resolveId = plugin.resolveId as (id: string) => string | null;
    const load = plugin.load as (id: string) => string | null;

    const resolved = resolveId('browser-only/sub');
    expect(resolved).toBe('\0pb-ssr-stub:browser-only/sub');
    expect(load(resolved!)).toBe('export default {};');

    expect(resolveId('@browser/widget')).toBe('\0pb-ssr-stub:@browser/widget');
    expect(resolveId('react')).toBeNull();
    expect(load('some-other-id')).toBeNull();
  });

  it('supports custom module source via clientStubs', () => {
    const plugin = createClientStubPlugin([], {
      'my-client-lib': 'export const init = () => "ok"; export default {};',
    });
    const resolveId = plugin.resolveId as (id: string) => string | null;
    const load = plugin.load as (id: string) => string | null;

    const resolvedExact = resolveId('my-client-lib');
    expect(resolvedExact).toBe('\0pb-ssr-stub:my-client-lib');
    expect(load(resolvedExact!)).toBe('export const init = () => "ok"; export default {};');

    const resolvedSubpath = resolveId('my-client-lib/sub');
    expect(resolvedSubpath).toBe('\0pb-ssr-stub:my-client-lib/sub');
    expect(load(resolvedSubpath!)).toBe('export const init = () => "ok"; export default {};');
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

    for (const specifier of ['pbssr/server', 'pbssr/react-server', 'pbssr/vite', 'server-only']) {
      expect(() => resolveId(specifier, '/app/src/client.ts', { ssr: false })).toThrow(
        new RegExp(`cannot import server-only module "${specifier}".*imported from /app/src/client\\.ts`),
      );
      expect(resolveId(specifier, '/app/src/entry-server.ts', { ssr: true })).toBeNull();
    }

    expect(resolveId('pbssr/client', '/app/src/client.ts', { ssr: false })).toBeNull();
    expect(resolveId('pbssr/react', '/app/src/client.ts', { ssr: false })).toBeNull();
    expect(resolveId('pbssr/nodejs', '/app/src/client.ts', { ssr: false })).toBeNull();
  });

  it('rejects unstubbed Node.js built-ins in ssr mode with actionable hints', () => {
    const plugin = createBoundaryGuardPlugin('ssr');
    const resolveId = plugin.resolveId as (id: string, importer?: string) => string | null;

    expect(() => resolveId('node:fs', '/app/src/entry-server.ts')).toThrow(
      /Goja SSR runtime does not include Node\.js built-in "node:fs".*imported from \/app\/src\/entry-server\.ts/,
    );
    expect(() => resolveId('fs', '/app/src/entry-server.ts')).toThrow(
      /Goja SSR runtime does not include Node\.js built-in "fs"/,
    );
    expect(() => resolveId('node:buffer', '/app/src/entry-server.ts')).toThrow(/pbssr\/nodejs/);
    expect(() => resolveId('node:stream', '/app/src/entry-server.ts')).toThrow(/nodeStreamStubs\(\).*readable-stream/);
    expect(resolveId('\0pb-ssr-stub:node:stream', '/app/src/entry-server.ts')).toBeNull();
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
    expect(() => resolveEntryPath(root)).toThrow(/pbssr\(\{ entry: '\.\.\.' \}\)/);
    expect(() => resolveEntryPath(root, 'src/custom-ssr.ts')).toThrow(/custom-ssr\.ts/);
    expect(() => resolveEntryPath(root, 'src/custom-ssr.ts')).toThrow(/pbssr\(\{ entry: '\.\.\.' \}\)/);
  });
});

describe('filterInheritedPlugins', () => {
  it('removes vite internal plugins and excluded plugin names', () => {
    const plugins: Plugin[] = [
      { name: 'vite:resolve' },
      { name: 'native:manifest-compatible' },
      { name: 'builtin:vite-json' },
      { name: 'pb-ssr' },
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
          clientOnlyPackages: ['some-browser-only-lib'],
          clientStubs: {
            'custom-browser-lib': 'export const customHelper = () => "stubbed"; export default {};',
          },
        }),
      ],
    });

    const distDir = path.join(root, 'dist');
    const clientDir = path.join(distDir, 'client');
    const ssrBundlePath = path.join(distDir, 'server/entry-server.cjs');

    expect(fs.existsSync(path.join(clientDir, 'index.html'))).toBe(true);
    expect(fs.existsSync(path.join(distDir, 'index.html'))).toBe(false);
    expect(fs.existsSync(ssrBundlePath)).toBe(true);
    expect(fs.existsSync(path.join(distDir, 'server/template.html'))).toBe(false);
    expect(fs.existsSync(path.join(clientDir, '.vite/manifest.json'))).toBe(false);

    const descriptor = JSON.parse(fs.readFileSync(path.join(distDir, 'server/pbssr-manifest.json'), 'utf8'));
    expect(descriptor).toEqual({
      version: 2,
      kind: 'ssr',
      clientDir: 'client',
      entry: 'server/entry-server.cjs',
      globalName: '__PB_SSR__',
      global: '__PB_SSR__',
      template: 'client/index.html',
    });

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
      cwd: fileURLToPath(new URL('../', import.meta.url)),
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
      plugins: [pbssr({ entry: 'handler.ts', enableInTest: true })],
    });

    const bundleCode = fs.readFileSync(path.join(root, 'dist/server/entry-server.cjs'), 'utf8');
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
    const helper = fileURLToPath(new URL('../js/server.ts', import.meta.url));
    fs.writeFileSync(
      path.join(root, 'handler.ts'),
      `import { createRequestHandler } from ${JSON.stringify(helper)}; export default createRequestHandler(() => ({ html: '<p>portable</p>' }));`,
    );

    await build({
      configFile: false,
      root,
      logLevel: 'silent',
      plugins: [pbssr({ entry: 'handler.ts', enableInTest: true })],
    });

    const bundleCode = fs.readFileSync(path.join(root, 'dist/server/entry-server.cjs'), 'utf8');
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
      cwd: fileURLToPath(new URL('../', import.meta.url)),
      encoding: 'utf8',
      timeout: 120_000,
    });
    expect(checked).toContain('PASS: Goja rendered HTTP 200');
  }, 120_000);

  it('serves SSR HTML in Vite dev server and respects devSsr: false', async () => {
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
  if (url.pathname === '/boom') throw new Error('ssr boom');
  return new Response(context.template.replace('<!--ssr-outlet-->', '<p>dev:' + url.pathname + '</p>'), {
    status: 200,
    headers: { 'content-type': 'text/html; charset=utf-8', 'x-ssr': '1' },
  });
}`,
    );

    const server = await createServer({
      configFile: false,
      root,
      logLevel: 'silent',
      server: { host: '127.0.0.1', port: 0 },
      plugins: [pbssr()],
    });
    await server.listen();
    try {
      const base = server.resolvedUrls!.local[0]!.replace(/\/$/, '');

      const ssrRes = await fetch(`${base}/hello`, { headers: { accept: 'text/html' } });
      expect(ssrRes.status).toBe(200);
      expect(ssrRes.headers.get('x-ssr')).toBe('1');
      const ssrBody = await ssrRes.text();
      expect(ssrBody).toContain('<p>dev:/hello</p>');
      expect(ssrBody).toContain('/@vite/client');

      const fallbackRes = await fetch(`${base}/boom`, { headers: { accept: 'text/html' } });
      expect(fallbackRes.status).toBe(200);
      expect(fallbackRes.headers.get('x-ssr')).toBeNull();
      expect(await fallbackRes.text()).toContain('<!--ssr-outlet-->');
    } finally {
      await server.close();
    }

    const disabledServer = await createServer({
      configFile: false,
      root,
      logLevel: 'silent',
      server: { host: '127.0.0.1', port: 0 },
      plugins: [pbssr({ devSsr: false })],
    });
    await disabledServer.listen();
    try {
      const base = disabledServer.resolvedUrls!.local[0]!.replace(/\/$/, '');
      const res = await fetch(`${base}/hello`, { headers: { accept: 'text/html' } });
      expect(res.headers.get('x-ssr')).toBeNull();
      expect(await res.text()).toContain('<!--ssr-outlet-->');
    } finally {
      await disabledServer.close();
    }
  }, 120_000);

  it('resolves relative fetch(/api/...) with cookies and passes devContext in Vite dev SSR', async () => {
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
          devContext: (req) => ({ requestId: String(req.headers['x-req-id'] ?? 'none') }),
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

  it('warns with actionable diagnostics when dev SSR entry lacks a handler or returns a non-Response', async () => {
    const root = makeTempDir();
    fs.mkdirSync(path.join(root, 'src'), { recursive: true });
    fs.writeFileSync(
      path.join(root, 'index.html'),
      '<!doctype html><html><head><title>App</title></head><body><div id="root"><!--ssr-outlet--></div></body></html>',
    );

    // 1. Entry exists without a valid fetch export.
    fs.writeFileSync(path.join(root, 'src/entry-server.ts'), 'export const notAHandler = 123;\n');
    const logger1 = createLogger('warn', { allowClearScreen: false });
    const warn1 = vi.spyOn(logger1, 'warn').mockImplementation(() => {});
    const server1 = await createServer({
      configFile: false,
      root,
      customLogger: logger1,
      server: { host: '127.0.0.1', port: 0 },
      plugins: [pbssr()],
    });
    await server1.listen();
    try {
      const base = server1.resolvedUrls!.local[0]!.replace(/\/$/, '');
      const res = await fetch(`${base}/`, { headers: { accept: 'text/html' } });
      expect(res.status).toBe(200);
      expect(await res.text()).toContain('<!--ssr-outlet-->');
      expect(warn1).toHaveBeenCalledWith(expect.stringMatching(/default function.*default\.fetch.*named fetch/));
    } finally {
      await server1.close();
    }

    // 2. Entry exports a handler that returns a non-Response value.
    fs.writeFileSync(path.join(root, 'src/entry-server.ts'), 'export default () => "not a response";\n');
    const logger2 = createLogger('warn', { allowClearScreen: false });
    const warn2 = vi.spyOn(logger2, 'warn').mockImplementation(() => {});
    const server2 = await createServer({
      configFile: false,
      root,
      customLogger: logger2,
      server: { host: '127.0.0.1', port: 0 },
      plugins: [pbssr()],
    });
    await server2.listen();
    try {
      const base = server2.resolvedUrls!.local[0]!.replace(/\/$/, '');
      const res = await fetch(`${base}/`, { headers: { accept: 'text/html' } });
      expect(res.status).toBe(200);
      expect(await res.text()).toContain('<!--ssr-outlet-->');
      expect(warn2).toHaveBeenCalledWith(expect.stringMatching(/instead of a Response/));
    } finally {
      await server2.close();
    }
  }, 120_000);

  it.each(['pbssr/server', 'pbssr/react-server', 'server-only'])(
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
          clientStubs: {
            'node:stream': 'export class Readable {}; export default { Readable };',
          },
        }),
      ],
    });

    const bundleCode = fs.readFileSync(path.join(root, 'dist/server/entry-server.cjs'), 'utf8');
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
        pbssr({ enableInTest: true, enforceBoundaries: false }),
        resolveVirtualModules,
      ],
    });

    expect(fs.existsSync(path.join(root, 'dist/server/entry-server.cjs'))).toBe(true);
  }, 120_000);

  it('rejects pbssr/server in client code even when pbssr is resolvable in node_modules', async () => {
    const root = makeTempDir();
    fs.mkdirSync(path.join(root, 'src'), { recursive: true });
    fs.mkdirSync(path.join(root, 'node_modules/pbssr'), { recursive: true });
    fs.writeFileSync(
      path.join(root, 'node_modules/pbssr/package.json'),
      JSON.stringify({
        name: 'pbssr',
        type: 'module',
        exports: {
          './server': './server.js',
        },
      }),
    );
    fs.writeFileSync(
      path.join(root, 'node_modules/pbssr/server.js'),
      'export const createRequestHandler = (fn) => fn;\n',
    );
    fs.writeFileSync(
      path.join(root, 'index.html'),
      '<div id="root"></div><script type="module" src="/src/entry-client.ts"></script>',
    );
    fs.writeFileSync(
      path.join(root, 'src/entry-client.ts'),
      `import { createRequestHandler } from 'pbssr/server'; console.log(createRequestHandler);\n`,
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
    ).rejects.toThrow(/cannot import server-only module "pbssr\/server".*entry-client\.ts/);
  }, 120_000);

  it('skips the client boundary guard under Vitest unless enableInTest is true', () => {
    expect(pbssr().map((p) => p.name)).toEqual(['pb-ssr']);
    expect(pbssr({ enableInTest: true }).map((p) => p.name)).toEqual([
      'pb-ssr-boundary-guard-client',
      'pb-ssr',
    ]);
  });

  it('supports sourcemap: false opt-out, validates requires/outFile, and maps TS/JSX exceptions in Goja', async () => {
    // Reject invalid capability IDs immediately at plugin config time.
    expect(() => pbssr({ requires: [''] })).toThrow(/invalid capability ID/);
    expect(() => pbssr({ requires: ['WEB.fetch'] })).toThrow(/invalid capability ID/);
    expect(() => pbssr({ requires: ['web'] })).toThrow(/invalid capability ID/);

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
          sourcemap: false,
          requires: ['web.fetch', 'web.streams.readable', 'web.fetch'],
        }),
      ],
    });

    const optOutDist = path.join(optOutRoot, 'dist');
    expect(fs.existsSync(path.join(optOutDist, 'server/entry-server.cjs'))).toBe(true);
    expect(fs.existsSync(path.join(optOutDist, 'server/entry-server.cjs.map'))).toBe(false);
    const optOutManifest = JSON.parse(fs.readFileSync(path.join(optOutDist, 'server/pbssr-manifest.json'), 'utf8'));
    expect(optOutManifest).toEqual({
      version: 2,
      kind: 'ssr',
      clientDir: 'client',
      entry: 'server/entry-server.cjs',
      globalName: '__PB_SSR__',
      global: '__PB_SSR__',
      template: 'client/index.html',
      requires: ['web.fetch', 'web.streams.readable'],
    });

    const checkedOk = execFileSync('go', ['run', './cmd/pbssr-check', '-dir', optOutDist], {
      cwd: fileURLToPath(new URL('../', import.meta.url)),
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
            outFile: 'client/entry-server.cjs',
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
        'const React = { createElement: (tag: string, props: Record<string, unknown> | null) => ({ tag, props }) };',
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
    expect(fs.existsSync(path.join(jsxDist, 'server/entry-server.cjs.map'))).toBe(true);
    for (const entry of fs.readdirSync(path.join(jsxDist, 'client'), { recursive: true, withFileTypes: true })) {
      expect(entry.name.endsWith('.map')).toBe(false);
    }

    let checkFailure = '';
    try {
      execFileSync('go', ['run', './cmd/pbssr-check', '-dir', jsxDist], {
        cwd: fileURLToPath(new URL('../', import.meta.url)),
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
      plugins: [pbssr({ enableInTest: true, requires: ['web.fetch', 'node.fs'] })],
    });
    let capFailure = '';
    try {
      execFileSync('go', ['run', './cmd/pbssr-check', '-dir', path.join(unsupportedRoot, 'dist'), '-compile-only'], {
        cwd: fileURLToPath(new URL('../', import.meta.url)),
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
  it('exports fail-fast classes and functions from pbssr/node-stream-stub with actionable errors', () => {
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
      plugins: [pbssr({ enableInTest: true, clientStubs: { ...stubs } })],
    });

    const bundleSource = fs.readFileSync(path.join(root, 'dist/server/entry-server.cjs'), 'utf8');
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
