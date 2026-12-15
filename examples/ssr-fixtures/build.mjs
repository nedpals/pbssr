import { build } from 'esbuild';
import { mkdirSync } from 'node:fs';
import { fileURLToPath } from 'node:url';

mkdirSync(new URL('./dist', import.meta.url), { recursive: true });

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
