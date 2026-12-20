import { defineConfig } from 'vite';
import react from '@vitejs/plugin-react';
import { pbssr } from '@nedpals/pbssr/vite';

export default defineConfig({
  plugins: [
    react(),
    pbssr({
      dev: {
        mode: process.env.PBSSR_DEV_MODE === 'native' ? 'native' : 'node',
      },
    }),
  ],
  server: {
    proxy: {
      '/api': process.env.PBSSR_DEV_API_TARGET ?? 'http://127.0.0.1:8090',
    },
  },
});
