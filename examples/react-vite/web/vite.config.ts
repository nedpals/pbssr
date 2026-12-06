import { defineConfig, type Plugin } from 'vite';
import react from '@vitejs/plugin-react';
import { pbssr } from 'pbssr/vite';

// Rollup's CJS plugin cannot statically detect named exports on react-dom/server.edge.js
// because it uses conditional require() assignments. Re-exporting via default import
// lets pbssr/react-server import { renderToReadableStream, renderToString } cleanly.
function reactDomServerEdgePlugin(): Plugin {
  const virtualId = '\0virtual:react-dom-server-edge';
  return {
    name: 'react-dom-server-edge-esm',
    enforce: 'pre',
    resolveId(id, _importer, opts) {
      if (opts?.ssr && id === 'react-dom/server') {
        return virtualId;
      }
      return null;
    },
    load(id) {
      if (id === virtualId) {
        return [
          "import * as server from 'react-dom/server.edge';",
          'export const version = server.version;',
          'export const renderToString = server.renderToString;',
          'export const renderToStaticMarkup = server.renderToStaticMarkup;',
          'export const renderToReadableStream = server.renderToReadableStream;',
          'export default server;',
        ].join('\n');
      }
      return null;
    },
  };
}

export default defineConfig({
  plugins: [
    react(),
    reactDomServerEdgePlugin(),
    pbssr({
      conditions: ['workerd', 'worker', 'browser', 'module', 'import', 'default'],
      excludePlugins: [/^pb-ssr$/, /^vite-plugin-pwa/, 'commonjs'],
    }),
  ],
  server: {
    proxy: {
      '/api': 'http://127.0.0.1:8080',
    },
  },
});
