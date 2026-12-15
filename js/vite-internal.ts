import fs from 'node:fs';
import { builtinModules } from 'node:module';
import path from 'node:path';
import * as vite from 'vite';
import type { BuildOptions, Plugin, PluginOption, ResolvedConfig } from 'vite';

export const DEFAULT_ENTRY_CANDIDATES = [
  'src/entry-server.tsx',
  'src/entry-server.ts',
  'src/entry-server.jsx',
  'src/entry-server.js',
] as const;

export const DEFAULT_EXCLUDE_PLUGINS: Array<string | RegExp> = [/^pb-ssr/, /^vite-plugin-pwa/];

export const DEFAULT_CONDITIONS = ['worker', 'browser', 'module', 'import', 'default'];

const STUB_PREFIX = '\0pb-ssr-stub:';
const INTERNAL_DEV_PREFIX = /^\/(?:api\/|_\/|@|src\/|node_modules\/|__vite|__emails(?:\/|$))/;
const CLIENT_FORBIDDEN_MODULES = new Set([
  'pbssr/server',
  'pbssr/react-server',
  'pbssr/vite',
  'pbssr/email',
  'server-only',
]);
const NODE_BUILTINS = new Set(
  builtinModules.flatMap((mod) => (mod.startsWith('node:') ? [mod, mod.slice(5)] : [mod, `node:${mod}`])),
);
const NODEJS_POLYFILL_MODULES = new Set(['buffer', 'util', 'url']);

export type DevFetchHandler = (
  request: Request,
  context: { template: string },
) => Response | Promise<Response>;

/**
 * Check whether `value` matches any string (exact or subpath prefix) or RegExp pattern.
 */
export function matchesPattern(value: string, patterns: Array<string | RegExp>): boolean {
  return patterns.some((pattern) =>
    typeof pattern === 'string'
      ? value === pattern || value.startsWith(`${pattern}/`)
      : pattern.test(value),
  );
}

function findCustomStub(specifier: string, clientStubs: Record<string, string>): string | undefined {
  if (Object.prototype.hasOwnProperty.call(clientStubs, specifier)) {
    return clientStubs[specifier];
  }
  for (const [key, source] of Object.entries(clientStubs)) {
    if (specifier.startsWith(`${key}/`)) {
      return source;
    }
  }
  return undefined;
}

/**
 * Create a resolveId guard plugin that enforces import boundaries:
 * - `client`: rejects server/build-only entrypoints in browser code.
 * - `ssr`: rejects unstubbed Node.js built-in modules in the Goja SSR bundle.
 */
export function createBoundaryGuardPlugin(mode: 'client' | 'ssr'): Plugin {
  return {
    name: `pb-ssr-boundary-guard-${mode}`,
    enforce: 'pre',
    resolveId(id, importer, opts) {
      if (id.startsWith('\0')) return null;
      const cleanId = id.split('?', 1)[0] ?? id;
      const fromSuffix = importer ? ` (imported from ${importer})` : '';

      if (mode === 'client') {
        if (opts?.ssr) return null;
        if (CLIENT_FORBIDDEN_MODULES.has(cleanId)) {
          throw new Error(
            `pb-ssr: cannot import server-only module "${cleanId}" in browser code${fromSuffix}. Move server logic to src/entry-server.* or a server-only module.`,
          );
        }
        return null;
      }

      if (cleanId.startsWith('node:') || NODE_BUILTINS.has(cleanId)) {
        const bareId = cleanId.startsWith('node:') ? cleanId.slice(5) : cleanId;
        const nodejsHint = NODEJS_POLYFILL_MODULES.has(bareId)
          ? `, or use "pbssr/nodejs" instead of "${cleanId}"`
          : bareId === 'stream'
            ? ', use nodeStreamStubs() from "pbssr/vite" for unused barrel imports, or alias to "readable-stream" if Node streams are called at runtime'
            : '';
        throw new Error(
          `pb-ssr: Goja SSR runtime does not include Node.js built-in "${cleanId}"${fromSuffix}. Remove the Node dependency, stub it with clientOnlyPackages/clientStubs${nodejsHint}.`,
        );
      }
      return null;
    },
  };
}

/**
 * Create a pre-resolve plugin that stubs client-only packages in the SSR build.
 */
