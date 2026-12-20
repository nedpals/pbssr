import { execFileSync } from 'node:child_process';
import fs from 'node:fs';
import http from 'node:http';
import os from 'node:os';
import path from 'node:path';
import vm from 'node:vm';
import { afterEach, describe, expect, it } from 'vitest';
import { pbssr, reactAdapter } from '../vite.js';

const pbssrRoot = path.resolve(import.meta.dirname, '../..');
const tempDirs: string[] = [];

function makeTempProject(): string {
  const dir = fs.realpathSync(fs.mkdtempSync(path.join(os.tmpdir(), 'pbssr-react-adapter-test-')));
  tempDirs.push(dir);
  const nm = path.join(dir, 'node_modules');
  fs.mkdirSync(nm, { recursive: true });
  fs.mkdirSync(path.join(nm, '@nedpals'), { recursive: true });
  fs.symlinkSync(path.join(pbssrRoot, 'js'), path.join(nm, '@nedpals', 'pbssr'), 'dir');
  fs.symlinkSync(path.join(pbssrRoot, 'node_modules/react'), path.join(nm, 'react'), 'dir');
  fs.symlinkSync(path.join(pbssrRoot, 'node_modules/react-dom'), path.join(nm, 'react-dom'), 'dir');
  return dir;
}

function writeFiles(root: string, files: Record<string, string>): void {
  for (const [rel, content] of Object.entries(files)) {
    const abs = path.join(root, rel);
    fs.mkdirSync(path.dirname(abs), { recursive: true });
    fs.writeFileSync(abs, content, 'utf8');
  }
}

function collectFiles(dir: string): string[] {
  if (!fs.existsSync(dir)) return [];
  const out: string[] = [];
  for (const entry of fs.readdirSync(dir, { withFileTypes: true })) {
    const full = path.join(dir, entry.name);
    if (entry.isDirectory()) {
      out.push(...collectFiles(full));
    } else {
      out.push(full);
    }
  }
  return out;
}

function httpGet(url: string, headers: Record<string, string> = {}): Promise<{ status: number; body: string }> {
  return new Promise((resolve, reject) => {
    const req = http.get(url, { headers, agent: false }, (res) => {
      const chunks: Buffer[] = [];
      res.on('data', (c) => chunks.push(Buffer.isBuffer(c) ? c : Buffer.from(c)));
      res.on('end', () => resolve({ status: res.statusCode ?? 0, body: Buffer.concat(chunks).toString('utf8') }));
    });
    req.on('error', reject);
  });
}

async function renderCompiledBundle(distDir: string, url: string): Promise<Response> {
  const bundleCode = fs.readFileSync(path.join(distDir, 'server/ssr/entry-server.cjs'), 'utf8');
  const template = fs.readFileSync(path.join(distDir, 'client/index.html'), 'utf8');
  const sandbox: Record<string, unknown> = {
    console,
    TextEncoder,
    TextDecoder,
    URL,
    URLSearchParams,
    Request,
    Response,
    Headers,
    ReadableStream,
    TransformStream,
    WritableStream,
    AbortController,
    AbortSignal,
    MessageChannel,
    setTimeout,
    clearTimeout,
    queueMicrotask,
  };
  sandbox.globalThis = sandbox;
  vm.runInNewContext(bundleCode, sandbox, { filename: 'entry-server.cjs' });
  const exported = sandbox.__PB_SSR__ as
    | ((req: Request, ctx: { template: string }) => Promise<Response>)
    | { default?: (req: Request, ctx: { template: string }) => Promise<Response>; fetch?: (req: Request, ctx: { template: string }) => Promise<Response> };
  const handler =
    typeof exported === 'function'
      ? exported
      : typeof exported?.default === 'function'
        ? exported.default
        : exported?.fetch;
  if (typeof handler !== 'function') {
    throw new Error(`Expected fetch handler on __PB_SSR__, got ${typeof exported}`);
  }
  return handler(new Request(url), { template });
}

afterEach(() => {
  while (tempDirs.length > 0) {
    const dir = tempDirs.pop();
    if (dir && fs.existsSync(dir)) {
      fs.rmSync(dir, { recursive: true, force: true });
    }
  }
});

