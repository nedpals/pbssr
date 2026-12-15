import { fileURLToPath } from 'node:url';

export default {
  resolve: {
    alias: [
      // The runner has its own Vite host. Exercise the root project's Vite in tests.
      { find: /^vite$/, replacement: fileURLToPath(import.meta.resolve('vite')) },
    ],
  },
};
