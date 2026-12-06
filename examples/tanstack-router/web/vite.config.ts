import { defineConfig } from 'vite';
import react from '@vitejs/plugin-react';
import { tanstackPbssr } from 'pbssr/tanstack-vite';

export default defineConfig({
  plugins: [
    react(),
    tanstackPbssr(),
  ],
  server: { proxy: { '/api': 'http://127.0.0.1:8080' } },
});