export function createClientStubPlugin(
  patterns: Array<string | RegExp> = [],
  clientStubs: Record<string, string> = {},
): Plugin {
  return {
    name: 'pb-ssr-client-stub',
    enforce: 'pre',
    resolveId(id) {
      if (findCustomStub(id, clientStubs) !== undefined || matchesPattern(id, patterns)) {
        return `${STUB_PREFIX}${id}`;
      }
      return null;
    },
    load(id) {
      if (!id.startsWith(STUB_PREFIX)) {
        return null;
      }
      const specifier = id.slice(STUB_PREFIX.length);
      return findCustomStub(specifier, clientStubs) ?? 'export default {};';
    },
  };
}

function flattenPlugins(plugins: readonly PluginOption[]): Plugin[] {
  const flat: Plugin[] = [];
  for (const item of plugins) {
    if (!item) continue;
    if (Array.isArray(item)) {
      flat.push(...flattenPlugins(item));
    } else if (typeof item === 'object' && 'name' in item) {
      flat.push(item as Plugin);
    }
  }
  return flat;
}

const INTERNAL_VITE_PLUGINS = new Set(['alias', 'commonjs', 'data-uri', 'dynamic-import-vars']);

/**
 * Filter client plugins for inheritance into the SSR sub-build, excluding
 * Vite/Rollup internal plugins and any plugins matching `excludePlugins`.
 */
export function filterInheritedPlugins(
  plugins: readonly PluginOption[],
  excludePlugins: Array<string | RegExp> = DEFAULT_EXCLUDE_PLUGINS,
): Plugin[] {
  return flattenPlugins(plugins).filter(
    (plugin) =>
      !/^(vite|native|builtin):/.test(plugin.name) &&
      !INTERNAL_VITE_PLUGINS.has(plugin.name) &&
      !matchesPattern(plugin.name, excludePlugins),
  );
}

/**
 * Resolve the SSR entry file path if present on disk, or return undefined.
 */
export function tryResolveEntryPath(root: string, entry?: string): string | undefined {
  if (entry !== undefined) {
    const entryAbs = path.resolve(root, entry);
    return fs.existsSync(entryAbs) ? entryAbs : undefined;
  }

  for (const candidate of DEFAULT_ENTRY_CANDIDATES) {
    const candidateAbs = path.resolve(root, candidate);
    if (fs.existsSync(candidateAbs)) {
      return candidateAbs;
    }
  }
  return undefined;
}

/**
 * Resolve the SSR entry file path, probing default extensions if `entry` is omitted.
 */
export function resolveEntryPath(root: string, entry?: string): string {
  const resolved = tryResolveEntryPath(root, entry);
  if (resolved) return resolved;

  if (entry !== undefined) {
    throw new Error(
      `pb-ssr: server entry is missing: ${path.resolve(root, entry)}. Create it exporting a default fetch(request, context) handler, or update pbssr({ entry: '...' }) in your Vite config.`,
    );
  }

  const fallbackAbs = path.resolve(root, DEFAULT_ENTRY_CANDIDATES[0]);
  throw new Error(
    `pb-ssr: server entry is missing: ${fallbackAbs} (also checked ${DEFAULT_ENTRY_CANDIDATES.slice(1).join(', ')}). Create one exporting a default fetch(request, context) handler, or set pbssr({ entry: '...' }) in your Vite config.`,
  );
}

/**
 * Detect whether the active Vite version uses Rolldown (Vite 8+) vs Rollup (Vite 5/6/7).
 */
export function usesRolldown(config?: ResolvedConfig): boolean {
  const major = Number.parseInt(vite.version.split('.')[0] ?? '0', 10);
  if ('rolldownVersion' in vite) {
    return true;
  }
  if (config && 'rolldownOptions' in config.build) {
    return true;
  }
  return Number.isFinite(major) && major >= 8;
}

/**
 * Return true if an incoming Vite dev request is an HTML page navigation eligible for dev SSR.
 */
export function shouldHandleDevRequest(method: string | undefined, url: string | undefined, accept: string | undefined): boolean {
  if (method !== 'GET' && method !== 'HEAD') return false;
  if (!accept || !accept.includes('text/html')) return false;
  const pathname = new URL(url ?? '/', 'http://localhost').pathname;
  if (INTERNAL_DEV_PREFIX.test(pathname)) return false;
  if (path.posix.extname(pathname) !== '') return false;
  return true;
}

/**
 * Extract a Fetch handler from a loaded SSR entry module (default fn, default.fetch, or named fetch).
 */
export function extractFetchHandler(mod: Record<string, unknown>): DevFetchHandler | undefined {
  if (typeof mod.default === 'function') {
    return mod.default as DevFetchHandler;
  }
  if (mod.default && typeof mod.default === 'object' && 'fetch' in mod.default && typeof mod.default.fetch === 'function') {
    return (mod.default.fetch as DevFetchHandler).bind(mod.default);
  }
  if (typeof mod.fetch === 'function') {
    return mod.fetch as DevFetchHandler;
  }
  return undefined;
}

