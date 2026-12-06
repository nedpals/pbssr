import { defineConfig } from 'vite';
import react from '@vitejs/plugin-react';
import { pbssr } from 'pbssr/vite';

export default defineConfig({
  plugins: [
    react(),
    pbssr({
      // TanStack's server barrel imports an unused Node streaming fallback.
      clientStubs: {
        'node:stream': 'export const Readable = {}; export const PassThrough = {};',
      },
    }),
  ],
  server: { proxy: { '/api': 'http://127.0.0.1:8080' } },
});
