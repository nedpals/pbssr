import { build } from 'esbuild';
import { mkdirSync } from 'node:fs';

mkdirSync(new URL('./dist', import.meta.url), { recursive: true });

const sharedConfig = {
  bundle: true,
  format: 'iife',
  globalName: '__PB_SSR__',
  target: 'es2020',
  platform: 'browser',
  conditions: ['worker', 'browser', 'module', 'import', 'default'],
  define: {
    'process.env.NODE_ENV': '"production"',
  },
  footer: {
    js: "if (typeof globalThis !== 'undefined' && typeof __PB_SSR__ !== 'undefined') { globalThis.__PB_SSR__ = __PB_SSR__; }",
  },
  logLevel: 'info',
};

const entries = [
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
];

await Promise.all(
  entries.map((entry) =>
    build({
      ...sharedConfig,
      ...entry,
    })
  )
);
