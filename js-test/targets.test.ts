import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { build, type Plugin } from 'vite';
import { afterEach, describe, expect, it } from 'vitest';
import { pbssr, type PbSsrPluginOptions } from '../js/vite.js';

const tempDirs: string[] = [];

function makeTempDir(): string {
  const dir = fs.realpathSync(fs.mkdtempSync(path.join(os.tmpdir(), 'pbssr-targets-test-')));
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

function writeProject(root: string, options: { index?: boolean; entryServer?: boolean; entryEmail?: boolean; entryLibrary?: boolean } = {}): void {
  const { index = true, entryServer = true, entryEmail = true, entryLibrary = true } = options;
  fs.mkdirSync(path.join(root, 'src'), { recursive: true });
  if (index) {
    fs.writeFileSync(
      path.join(root, 'index.html'),
      '<!doctype html><html><body><div id="root"></div><script type="module" src="/src/main.ts"></script></body></html>',
    );
    fs.writeFileSync(path.join(root, 'src/main.ts'), 'console.log("client-v1");\n');
  }
  if (entryServer) {
    fs.writeFileSync(path.join(root, 'src/entry-server.ts'), 'export default () => new Response("ssr-ok", { headers: { "content-type": "text/html" } });\n');
  }
  if (entryEmail) {
    fs.writeFileSync(
      path.join(root, 'src/entry-email.ts'),
      'export default { render() { return { html: "<p>mail</p>", text: "mail" }; }, list() { return []; } };\n',
    );
  }
  if (entryLibrary) {
    fs.writeFileSync(path.join(root, 'src/entry-library.ts'), 'export function add(a: number, b: number) { return a + b; }\n');
  }
}

function readManifest(distDir: string, kind: 'ssr' | 'email' | 'library'): Record<string, any> {
  return JSON.parse(fs.readFileSync(path.join(distDir, 'server', kind, 'pbssr-manifest.json'), 'utf8'));
}

function expectTargetManifest(distDir: string, kind: 'ssr' | 'email' | 'library', expected: Record<string, unknown>): Record<string, any> {
  const manifest = readManifest(distDir, kind);
  expect(manifest).toMatchObject({ version: 2, kind, ...expected });
  expect(typeof manifest.entry).toBe('string');
  expect(typeof manifest.global).toBe('string');
  expect(manifest.generation).toBeDefined();
  expect(manifest.generation.id).toMatch(/^gen-/);
  expect(manifest.generation.dir).toBe(`server/${kind}/.pbssr-generations/${manifest.generation.id}`);
  expect(manifest.generation.entry.startsWith(`${manifest.generation.dir}/`)).toBe(true);
  expect(fs.existsSync(path.join(distDir, manifest.generation.entry))).toBe(true);
  expect(manifest.generation.entry.endsWith(path.basename(manifest.entry))).toBe(true);
  if (kind === 'ssr') {
    expect(manifest.generation.template).toBe(`${manifest.generation.dir}/index.html`);
    expect(fs.existsSync(path.join(distDir, manifest.generation.template))).toBe(true);
  } else {
    expect(manifest.generation.template).toBeUndefined();
  }
  expect(fs.existsSync(path.join(distDir, manifest.entry))).toBe(true);
  return manifest;
}

function combos(): Array<{ name: string; ssr: boolean; email: boolean; library: boolean }> {
  return [
    { name: 'ssr', ssr: true, email: false, library: false },
    { name: 'email', ssr: false, email: true, library: false },
    { name: 'library', ssr: false, email: false, library: true },
    { name: 'ssr+email', ssr: true, email: true, library: false },
    { name: 'ssr+library', ssr: true, email: false, library: true },
    { name: 'email+library', ssr: false, email: true, library: true },
    { name: 'ssr+email+library', ssr: true, email: true, library: true },
  ];
}

describe('unified explicit target plugin', () => {
  it('rejects clientDir overlap during build configuration', async () => {
    const root = makeTempDir();
    writeProject(root);
    await expect(
      build({
        configFile: false,
        root,
        logLevel: 'silent',
        plugins: [pbssr({ enableInTest: true, ssr: { outFile: 'client/entry-server.cjs' } })],
      }),
    ).rejects.toThrow(/must not be emitted inside clientDir/);
    expect(fs.existsSync(path.join(root, 'dist/client/entry-server.cjs'))).toBe(false);
  }, 60_000);

  it('defaults to ssr only for no arguments/empty options and rejects zero enabled targets', async () => {
    for (const makeOptions of [() => undefined, () => ({})] as const) {
      const root = makeTempDir();
      writeProject(root);
      await build({
        configFile: false,
        root,
        logLevel: 'silent',
        plugins: [pbssr({ ...(makeOptions() ?? {}), enableInTest: true } as PbSsrPluginOptions)],
      });
      const dist = path.join(root, 'dist');
      expectTargetManifest(dist, 'ssr', {
        clientDir: 'client',
        entry: 'server/ssr/entry-server.cjs',
        global: '__PB_SSR__',
        template: 'client/index.html',
      });
      expect(fs.existsSync(path.join(dist, 'server/email'))).toBe(false);
      expect(fs.existsSync(path.join(dist, 'server/library'))).toBe(false);
    }
    expect(() => pbssr({ ssr: false })).toThrow(/at least one build target/);
    expect(() => pbssr({ ssr: false, email: false, library: false })).toThrow(/at least one build target/);
    expect(() => pbssr({ ssr: { globalName: '__DUP__' }, library: { globalName: '__DUP__' } })).toThrow(/duplicate globalName/);
    expect(() => pbssr({ ssr: { outFile: '../escape.cjs' } })).toThrow(/traversal|\"\.\.\" segments/);
    expect(() => pbssr({ ssr: { outFile: 'server/custom/entry.cjs' }, email: { outFile: 'server/custom/entry.cjs' } })).toThrow(/collision/);
    expect(() => pbssr({ ssr: { outFile: 'server/custom/a.cjs' }, email: { outFile: 'server/custom/b.cjs' } })).toThrow(/generation directory collision/);
  });

  it.each(combos())('builds $name with independent per-target manifests and layouts', async ({ ssr, email, library }) => {
    const root = makeTempDir();
    writeProject(root, {
      index: ssr,
      entryServer: ssr,
      entryEmail: email,
      entryLibrary: library,
    });
    const options: PbSsrPluginOptions = { enableInTest: true };
    if (ssr) options.ssr = true;
    if (email) options.email = true;
    if (library) options.library = true;
    await build({
      configFile: false,
      root,
      logLevel: 'silent',
      plugins: [pbssr(options)],
    });
    const dist = path.join(root, 'dist');
    if (ssr) {
      expectTargetManifest(dist, 'ssr', {
        clientDir: 'client',
        entry: 'server/ssr/entry-server.cjs',
        global: '__PB_SSR__',
        template: 'client/index.html',
      });
    } else {
      expect(fs.existsSync(path.join(dist, 'client'))).toBe(false);
      expect(fs.existsSync(path.join(dist, 'server/ssr'))).toBe(false);
    }
    if (email) {
      expectTargetManifest(dist, 'email', {
        entry: 'server/email/entry-email.cjs',
        global: '__PB_EMAIL__',
      });
    } else {
      expect(fs.existsSync(path.join(dist, 'server/email'))).toBe(false);
    }
    if (library) {
      expectTargetManifest(dist, 'library', {
        entry: 'server/library/entry-library.cjs',
        global: '__PB_LIBRARY__',
      });
    } else {
      expect(fs.existsSync(path.join(dist, 'server/library'))).toBe(false);
    }
  }, 120_000);

  it('disables omitted targets even when index.html and server entries exist', async () => {
    const root = makeTempDir();
    writeProject(root, { index: true, entryServer: true, entryEmail: true, entryLibrary: true });
    await build({
      configFile: false,
      root,
      logLevel: 'silent',
      plugins: [pbssr({ enableInTest: true, email: true })],
    });
    const dist = path.join(root, 'dist');
    expectTargetManifest(dist, 'email', { entry: 'server/email/entry-email.cjs', global: '__PB_EMAIL__' });
    expect(fs.existsSync(path.join(dist, 'client'))).toBe(false);
    expect(fs.existsSync(path.join(dist, 'server/ssr'))).toBe(false);
    expect(fs.existsSync(path.join(dist, 'server/library'))).toBe(false);
  }, 60_000);

  it('replaces authority-bearing requires/clientStubs/nativeModules instead of merging defaults', async () => {
    const root = makeTempDir();
    writeProject(root, { index: true, entryServer: true, entryLibrary: true });
    fs.writeFileSync(
      path.join(root, 'src/entry-server.ts'),
      `import { value } from 'my-stub'; export default () => new Response(value);\n`,
    );
    fs.writeFileSync(
      path.join(root, 'src/entry-library.ts'),
      `import { value } from 'my-stub'; export function read() { return value; }\n`,
    );
    await build({
      configFile: false,
      root,
      logLevel: 'silent',
      plugins: [
        pbssr({
          enableInTest: true,
          defaults: { requires: ['web.url'], sourcemap: false },
          ssr: {
            requires: ['web.fetch'],
            clientStubs: { 'my-stub': 'export const value = "target-stub"; export default {};' },
          },
          library: {
            requires: ['web.encoding'],
            clientStubs: { 'my-stub': 'export const value = "target-stub"; export default {};' },
          },
        }),
      ],
    });
    const dist = path.join(root, 'dist');
    expectTargetManifest(dist, 'ssr', { requires: ['web.fetch'], entry: 'server/ssr/entry-server.cjs' });
    expectTargetManifest(dist, 'library', { requires: ['web.encoding'], entry: 'server/library/entry-library.cjs' });
    expect(readManifest(dist, 'ssr').generation.map).toBeUndefined();
    expect(readManifest(dist, 'library').generation.map).toBeUndefined();
  }, 120_000);

  it('rejects .server.* imports transitively and via dynamic imports in browser code with import chains', async () => {
    const root = makeTempDir();
    writeProject(root, { index: true, entryServer: true });
    fs.writeFileSync(path.join(root, 'src/secret.server.ts'), 'export const secret = "server";\n');
    fs.writeFileSync(path.join(root, 'src/feature.ts'), 'import { secret } from "./secret.server";\nexport const feature = () => secret;\n');
    fs.writeFileSync(path.join(root, 'src/entry-client.ts'), 'import { feature } from "./feature";\nconsole.log(feature());\n');
    fs.writeFileSync(
      path.join(root, 'index.html'),
      '<div id="root"></div><script type="module" src="/src/entry-client.ts"></script>',
    );
    await expect(
      build({
        configFile: false,
        root,
        logLevel: 'silent',
        plugins: [pbssr({ enableInTest: true })],
      }),
    ).rejects.toThrow(/import boundary violation.*\.server\.\*.*Import chain:.*entry-client\.ts.*feature\.ts.*secret\.server\.ts/);

    const dynamicRoot = makeTempDir();
    writeProject(dynamicRoot, { index: true, entryServer: true });
    fs.writeFileSync(path.join(dynamicRoot, 'src/secret.server.ts'), 'export const secret = "server";\n');
    fs.writeFileSync(path.join(dynamicRoot, 'src/feature.ts'), 'export const load = () => import("./secret.server.ts");\n');
    fs.writeFileSync(path.join(dynamicRoot, 'src/entry-client.ts'), 'import { load } from "./feature";\nvoid load();\n');
    fs.writeFileSync(
      path.join(dynamicRoot, 'index.html'),
      '<div id="root"></div><script type="module" src="/src/entry-client.ts"></script>',
    );
    await expect(
      build({
        configFile: false,
        root: dynamicRoot,
        logLevel: 'silent',
        plugins: [pbssr({ enableInTest: true })],
      }),
    ).rejects.toThrow(/import boundary violation.*\.server\.\*.*Import chain:.*entry-client\.ts.*feature\.ts.*secret\.server\.ts/);
  }, 120_000);

  it('rejects .client.* imports in ssr, email, and library graphs including dynamic imports', async () => {
    const cases: Array<{ name: string; options: PbSsrPluginOptions; entry: string }> = [
      { name: 'ssr', options: { enableInTest: true, ssr: true }, entry: 'src/entry-server.ts' },
      { name: 'email', options: { enableInTest: true, email: true }, entry: 'src/entry-email.ts' },
      { name: 'library', options: { enableInTest: true, library: true }, entry: 'src/entry-library.ts' },
    ];
    for (const tc of cases) {
      const root = makeTempDir();
      writeProject(root, { index: tc.name === 'ssr', entryServer: tc.name === 'ssr', entryEmail: tc.name === 'email', entryLibrary: tc.name === 'library' });
      fs.writeFileSync(path.join(root, 'src/browser.client.ts'), 'export const browser = () => window.location.href;\n');
      fs.writeFileSync(path.join(root, 'src/feature.ts'), 'export const load = () => import("./browser.client.ts");\nexport const value = 1;\n');
      fs.writeFileSync(
        path.join(root, tc.entry),
        tc.name === 'ssr'
          ? 'import { load } from "./feature";\nexport default () => { void load(); return new Response("ok"); };\n'
          : tc.name === 'email'
            ? 'import { load } from "./feature";\nvoid load();\nexport default { render() { return { html: "ok", text: "ok" }; }, list() { return []; } };\n'
            : 'import { load } from "./feature";\nexport function add(a: number, b: number) { void load(); return a + b; }\n',
      );
      await expect(
        build({
          configFile: false,
          root,
          logLevel: 'silent',
          plugins: [pbssr(tc.options)],
        }),
        tc.name,
      ).rejects.toThrow(/import boundary violation.*\.client\.\*.*Import chain:.*feature\.ts.*browser\.client\.ts/);
    }
  }, 120_000);

  it('reports transitive import chains for Node.js built-ins and undeclared app:* imports', async () => {
    const nodeRoot = makeTempDir();
    writeProject(nodeRoot, { index: true, entryServer: true });
    fs.writeFileSync(
      path.join(nodeRoot, 'src/feature.ts'),
      'import fs from "node:fs";\nexport const value = String(typeof fs);\n',
    );
    fs.writeFileSync(
      path.join(nodeRoot, 'src/entry-server.ts'),
      'import { value } from "./feature";\nexport default () => new Response(value);\n',
    );
    await expect(
      build({
        configFile: false,
        root: nodeRoot,
        logLevel: 'silent',
        plugins: [pbssr({ enableInTest: true })],
      }),
    ).rejects.toThrow(
      /Goja SSR runtime does not include Node\.js built-in "node:fs"[\s\S]*Import chain: src\/entry-server\.ts -> src\/feature\.ts -> node:fs[\s\S]*Why:[\s\S]*Suggested fixes:/,
    );

    const nativeRoot = makeTempDir();
    writeProject(nativeRoot, { index: true, entryServer: true });
    fs.writeFileSync(
      path.join(nativeRoot, 'src/feature.ts'),
      'import { secret } from "app:secret";\nexport const value = String(secret);\n',
    );
    fs.writeFileSync(
      path.join(nativeRoot, 'src/entry-server.ts'),
      'import { value } from "./feature";\nexport default () => new Response(value);\n',
    );
    await expect(
      build({
        configFile: false,
        root: nativeRoot,
        logLevel: 'silent',
        plugins: [pbssr({ enableInTest: true })],
      }),
    ).rejects.toThrow(
      /undeclared native import "app:secret"[\s\S]*Import chain: src\/entry-server\.ts -> src\/feature\.ts -> app:secret[\s\S]*Why:[\s\S]*Suggested fixes:[\s\S]*ssr\.nativeModules/,
    );
  }, 120_000);

  it('can opt out of the .server/.client guard with enforceBoundaries: false', async () => {
    const root = makeTempDir();
    writeProject(root, { index: true, entryServer: true });
    fs.writeFileSync(path.join(root, 'src/secret.server.ts'), 'export const secret = "allowed-when-opt-out";\n');
    fs.writeFileSync(path.join(root, 'src/entry-client.ts'), 'import { secret } from "./secret.server";\nconsole.log(secret);\n');
    fs.writeFileSync(
      path.join(root, 'index.html'),
      '<div id="root"></div><script type="module" src="/src/entry-client.ts"></script>',
    );
    await build({
      configFile: false,
      root,
      logLevel: 'silent',
      plugins: [pbssr({ enableInTest: true, ssr: { enforceBoundaries: false } })],
    });
    expect(fs.existsSync(path.join(root, 'dist/server/ssr/entry-server.cjs'))).toBe(true);
  }, 60_000);
});

describe('generation ABI, failure isolation and rollout retention', () => {
  it('keeps last-good generations, cleans staging, and fails the build when a secondary target fails', async () => {
    const root = makeTempDir();
    writeProject(root, { index: true, entryServer: true, entryEmail: true, entryLibrary: true });
    const options: PbSsrPluginOptions = { enableInTest: true, ssr: true, email: true, library: true };
    await build({ configFile: false, root, logLevel: 'silent', plugins: [pbssr(options)] });
    const dist = path.join(root, 'dist');
    const ssrManifestBefore = fs.readFileSync(path.join(dist, 'server/ssr/pbssr-manifest.json'), 'utf8');
    const emailManifestBefore = fs.readFileSync(path.join(dist, 'server/email/pbssr-manifest.json'), 'utf8');
    const ssrGenBefore = readManifest(dist, 'ssr').generation.id;
    const emailGenBefore = readManifest(dist, 'email').generation.id;
    const libraryGenBefore = readManifest(dist, 'library').generation.id;

    fs.writeFileSync(
      path.join(root, 'src/entry-library.ts'),
      'import fs from "node:fs";\nexport function add(a: number, b: number) { return a + b + String(typeof fs).length; }\n',
    );
    await expect(
      build({ configFile: false, root, logLevel: 'silent', plugins: [pbssr(options)] }),
    ).rejects.toThrow(/Goja SSR runtime does not include Node\.js built-in "node:fs"/);

    expect(fs.readFileSync(path.join(dist, 'server/ssr/pbssr-manifest.json'), 'utf8')).toBe(ssrManifestBefore);
    expect(fs.readFileSync(path.join(dist, 'server/email/pbssr-manifest.json'), 'utf8')).toBe(emailManifestBefore);
    expect(readManifest(dist, 'ssr').generation.id).toBe(ssrGenBefore);
    expect(readManifest(dist, 'email').generation.id).toBe(emailGenBefore);
    expect(readManifest(dist, 'library').generation.id).toBe(libraryGenBefore);
    expect(fs.existsSync(path.join(dist, 'server/ssr/.pbssr-generations', ssrGenBefore))).toBe(true);
    expect(fs.existsSync(path.join(dist, 'server/email/.pbssr-generations', emailGenBefore))).toBe(true);
    expect(fs.existsSync(path.join(dist, 'server/library/.pbssr-generations', libraryGenBefore))).toBe(true);
    for (const kind of ['ssr', 'email', 'library']) {
      const gensDir = path.join(dist, 'server', kind, '.pbssr-generations');
      expect(fs.readdirSync(gensDir).some((name) => name.startsWith('.stage-') || name.endsWith('.tmp') || name.endsWith('.bak'))).toBe(false);
    }

    // A failed client build also preserves the last-good server generations.
    fs.writeFileSync(path.join(root, 'src/entry-library.ts'), 'export function add(a: number, b: number) { return a + b; }\n');
    fs.writeFileSync(path.join(root, 'src/main.ts'), 'import "server-only";\nconsole.log("bad client");\n');
    await expect(
      build({ configFile: false, root, logLevel: 'silent', plugins: [pbssr(options)] }),
    ).rejects.toThrow(/cannot import server-only module "server-only"/);
    expect(fs.readFileSync(path.join(dist, 'server/ssr/pbssr-manifest.json'), 'utf8')).toBe(ssrManifestBefore);
    expect(fs.readFileSync(path.join(dist, 'server/email/pbssr-manifest.json'), 'utf8')).toBe(emailManifestBefore);
  }, 120_000);

  it('does not advance the SSR generation or manifest when only the email target is rebuilt', async () => {
    const root = makeTempDir();
    writeProject(root, { index: true, entryServer: true, entryEmail: true });
    const options: PbSsrPluginOptions = { enableInTest: true, ssr: true, email: true };
    await build({ configFile: false, root, logLevel: 'silent', plugins: [pbssr(options)] });
    const dist = path.join(root, 'dist');
    const ssrManifestBefore = fs.readFileSync(path.join(dist, 'server/ssr/pbssr-manifest.json'), 'utf8');
    const ssrGenBefore = readManifest(dist, 'ssr').generation.id;
    const emailGenBefore = readManifest(dist, 'email').generation.id;

    fs.writeFileSync(
      path.join(root, 'src/entry-email.ts'),
      'export default { render() { return { html: "<p>mail-v2</p>", text: "mail-v2" }; }, list() { return []; } };\n',
    );
    // Rebuilding the full co-hosted config must not churn an unchanged SSR target.
    await build({ configFile: false, root, logLevel: 'silent', plugins: [pbssr(options)] });
    expect(fs.readFileSync(path.join(dist, 'server/ssr/pbssr-manifest.json'), 'utf8')).toBe(ssrManifestBefore);
    expect(readManifest(dist, 'ssr').generation.id).toBe(ssrGenBefore);
    const emailGenAfterCoHosted = readManifest(dist, 'email').generation.id;
    expect(emailGenAfterCoHosted).not.toBe(emailGenBefore);

    // An email-only rebuild also leaves the SSR manifest and generation untouched.
    fs.writeFileSync(
      path.join(root, 'src/entry-email.ts'),
      'export default { render() { return { html: "<p>mail-v3</p>", text: "mail-v3" }; }, list() { return []; } };\n',
    );
    await build({
      configFile: false,
      root,
      logLevel: 'silent',
      plugins: [pbssr({ enableInTest: true, email: true })],
    });
    expect(fs.readFileSync(path.join(dist, 'server/ssr/pbssr-manifest.json'), 'utf8')).toBe(ssrManifestBefore);
    expect(readManifest(dist, 'email').generation.id).not.toBe(emailGenAfterCoHosted);
    expect(fs.existsSync(path.join(dist, 'server/ssr/.pbssr-generations', ssrGenBefore))).toBe(true);
  }, 120_000);

  it('retains old hashed client assets and old generation HTML across a deploy', async () => {
    const root = makeTempDir();
    writeProject(root, { index: true, entryServer: true });
    fs.writeFileSync(path.join(root, 'src/main.ts'), 'console.log("asset-v1");\n');
    await build({
      configFile: false,
      root,
      logLevel: 'silent',
      plugins: [pbssr({ enableInTest: true, ssr: true })],
    });
    const dist = path.join(root, 'dist');
    const manifest1 = readManifest(dist, 'ssr');
    const genDir1 = path.join(dist, manifest1.generation.dir);
    const template1 = fs.readFileSync(path.join(dist, manifest1.generation.template), 'utf8');
    const assetMatches1 = [...template1.matchAll(/(?:src|href)="(\/assets\/[^"]+)"/g)].map((m) => m[1]!);
    expect(assetMatches1.length).toBeGreaterThan(0);

    fs.writeFileSync(path.join(root, 'src/main.ts'), 'console.log("asset-v2-changed-content");\n');
    await build({
      configFile: false,
      root,
      logLevel: 'silent',
      plugins: [pbssr({ enableInTest: true, ssr: true })],
    });
    const manifest2 = readManifest(dist, 'ssr');
    expect(manifest2.generation.id).not.toBe(manifest1.generation.id);
    const template2 = fs.readFileSync(path.join(dist, manifest2.generation.template), 'utf8');
    const assetMatches2 = [...template2.matchAll(/(?:src|href)="(\/assets\/[^"]+)"/g)].map((m) => m[1]!);
    expect(assetMatches2.length).toBeGreaterThan(0);
    expect(assetMatches2.some((asset) => !assetMatches1.includes(asset))).toBe(true);

    // Old generation directory/HTML remains immutable and its referenced hashed
    // assets are still served by the new deploy's client directory.
    expect(fs.existsSync(genDir1)).toBe(true);
    expect(fs.readFileSync(path.join(dist, manifest1.generation.template), 'utf8')).toBe(template1);
    for (const asset of [...assetMatches1, ...assetMatches2]) {
      expect(fs.existsSync(path.join(dist, 'client', asset.replace(/^\//, '')))).toBe(true);
    }
  }, 120_000);

  it('prunes stale staging directories and removes fresh failed staging directories', async () => {
    const root = makeTempDir();
    writeProject(root, { index: true, entryServer: true, entryLibrary: true });
    const generationsRoot = path.join(root, 'dist/server/ssr/.pbssr-generations');
    fs.mkdirSync(generationsRoot, { recursive: true });
    const stale = path.join(generationsRoot, '.stage-stale-interrupted');
    fs.mkdirSync(stale, { recursive: true });
    const old = new Date(Date.now() - 48 * 60 * 60 * 1000);
    fs.utimesSync(stale, old, old);

    await build({
      configFile: false,
      root,
      logLevel: 'silent',
      plugins: [pbssr({ enableInTest: true, ssr: true, library: true })],
    });
    expect(fs.existsSync(stale)).toBe(false);
    expect(readManifest(path.join(root, 'dist'), 'ssr').generation).toBeDefined();

    fs.writeFileSync(path.join(root, 'src/entry-library.ts'), 'import "./missing-broken-import";\nexport const x = 1;\n');
    await expect(
      build({
        configFile: false,
        root,
        logLevel: 'silent',
        plugins: [pbssr({ enableInTest: true, ssr: true, library: true })],
      }),
    ).rejects.toThrow();
    for (const kind of ['ssr', 'library']) {
      const genDir = path.join(root, 'dist/server', kind, '.pbssr-generations');
      const entries = fs.readdirSync(genDir);
      expect(entries.some((name) => name.startsWith('.stage-'))).toBe(false);
    }
  }, 120_000);
});

// Keep noUnusedLocals-compatible type import usage for plugin typing edge cases.
export type _TargetPlugin = Plugin;
