import { defineConfig } from 'vite';
import react from '@vitejs/plugin-react';
import { pbssr } from 'pbssr/vite';

export default defineConfig({
  plugins: [
    react(),
    pbssr({
      clientStubs: {
        'node:stream': 'export class Readable {}; export class PassThrough {}; export default { Readable, PassThrough };',
      },
    }),
  ],
  server: { proxy: { '/api': 'http://127.0.0.1:8080' } },
});
