// Explicit bundler bridge compiling TypeScript ESM (`import { get, has } from "app:kv"`)
// into a self-contained ES2020 IIFE bundle that resolves named native imports through
// pbssr/nodejs's per-runtime CommonJS `require()` registry.
//
// Usage (from pbssr/examples/extensions/js with esbuild installed):
//   node bundle-bridge.mjs

import { createRequire } from 'node:module';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const dir = path.dirname(fileURLToPath(import.meta.url));
const requireFromHere = createRequire(import.meta.url);

function loadEsbuild() {
  try {
    return requireFromHere('esbuild');
  } catch {
    // Allow running inside this repository using the sibling ssr-fixtures esbuild install.
    return requireFromHere(path.resolve(dir, '../../ssr-fixtures/node_modules/esbuild'));
  }
}

const { build } = loadEsbuild();

/**
 * Explicit bridge plugin: rewrites each allowlisted native specifier to a
 * virtual module that calls Goja's per-runtime CommonJS `require(id)` and
 * fails clearly if `require()` or the named capability is missing.
 */
function nativeImportBridgePlugin(nativeModules) {
  const allowed = new Map(Object.entries(nativeModules));
  return {
    name: 'pbssr-native-import-bridge',
    setup(buildApi) {
      buildApi.onResolve({ filter: /^app:/ }, (args) => {
        if (!allowed.has(args.path)) {
          return {
            errors: [
              {
                text: `pbssr: undeclared native import "${args.path}" (add it to nativeModules bridge config and register it in nodejs.Options.NativeModules)`,
              },
            ],
          };
        }
        return { path: args.path, namespace: 'pbssr-native' };
      });

      buildApi.onLoad({ filter: /.*/, namespace: 'pbssr-native' }, (args) => {
        const exportNames = allowed.get(args.path) ?? [];
        const idLiteral = JSON.stringify(args.path);
        const exportLines = exportNames
          .map(
            (name) =>
              `export const ${name} = __mod[${JSON.stringify(name)}];\n` +
              `if (typeof ${name} === 'undefined') {\n` +
              `  throw new Error('pbssr: native module ' + ${idLiteral} + ' is missing required export ${name}');\n` +
              `}`,
          )
          .join('\n');

        const contents = `
const __hostRequire = typeof globalThis !== 'undefined' ? globalThis.require : undefined;
if (typeof __hostRequire !== 'function') {
  throw new Error('pbssr: native module ' + ${idLiteral} + ' requires pbssr/nodejs with require() enabled');
}
let __mod;
try {
  __mod = __hostRequire(${idLiteral});
} catch (err) {
  const detail = err && typeof err.message === 'string' ? err.message : String(err);
  throw new Error('pbssr: native module ' + ${idLiteral} + ' is not registered on this runtime: ' + detail);
}
if (!__mod || typeof __mod !== 'object') {
  throw new Error('pbssr: native module ' + ${idLiteral} + ' returned an invalid exports object');
}
${exportLines}
export default __mod;
`;
        return { contents, loader: 'js' };
      });
    },
  };
}

await build({
  entryPoints: [path.join(dir, 'entry.ts')],
  outfile: path.join(dir, 'entry.cjs'),
  bundle: true,
  format: 'iife',
  globalName: '__PB_SSR__',
  target: 'es2020',
  platform: 'browser',
  plugins: [
    nativeImportBridgePlugin({
      'app:kv': ['get', 'has'],
    }),
  ],
  footer: {
    js: "if (typeof globalThis !== 'undefined' && typeof __PB_SSR__ !== 'undefined') { globalThis.__PB_SSR__ = __PB_SSR__; }",
  },
  logLevel: 'info',
});
