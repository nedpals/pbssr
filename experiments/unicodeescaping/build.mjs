import { fileURLToPath } from 'node:url';
import path from 'node:path';
import { build } from 'vite';

const root = path.dirname(fileURLToPath(import.meta.url));
const entry = path.join(root, 'src/entry.ts');
const outDir = path.join(root, 'testdata');

await build({
  configFile: false,
  root,
  logLevel: 'warn',
  build: {
    lib: {
      entry,
      name: '__PB_SSR__',
      formats: ['iife'],
      fileName: () => 'controlled.cjs',
    },
    outDir,
    emptyOutDir: false,
    minify: false,
    target: 'es2020',
    sourcemap: false,
    rollupOptions: {
      output: {
        exports: 'named',
        footer:
          "if (typeof globalThis !== 'undefined' && typeof __PB_SSR__ !== 'undefined') { globalThis.__PB_SSR__ = __PB_SSR__; }",
      },
    },
  },
});
