import { build } from 'esbuild';
import { mkdirSync, writeFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';
import path from 'node:path';
import { build as viteBuild } from 'vite';
import { svelte } from '@sveltejs/vite-plugin-svelte';
import solid from 'vite-plugin-solid';

mkdirSync(new URL('./dist', import.meta.url), { recursive: true });

const fixtureRoot = fileURLToPath(new URL('.', import.meta.url));
const manifestFor = (clientDir, entry, template) => JSON.stringify({
  version: 2,
  kind: 'ssr',
  clientDir,
  entry,
  global: '__PB_SSR__',
  template,
}, null, 2) + '\n';

const svelteGojaServerPlugin = {
  name: 'pbssr-svelte-goja-server',
  enforce: 'pre',
  transform(code, id) {
    if (!id.includes('/node_modules/svelte/src/internal/server/') || !code.includes('import(')) return null;
    return {
      code: code
        .replace(
          /import\(\s*['"]node:async_hooks['"]\s*\)/g,
          'Promise.resolve({ AsyncLocalStorage: globalThis.AsyncLocalStorage })',
        )
        .replace(
          /const obfuscated_import = \(module_name\) => import\(\/\* @vite-ignore \*\/ module_name\);/,
          'const obfuscated_import = (module_name) => Promise.resolve({ webcrypto: globalThis.crypto });',
        ),
      map: null,
    };
  },
};

async function buildSvelteFixture() {
  const root = path.join(fixtureRoot, 'src/svelte');
  await viteBuild({
    configFile: false,
    root,
    mode: 'production',
    logLevel: 'warn',
    plugins: [svelte({ compilerOptions: { experimental: { async: true } } })],
    build: {
      outDir: path.join(fixtureRoot, 'dist/svelte/client'),
      emptyOutDir: true,
      copyPublicDir: false,
      target: 'es2020',
      minify: false,
    },
  });
  await viteBuild({
    configFile: false,
    root,
    mode: 'production',
    logLevel: 'warn',
    plugins: [svelteGojaServerPlugin, svelte({ compilerOptions: { experimental: { async: true } } })],
    build: {
      ssr: path.join(root, 'entry-server.ts'),
      outDir: path.join(fixtureRoot, 'dist/svelte/server/ssr'),
      emptyOutDir: true,
      copyPublicDir: false,
      target: 'es2020',
      minify: false,
      sourcemap: false,
      rollupOptions: {
        output: {
          format: 'iife',
          name: '__PB_SSR__',
          inlineDynamicImports: true,
          entryFileNames: 'entry-server.cjs',
          footer: "if (typeof globalThis !== 'undefined' && typeof __PB_SSR__ !== 'undefined') { globalThis.__PB_SSR__ = __PB_SSR__; }",
        },
      },
    },
    ssr: {
      noExternal: true,
      target: 'node',
      resolve: { conditions: ['node', 'import', 'default'] },
    },
  });
  mkdirSync(path.join(fixtureRoot, 'dist/svelte/server/ssr'), { recursive: true });
  writeFileSync(
    path.join(fixtureRoot, 'dist/svelte/server/ssr/pbssr-manifest.json'),
    manifestFor('client', 'server/ssr/entry-server.cjs', 'client/index.html'),
  );
}

async function buildSolidFixture() {
  const root = path.join(fixtureRoot, 'src/solid');
  await viteBuild({
    configFile: false,
    root,
    mode: 'production',
    logLevel: 'warn',
    plugins: [solid({ ssr: true })],
    build: {
      outDir: path.join(fixtureRoot, 'dist/solid/client'),
      emptyOutDir: true,
      copyPublicDir: false,
      target: 'es2020',
      minify: false,
    },
  });
  await viteBuild({
    configFile: false,
    root,
    mode: 'production',
    logLevel: 'warn',
    plugins: [solid({ ssr: true })],
    build: {
      ssr: path.join(root, 'entry-server.tsx'),
      outDir: path.join(fixtureRoot, 'dist/solid/server/ssr'),
      emptyOutDir: true,
      copyPublicDir: false,
      target: 'es2020',
      minify: false,
      sourcemap: false,
      rollupOptions: {
        output: {
          format: 'iife',
          name: '__PB_SSR__',
          inlineDynamicImports: true,
          entryFileNames: 'entry-server.cjs',
          footer: "if (typeof globalThis !== 'undefined' && typeof __PB_SSR__ !== 'undefined') { globalThis.__PB_SSR__ = __PB_SSR__; }",
        },
      },
    },
    ssr: {
      noExternal: true,
      target: 'node',
      resolve: { conditions: ['node', 'import', 'default'] },
    },
  });
  mkdirSync(path.join(fixtureRoot, 'dist/solid/server/ssr'), { recursive: true });
  writeFileSync(
    path.join(fixtureRoot, 'dist/solid/server/ssr/pbssr-manifest.json'),
    manifestFor('client', 'server/ssr/entry-server.cjs', 'client/index.html'),
  );
}

const nodeStreamStubPath = fileURLToPath(new URL('../../js/node-stream-stub.ts', import.meta.url));
const nodeStreamStubPlugin = {
  name: 'pbssr-node-stream-stub',
  setup(buildApi) {
    buildApi.onResolve({ filter: /^(?:node:)?stream$/ }, () => ({
      path: nodeStreamStubPath,
    }));
  },
};

const sharedConfig = {
  bundle: true,
  format: 'iife',
  globalName: '__PB_SSR__',
  target: 'es2020',
  platform: 'browser',
  nodePaths: [path.join(fixtureRoot, 'node_modules')],
  conditions: ['worker', 'browser', 'module', 'import', 'default'],
  define: {
    'process.env.NODE_ENV': '"production"',
    __VUE_OPTIONS_API__: 'true',
    __VUE_PROD_DEVTOOLS__: 'false',
    __VUE_PROD_HYDRATION_MISMATCH_DETAILS__: 'false',
  },
  footer: {
    js: "if (typeof globalThis !== 'undefined' && typeof __PB_SSR__ !== 'undefined') { globalThis.__PB_SSR__ = __PB_SSR__; }",
  },
  logLevel: 'info',
};

const entries = [
  { entryPoints: ['src/vue-app.ts'], outfile: 'dist/vue-app.cjs' },
  {
    entryPoints: ['src/react-string.tsx'],
    outfile: 'dist/react-string.cjs',
    jsx: 'automatic',
  },
  {
    entryPoints: ['src/react-stream.tsx'],
    outfile: 'dist/react-stream.cjs',
    jsx: 'automatic',
  },
  {
    entryPoints: ['src/react-prod.tsx'],
    outfile: 'dist/react-prod.cjs',
    jsx: 'automatic',
  },
  {
    entryPoints: ['src/preact-app.tsx'],
    outfile: 'dist/preact-app.cjs',
    jsx: 'automatic',
    jsxImportSource: 'preact',
  },
  {
    entryPoints: ['src/web-platform.ts'],
    outfile: 'dist/web-platform.cjs',
  },
  {
    entryPoints: ['src/react-document-modes.tsx'],
    outfile: 'dist/react-document-modes.cjs',
    jsx: 'automatic',
    plugins: [nodeStreamStubPlugin],
  },
  {
    entryPoints: ['src/items-1000.tsx'],
    outfile: 'dist/items-1000.cjs',
    jsx: 'automatic',
  },
  {
    entryPoints: ['src/items-1000-app.tsx'],
    outfile: 'dist/items-1000-app.cjs',
    jsx: 'automatic',
  },
  {
    entryPoints: ['src/items-1000-preact.tsx'],
    outfile: 'dist/items-1000-preact.cjs',
    jsx: 'automatic',
    jsxImportSource: 'preact',
  },
  {
    entryPoints: ['src/items-1000-plain.ts'],
    outfile: 'dist/items-1000-plain.cjs',
  },
  {
    entryPoints: ['src/items-1000-stream.tsx'],
    outfile: 'dist/items-1000-stream.cjs',
    jsx: 'automatic',
  },
];

await Promise.all(
  entries.map((entry) =>
    build({
      ...sharedConfig,
      ...entry,
    })
  )
);

await Promise.all([buildSvelteFixture(), buildSolidFixture()]);