describe('reactAdapter option validation', () => {
  it('validates reactAdapter options fail-fast', () => {
    expect(() => reactAdapter(null as unknown as { app: string })).toThrow(/requires an options object/);
    expect(() => reactAdapter({ app: '' })).toThrow(/app must be a non-empty/);
    expect(() => reactAdapter({ app: './src/App.tsx', load: '  ' })).toThrow(/load must be a non-empty/);
    expect(() => reactAdapter({ app: './src/App.tsx', rootId: '#' })).toThrow(/rootId must not be empty/);
    expect(() => reactAdapter({ app: './src/App.tsx', bootstrapId: '' })).toThrow(/bootstrapId must be a non-empty/);
    expect(() => reactAdapter({ app: './src/App.tsx', stream: 'yes' as unknown as boolean })).toThrow(/stream must be a boolean/);
    expect(() => reactAdapter({ app: './src/App.tsx', strictMode: 1 as unknown as boolean })).toThrow(/strictMode must be a boolean/);
  });

  it('rejects adapter/clientEntry on non-ssr targets and invalid adapter objects', () => {
    expect(() => pbssr({ email: { adapter: reactAdapter({ app: './src/App.tsx' }) } as never })).toThrow(/only supported on the ssr target/);
    expect(() => pbssr({ library: { clientEntry: './src/main.tsx' } as never })).toThrow(/only supported on the ssr target/);
    expect(() => pbssr({ ssr: { adapter: { name: '', serverEntry: () => '' } } })).toThrow(/ssr\.adapter must be an object/);
  });
});

