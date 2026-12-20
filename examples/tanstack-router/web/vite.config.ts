import { createRequire } from 'node:module';
import { defineConfig } from 'vite';
import react from '@vitejs/plugin-react';
import { pbssr } from '@nedpals/pbssr/vite';

const require = createRequire(import.meta.url);
const fromReadableStream = createRequire(require.resolve('readable-stream'));

export default defineConfig({
  // Goja needs readable-stream's async generators lowered by the bundler.
  plugins: [react(), pbssr({ ssr: { target: 'es2017' } })],
  resolve: {
    alias: [
      { find: /^node:stream$/, replacement: 'readable-stream' },
      // Resolve readable-stream's npm dependencies instead of the Node built-ins.
      { find: /^buffer$/, replacement: fromReadableStream.resolve('buffer/') },
      { find: /^events$/, replacement: fromReadableStream.resolve('events/') },
    ],
  },
  server: { proxy: { '/api': 'http://127.0.0.1:8080' } },
});
