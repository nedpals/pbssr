import { execFileSync } from 'node:child_process';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { build, loadConfigFromFile } from 'vite';

export async function checkNodeStream(exampleDir, tempDir) {
  const configFile = path.join(exampleDir, 'web/vite.config.ts');
  const config = await loadConfigFromFile({ command: 'build', mode: 'production' }, configFile);
  const outDir = path.join(tempDir, 'node-stream', 'server');
  await build({
    configFile: false,
    logLevel: 'error',
    resolve: { alias: config.config.resolve.alias },
    ssr: { target: 'webworker', noExternal: true },
    build: {
      target: 'es2017',
      outDir,
      lib: {
        entry: fileURLToPath(new URL('./node-stream.mjs', import.meta.url)),
        name: '__PB_SSR__',
        formats: ['iife'],
        fileName: () => 'smoke.js',
      },
    },
  });
  execFileSync('go', ['run', '../../cmd/pbssr-check', '-bundle', path.join(outDir, 'smoke.js')], {
    cwd: exampleDir,
    stdio: 'inherit',
  });
}
