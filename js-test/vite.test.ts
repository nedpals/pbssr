import fs from 'node:fs';
import { execFileSync } from 'node:child_process';
import { fileURLToPath } from 'node:url';
import os from 'node:os';
import path from 'node:path';
import vm from 'node:vm';
import { build, type Plugin } from 'vite';
import { afterEach, describe, expect, it } from 'vitest';
import pbSsrPlugin, {
  createClientStubPlugin,
  filterInheritedPlugins,
  matchesPattern,
  resolveEntryPath,
} from '../js/vite.js';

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
    expect(() => resolveEntryPath(root, 'src/custom-ssr.ts')).toThrow(/custom-ssr\.ts/);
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

describe('pbSsrPlugin integration', () => {
  it('builds client bundle, IIFE SSR bundle, and prerenderAssets', async () => {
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
  return new Response(\`hello:\${customHelper()}:\${typeof browserOnly}:\${req.url}\`);
}
`,
    );

    await build({
      configFile: false,
      root,
      logLevel: 'silent',
      plugins: [
        pbSsrPlugin({
          enableInTest: true,
          clientOnlyPackages: ['some-browser-only-lib'],
          clientStubs: {
            'custom-browser-lib': 'export const customHelper = () => "stubbed"; export default {};',
          },
          prerenderAssets: async () => ({
            'prerendered.json': '{"ok":true}',
          }),
        }),
      ],
    });

    const distDir = path.join(root, 'dist');
    const ssrBundlePath = path.join(distDir, 'server/entry-server.cjs');
    const prerenderedPath = path.join(distDir, 'prerendered.json');

    expect(fs.existsSync(path.join(distDir, 'index.html'))).toBe(true);
    expect(fs.existsSync(ssrBundlePath)).toBe(true);
    const descriptor = JSON.parse(fs.readFileSync(path.join(distDir, 'server/pbssr-manifest.json'), 'utf8'));
    expect(descriptor).toMatchObject({ version: 1, entry: 'server/entry-server.cjs', globalName: '__PB_SSR__', template: 'index.html', base: '/', clientManifest: '.vite/manifest.json', ssrManifest: '.vite/ssr-manifest.json' });
    expect(fs.existsSync(path.join(distDir, descriptor.clientManifest))).toBe(true);
    expect(fs.existsSync(path.join(distDir, descriptor.ssrManifest))).toBe(true);
    expect(fs.readFileSync(prerenderedPath, 'utf8')).toBe('{"ok":true}');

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
    expect(await response.text()).toBe('hello:stubbed:object:/about');

    // Test the actual Vite output in Goja, not only Node's vm implementation.
    const checked = execFileSync('go', ['run', './cmd/pbssr-check', '-bundle', ssrBundlePath], {
      cwd: fileURLToPath(new URL('../', import.meta.url)),
      encoding: 'utf8',
      timeout: 120_000,
    });
    expect(checked).toContain('PASS: Goja rendered HTTP 200');
  }, 120_000);
});

it('runs a portable default Fetch handler through the Goja host', async () => {
  const root = makeTempDir();
  fs.writeFileSync(path.join(root, 'index.html'), '<div></div><script type="module" src="/client.js"></script>');
  fs.writeFileSync(path.join(root, 'client.js'), 'console.log("client")');
  const helper = fileURLToPath(new URL('../js/server.ts', import.meta.url));
  fs.writeFileSync(path.join(root, 'handler.ts'), `import { createRequestHandler } from ${JSON.stringify(helper)}; export default createRequestHandler(() => new Response('portable'));`);
  await build({ configFile: false, root, logLevel: 'silent', plugins: [pbSsrPlugin({ entry: 'handler.ts', enableInTest: true })] });
  const output = execFileSync('go', ['run', './cmd/pbssr-check', '-bundle', path.join(root, 'dist/server/entry-server.cjs')], {
    cwd: fileURLToPath(new URL('../', import.meta.url)), encoding: 'utf8', timeout: 120_000,
  });
  expect(output).toContain('PASS: Goja rendered HTTP 200');
}, 120_000);

it('builds a framework-owned public fallback separately from the SSR template', async () => {
  const root = makeTempDir();
  fs.writeFileSync(path.join(root, 'index.html'), '<head><!--pbssr-head--></head><div id="root"></div><script type="module" src="/client.js"></script>');
  fs.writeFileSync(path.join(root, 'client.js'), 'console.log("client")');
  fs.writeFileSync(path.join(root, 'handler.js'), 'export default () => new Response("ok")');
  await build({ configFile: false, root, logLevel: 'silent', plugins: [pbSsrPlugin({ entry: 'handler.js', enableInTest: true, fallbackHead: () => '<title data-pbssr-head>Fallback</title>' })] });
  const dir = path.join(root, 'dist');
  const manifest = JSON.parse(fs.readFileSync(path.join(dir, 'server/pbssr-manifest.json'), 'utf8'));
  expect(manifest.template).toBe('server/template.html');
  expect(fs.readFileSync(path.join(dir, 'index.html'), 'utf8')).toContain('<title data-pbssr-head>Fallback</title>');
  expect(fs.readFileSync(path.join(dir, manifest.template), 'utf8')).toContain('<!--pbssr-head-->');
});