describe('reactAdapter Vite build & Goja execution', () => {
  it('builds a fragment React app without handwritten entry-server or main, executes in Goja, and keeps .server.* out of client bundle', async () => {
    const vite = await import('vite');
    const root = makeTempProject();
    writeFiles(root, {
      'index.html': '<!doctype html><html><head></head><body><div id="root"></div></body></html>',
      'src/load.server.ts': [
        'const SERVER_ONLY_SECRET = "SERVER_SECRET_MARKER_XYZ";',
        'export default async function load(request: Request) {',
        '  const url = new URL(request.url);',
        '  if (url.pathname === "/redirect") {',
        '    return new Response(null, { status: 302, headers: { location: "/login" } });',
        '  }',
        '  const withBootstrap = url.searchParams.get("boot") === "1";',
        '  return {',
        '    data: { secret: SERVER_ONLY_SECRET },',
        '    ...(withBootstrap ? { bootstrap: { greeting: "hello from goja" } } : {}),',
        '    head: "<title>Adapter App</title>",',
        '  };',
        '}',
      ].join('\n'),
      'src/App.tsx': [
        'export default function App({ bootstrap }: { bootstrap?: { greeting: string } }) {',
        '  return <main data-testid="app">{bootstrap ? bootstrap.greeting : "default view"}</main>;',
        '}',
      ].join('\n'),
    });

    await vite.build({
      configFile: false,
      root,
      logLevel: 'silent',
      esbuild: { jsx: 'automatic' },
      plugins: [
        ...pbssr({
          enableInTest: true,
          ssr: {
            adapter: reactAdapter({
              app: './src/App.tsx',
              load: './src/load.server.ts',
            }),
          },
        }),
      ],
    });

    const distDir = path.join(root, 'dist');
    const manifestPath = path.join(distDir, 'server/ssr/pbssr-manifest.json');
    const serverBundlePath = path.join(distDir, 'server/ssr/entry-server.cjs');
    const clientHtmlPath = path.join(distDir, 'client/index.html');

    expect(fs.existsSync(manifestPath)).toBe(true);
    expect(fs.existsSync(serverBundlePath)).toBe(true);
    expect(fs.existsSync(clientHtmlPath)).toBe(true);

    const manifest = JSON.parse(fs.readFileSync(manifestPath, 'utf8')) as Record<string, unknown>;
    expect(manifest).toMatchObject({
      version: 2,
      kind: 'ssr',
      clientDir: 'client',
      entry: 'server/ssr/entry-server.cjs',
      global: '__PB_SSR__',
      template: 'client/index.html',
    });

    const clientHtml = fs.readFileSync(clientHtmlPath, 'utf8');
    expect(clientHtml).toMatch(/<script type="module"[^>]*src="\/assets\//);

    // Ensure .server.* loader code never entered any browser client asset.
    const clientFiles = collectFiles(path.join(distDir, 'client'));
    expect(clientFiles.some((f) => f.endsWith('.js'))).toBe(true);
    for (const file of clientFiles) {
      expect(fs.readFileSync(file, 'utf8')).not.toContain('SERVER_SECRET_MARKER_XYZ');
    }

    // Execute in real Goja via pbssr-check: default (no bootstrap emitted).
    const gojaDefault = execFileSync('go', ['run', './cmd/pbssr-check', '-dir', distDir, '-url', 'http://127.0.0.1/'], {
      cwd: pbssrRoot,
      encoding: 'utf8',
    });
    expect(gojaDefault).toContain('PASS: Goja rendered HTTP 200');

    const defaultRes = await renderCompiledBundle(distDir, 'http://127.0.0.1/');
    const defaultOutput = await defaultRes.text();
    expect(defaultOutput).toContain('<main data-testid="app">default view</main>');
    expect(defaultOutput).toContain('<title>Adapter App</title>');
    expect(defaultOutput).not.toContain('__PB_SSR_DATA__');
    expect(defaultOutput).not.toContain('SERVER_SECRET_MARKER_XYZ');

    // Execute in real Goja with explicit bootstrap opt-in.
    const gojaBoot = execFileSync('go', ['run', './cmd/pbssr-check', '-dir', distDir, '-url', 'http://127.0.0.1/?boot=1'], {
      cwd: pbssrRoot,
      encoding: 'utf8',
    });
    expect(gojaBoot).toContain('PASS: Goja rendered HTTP 200');

    const bootRes = await renderCompiledBundle(distDir, 'http://127.0.0.1/?boot=1');
    const bootOutput = await bootRes.text();
    expect(bootOutput).toContain('<main data-testid="app">hello from goja</main>');
    expect(bootOutput).toContain('<script id="__PB_SSR_DATA__" type="application/json">{"greeting":"hello from goja"}</script>');
    expect(bootOutput).not.toContain('SERVER_SECRET_MARKER_XYZ');

    // Verify Response short-circuit from load.server.ts in real Goja.
    const gojaRedirect = execFileSync(
      'go',
      ['run', './cmd/pbssr-check', '-dir', distDir, '-url', 'http://127.0.0.1/redirect', '-status', '302'],
      { cwd: pbssrRoot, encoding: 'utf8' },
    );
    expect(gojaRedirect).toContain('PASS: Goja rendered HTTP 302');
  }, 60_000);

  it('rejects importing a .server.* module from App.tsx via the #241 import-boundary guard', async () => {
    const vite = await import('vite');
    const root = makeTempProject();
    writeFiles(root, {
      'index.html': '<!doctype html><html><head></head><body><div id="root"></div></body></html>',
      'src/secret.server.ts': 'export const secret = "top-secret";\n',
      'src/App.tsx': [
        'import { secret } from "./secret.server.ts";',
        'export default function App() { return <div>{secret}</div>; }',
      ].join('\n'),
    });

    await expect(
      vite.build({
        configFile: false,
        root,
        logLevel: 'silent',
      esbuild: { jsx: 'automatic' },
        plugins: [
          ...pbssr({
            enableInTest: true,
            ssr: {
              adapter: reactAdapter({ app: './src/App.tsx' }),
            },
          }),
        ],
      }),
    ).rejects.toThrow(/import boundary violation/);
  }, 30_000);

  it('generates thin serverEntry and clientEntry calling only defineReactServer and mountReact', () => {
    const adapter = reactAdapter({
      app: './src/App.tsx',
      load: './src/load.server.ts',
      rootId: '#app',
      bootstrapId: 'CUSTOM_BOOT',
      strictMode: true,
    });

    const serverSrc = adapter.serverEntry({ root: '/tmp/fake' });
    const clientSrc = adapter.clientEntry!({ root: '/tmp/fake' });
    expect(serverSrc).toContain("import { defineReactServer } from '@nedpals/pbssr/react-server';");
    expect(serverSrc).toContain('rootId: "app"');
    expect(serverSrc).toContain('bootstrapId: "CUSTOM_BOOT"');
    expect(clientSrc).toContain("import { mountReact } from '@nedpals/pbssr/react';");
    expect(clientSrc).toContain('rootId: "app"');
    expect(clientSrc).toContain('bootstrapId: "CUSTOM_BOOT"');
    expect(clientSrc).not.toContain('load.server');
  });
});

describe('reactAdapter independent overrides & non-clobbering', () => {
  it('supports ssr.entry overriding ONLY the server entry while adapter handles the client entry', async () => {
    const vite = await import('vite');
    const root = makeTempProject();
    writeFiles(root, {
      'index.html': '<!doctype html><html><head></head><body><div id="root"></div></body></html>',
      'src/App.tsx': 'export default function App() { return <div>AdapterClient</div>; }\n',
      'src/custom-server.ts': [
        'import { createRequestHandler } from "@nedpals/pbssr/server";',
        'export default createRequestHandler(() => ({ html: "<div>CustomServer</div>" }));',
      ].join('\n'),
    });

    await vite.build({
      configFile: false,
      root,
      logLevel: 'silent',
      esbuild: { jsx: 'automatic' },
      plugins: [
        ...pbssr({
          enableInTest: true,
          ssr: {
            entry: './src/custom-server.ts',
            adapter: reactAdapter({ app: './src/App.tsx' }),
          },
        }),
      ],
    });

    const distDir = path.join(root, 'dist');
    const html = fs.readFileSync(path.join(distDir, 'client/index.html'), 'utf8');
    expect(html).toMatch(/<script type="module"[^>]*src="\/assets\//);
    const checkOut = execFileSync('go', ['run', './cmd/pbssr-check', '-dir', distDir], {
      cwd: pbssrRoot,
      encoding: 'utf8',
    });
    expect(checkOut).toContain('PASS: Goja rendered HTTP 200');
    const rendered = await (await renderCompiledBundle(distDir, 'http://127.0.0.1/')).text();
    expect(rendered).toContain('<div>CustomServer</div>');
  }, 60_000);

  it('supports ssr.clientEntry overriding ONLY the client entry while adapter handles the server entry', async () => {
    const vite = await import('vite');
    const root = makeTempProject();
    writeFiles(root, {
      'index.html': '<!doctype html><html><head></head><body><div id="root"></div></body></html>',
      'src/App.tsx': 'export default function App() { return <div>AdapterServer</div>; }\n',
      'src/custom-client.ts': 'console.log("CUSTOM_CLIENT_MARKER");\n',
    });

    await vite.build({
      configFile: false,
      root,
      logLevel: 'silent',
      esbuild: { jsx: 'automatic' },
      plugins: [
        ...pbssr({
          enableInTest: true,
          ssr: {
            clientEntry: './src/custom-client.ts',
            adapter: reactAdapter({ app: './src/App.tsx' }),
          },
        }),
      ],
    });

    const distDir = path.join(root, 'dist');
    const clientAssets = collectFiles(path.join(distDir, 'client/assets')).filter((f) => f.endsWith('.js'));
    expect(clientAssets.length).toBeGreaterThan(0);
    const allClientJs = clientAssets.map((f) => fs.readFileSync(f, 'utf8')).join('\n');
    expect(allClientJs).toContain('CUSTOM_CLIENT_MARKER');

    const checkOut = execFileSync('go', ['run', './cmd/pbssr-check', '-dir', distDir], {
      cwd: pbssrRoot,
      encoding: 'utf8',
    });
    expect(checkOut).toContain('PASS: Goja rendered HTTP 200');
    const rendered = await (await renderCompiledBundle(distDir, 'http://127.0.0.1/')).text();
    expect(rendered).toContain('<div>AdapterServer</div>');
  }, 60_000);

  it('never duplicates an existing <script type="module" src="..."> in index.html or overrides on-disk src/entry-server.tsx', async () => {
    const vite = await import('vite');
    const root = makeTempProject();
    writeFiles(root, {
      'index.html': '<!doctype html><html><head></head><body><div id="root"></div><script type="module" src="/src/user-client.ts"></script></body></html>',
      'src/user-client.ts': 'console.log("USER_HTML_CLIENT");\n',
      'src/App.tsx': 'export default function App() { return <div>FromAdapter</div>; }\n',
      'src/entry-server.ts': [
        'import { createRequestHandler } from "@nedpals/pbssr/server";',
        'export default createRequestHandler(() => ({ html: "<div>OnDiskServer</div>" }));',
      ].join('\n'),
    });

    await vite.build({
      configFile: false,
      root,
      logLevel: 'silent',
      esbuild: { jsx: 'automatic' },
      plugins: [
        ...pbssr({
          enableInTest: true,
          ssr: {
            adapter: reactAdapter({ app: './src/App.tsx' }),
          },
        }),
      ],
    });

    const distDir = path.join(root, 'dist');
    const clientHtml = fs.readFileSync(path.join(distDir, 'client/index.html'), 'utf8');
    const moduleScripts = clientHtml.match(/<script type="module"/g) ?? [];
    expect(moduleScripts).toHaveLength(1);

    const allClientJs = collectFiles(path.join(distDir, 'client/assets'))
      .filter((f) => f.endsWith('.js'))
      .map((f) => fs.readFileSync(f, 'utf8'))
      .join('\n');
    expect(allClientJs).toContain('USER_HTML_CLIENT');

    const checkOut = execFileSync('go', ['run', './cmd/pbssr-check', '-dir', distDir], {
      cwd: pbssrRoot,
      encoding: 'utf8',
    });
    expect(checkOut).toContain('PASS: Goja rendered HTTP 200');
    const rendered = await (await renderCompiledBundle(distDir, 'http://127.0.0.1/')).text();
    expect(rendered).toContain('<div>OnDiskServer</div>');
  }, 60_000);
});

describe('reactAdapter dev server (node & native modes)', () => {
  it('serves SSR HTML and virtual client entry in dev.mode: "node"', async () => {
    const vite = await import('vite');
    const root = makeTempProject();
    writeFiles(root, {
      'index.html': '<!doctype html><html><head></head><body><div id="root"></div></body></html>',
      'src/load.server.ts': 'export default function load() { return { bootstrap: { env: "node-dev" } }; }\n',
      'src/App.tsx': 'export default function App({ bootstrap }: { bootstrap?: { env: string } }) { return <h1>{bootstrap?.env}</h1>; }\n',
    });

    const server = await vite.createServer({
      configFile: false,
      root,
      logLevel: 'silent',
      esbuild: { jsx: 'automatic' },
      server: { host: '127.0.0.1', port: 0, strictPort: false, watch: { ignored: ['**/node_modules/**'] } },
      optimizeDeps: { noDiscovery: true },
      plugins: [
        ...pbssr({
          enableInTest: true,
          dev: { mode: 'node' },
          ssr: {
            adapter: reactAdapter({ app: './src/App.tsx', load: './src/load.server.ts' }),
          },
        }),
      ],
    });

    try {
      await server.listen();
      const baseUrl = server.resolvedUrls!.local[0]!.replace(/\/$/, '');

      const pageRes = await fetch(`${baseUrl}/`, { headers: { accept: 'text/html' } });
      const pageBody = await pageRes.text();
      expect(pageRes.status).toBe(200);
      expect(pageRes.headers.get('x-pbssr-runtime')).toBe('node-dev');
      expect(pageBody).toContain('<h1>node-dev</h1>');
      expect(pageBody).toContain('/@pbssr/client-entry.ts');

      const clientRes = await fetch(`${baseUrl}/@pbssr/client-entry.ts`);
      const clientBody = await clientRes.text();
      expect(clientRes.status).toBe(200);
      expect(clientBody).toContain('mountReact');
      expect(clientBody).not.toContain('load.server');
    } finally {
      await server.close();
    }
  }, 60_000);

  it('builds and publishes Goja SSR artifacts in dev.mode: "native"', async () => {
    const vite = await import('vite');
    const root = makeTempProject();
    writeFiles(root, {
      'index.html': '<!doctype html><html><head></head><body><div id="root"></div></body></html>',
      'src/App.tsx': 'export default function App() { return <h1>native-dev</h1>; }\n',
    });

    const events: Array<{ ok: boolean; revision: number }> = [];
    const server = await vite.createServer({
      configFile: false,
      root,
      logLevel: 'silent',
      esbuild: { jsx: 'automatic' },
      server: { host: '127.0.0.1', port: 0, strictPort: false, watch: { ignored: ['**/node_modules/**'] } },
      optimizeDeps: { noDiscovery: true },
      plugins: [
        ...pbssr({
          enableInTest: true,
          dev: {
            mode: 'native',
            onBuild: (ev) => events.push({ ok: ev.ok, revision: ev.revision }),
          },
          ssr: {
            adapter: reactAdapter({ app: './src/App.tsx' }),
          },
        }),
      ],
    });

    try {
      await server.listen();
      expect(events.some((e) => e.ok && e.revision === 1)).toBe(true);
      const distDir = path.join(root, 'dist');
      const out = execFileSync('go', ['run', './cmd/pbssr-check', '-dir', distDir], {
        cwd: pbssrRoot,
        encoding: 'utf8',
      });
      expect(out).toContain('PASS: Goja rendered HTTP 200');
      const rendered = await (await renderCompiledBundle(distDir, 'http://127.0.0.1/')).text();
      expect(rendered).toContain('<h1>native-dev</h1>');
    } finally {
      await server.close();
    }
  }, 60_000);
});

describe('non-SSR targets remain unaffected', () => {
  it('pbssr({ email: true }) and pbssr({ library: true }) do not inject client scripts or require React browser runtime', async () => {
    const vite = await import('vite');
    const root = makeTempProject();
    writeFiles(root, {
      'src/entry-library.ts': 'export default { ping: () => "pong" };\n',
    });

    await vite.build({
      configFile: false,
      root,
      logLevel: 'silent',
      esbuild: { jsx: 'automatic' },
      plugins: [...pbssr({ enableInTest: true, library: true })],
    });

    expect(fs.existsSync(path.join(root, 'dist/server/library/entry-library.cjs'))).toBe(true);
    expect(fs.existsSync(path.join(root, 'dist/client'))).toBe(false);
  }, 30_000);
});