export interface GojaBuildConfigOptions {
  entryAbs: string;
  outDir: string;
  fileName: string;
  globalName: string;
  target: string;
  conditions: string[];
  sourcemap: boolean;
  minify?: BuildOptions['minify'];
  isRolldown: boolean;
}

/**
 * Create Vite `build` and `ssr` options for a self-contained Goja IIFE bundle.
 */
export function createGojaBuildOptions(opts: GojaBuildConfigOptions): {
  build: BuildOptions & { rolldownOptions?: unknown };
  ssr: { target: 'webworker'; noExternal: true; resolve: { conditions: string[] } };
} {
  const bundlerOptions = {
    input: opts.entryAbs,
    output: {
      entryFileNames: opts.fileName,
      format: 'iife' as const,
      name: opts.globalName,
      ...(opts.isRolldown
        ? { codeSplitting: false as const }
        : { inlineDynamicImports: true }),
      footer: `if (typeof globalThis !== 'undefined' && typeof ${opts.globalName} !== 'undefined') { globalThis.${opts.globalName} = ${opts.globalName}; }`,
    },
  };

  const buildOptions: BuildOptions & { rolldownOptions?: unknown } = {
    ssr: opts.entryAbs,
    outDir: opts.outDir,
    emptyOutDir: false,
    copyPublicDir: false,
    target: opts.target,
    minify: opts.minify,
    sourcemap: opts.sourcemap,
  };

  if (opts.isRolldown) {
    buildOptions.rolldownOptions = bundlerOptions;
  } else {
    buildOptions.rollupOptions = bundlerOptions;
  }

  return {
    build: buildOptions,
    ssr: {
      target: 'webworker',
      noExternal: true,
      resolve: {
        conditions: opts.conditions,
      },
    },
  };
}

export interface BuildGojaBundleOptions {
  resolvedConfig: ResolvedConfig;
  entryAbs: string;
  outAbs: string;
  globalName: string;
  target: string;
  conditions: string[];
  sourcemap: boolean;
  define?: Record<string, string>;
  clientOnlyPackages?: Array<string | RegExp>;
  clientStubs?: Record<string, string>;
  enforceBoundaries: boolean;
  plugins?: Plugin[];
  jsxAutomatic?: boolean;
}

/**
 * Run an isolated Vite sub-build producing a self-contained Goja IIFE bundle.
 */
export async function buildGojaBundle(opts: BuildGojaBundleOptions): Promise<void> {
  const isRolldown = usesRolldown(opts.resolvedConfig);
  const { build: ssrBuildOptions, ssr } = createGojaBuildOptions({
    entryAbs: opts.entryAbs,
    outDir: path.dirname(opts.outAbs),
    fileName: path.basename(opts.outAbs),
    globalName: opts.globalName,
    target: opts.target,
    conditions: opts.conditions,
    sourcemap: opts.sourcemap,
    minify: opts.resolvedConfig.build.minify,
    isRolldown,
  });

  const nodeEnv = opts.resolvedConfig.mode === 'development' ? 'development' : 'production';
  const jsxConfig = opts.jsxAutomatic
    ? isRolldown
      ? { oxc: { jsx: { runtime: 'automatic' as const, development: nodeEnv === 'development' } } }
      : { esbuild: { jsx: 'automatic' as const, jsxDev: nodeEnv === 'development' } }
    : {};

  await vite.build({
    configFile: false,
    root: opts.resolvedConfig.root,
    mode: opts.resolvedConfig.mode,
    envDir: opts.resolvedConfig.envDir,
    envPrefix: opts.resolvedConfig.envPrefix,
    logLevel: opts.resolvedConfig.logLevel,
    plugins: [
      createClientStubPlugin(opts.clientOnlyPackages ?? [], opts.clientStubs ?? {}),
      ...(opts.enforceBoundaries ? [createBoundaryGuardPlugin('ssr')] : []),
      ...(opts.plugins ?? []),
    ],
    resolve: {
      alias: opts.resolvedConfig.resolve.alias,
      conditions: opts.conditions,
    },
    define: {
      ...opts.resolvedConfig.define,
      'process.env.NODE_ENV': JSON.stringify(nodeEnv),
      ...opts.define,
    },
    ...jsxConfig,
    ssr,
    build: ssrBuildOptions,
  } as vite.InlineConfig);
}
