import fs from 'node:fs';
import path from 'node:path';
import * as vite from 'vite';
import { build, type BuildOptions, type Plugin, type PluginOption, type ResolvedConfig } from 'vite';

export interface PbSsrPluginOptions {
  /**
   * Server entry file path, relative to Vite root or absolute.
   * When omitted, probes `src/entry-server.{tsx,ts,jsx,js}` in order and uses
   * the first file that exists.
   * @default 'src/entry-server.tsx'
   */
  entry?: string;
  /**
   * Output bundle path relative to Vite `build.outDir`.
   * @default 'server/entry-server.cjs'
   */
  outFile?: string;
  /**
   * Global variable name exposed on `globalThis` by the IIFE SSR bundle.
   * @default '__PB_SSR__'
   */
  globalName?: string;
  /**
   * Browser-only packages/specifiers to stub out as empty modules (`export default {};`)
   * in the SSR bundle. For client-only modules that use named imports, either
   * import them dynamically or provide custom exports via `clientStubs`.
   * @default []
   */
  clientOnlyPackages?: Array<string | RegExp>;
  /**
   * Optional map of package/specifier (or prefix) to custom stub module source
   * for client-only modules that require named exports in the SSR bundle.
   * @default {}
   */
  clientStubs?: Record<string, string>;
  /**
   * Plugin names from the client build to exclude from the SSR build.
   * @default [/^pb-ssr$/, /^vite-plugin-pwa/]
   */
  excludePlugins?: Array<string | RegExp>;
  /**
   * ECMAScript target for the compiled SSR bundle (Goja-compatible by default).
   * @default 'es2020'
   */
  target?: string;
  /**
   * Resolve conditions for the SSR bundle.
   * @default ['worker', 'browser', 'module', 'import', 'default']
   */
  conditions?: string[];
  /**
   * Extra `define` replacements merged with client `define` and
   * `'process.env.NODE_ENV': JSON.stringify('production')`.
   */
  define?: Record<string, string>;
  /**
   * Whether to emit sourcemaps for the SSR bundle.
   * @default false
   */
  sourcemap?: boolean;
  /**
   * Prerendered assets to emit with the client build, keyed by output path.
   */
  prerenderAssets?: () => Record<string, string> | Promise<Record<string, string>>;
  /**
   * Allow the SSR sub-build to run when `process.env.VITEST` is set.
   * @default false
   */
  enableInTest?: boolean;
  /** Framework-rendered static head for the public SPA/error shell. */
  fallbackHead?: () => string | Promise<string>;
  /** Head insertion marker used by the optional public shell. */
  headMarker?: string;
}

export const DEFAULT_ENTRY_CANDIDATES = [
  'src/entry-server.tsx',
  'src/entry-server.ts',
  'src/entry-server.jsx',
  'src/entry-server.js',
] as const;

export const DEFAULT_EXCLUDE_PLUGINS: Array<string | RegExp> = [/^pb-ssr$/, /^vite-plugin-pwa/];

export const DEFAULT_CONDITIONS = ['worker', 'browser', 'module', 'import', 'default'];

const STUB_PREFIX = '\0pb-ssr-stub:';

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

/**
 * Filter client plugins for inheritance into the SSR sub-build, excluding
 * Vite internal plugins (`vite:*`, `native:*`, `builtin:*`) and any plugins matching `excludePlugins`.
 */
export function filterInheritedPlugins(
  plugins: readonly PluginOption[],
  excludePlugins: Array<string | RegExp> = DEFAULT_EXCLUDE_PLUGINS,
): Plugin[] {
  return flattenPlugins(plugins).filter(
    (plugin) => !/^(vite|native|builtin):/.test(plugin.name) && !matchesPattern(plugin.name, excludePlugins),
  );
}

/**
 * Resolve the SSR entry file path, probing default extensions if `entry` is omitted.
 */
export function resolveEntryPath(root: string, entry?: string): string {
  if (entry !== undefined) {
    const entryAbs = path.resolve(root, entry);
    if (!fs.existsSync(entryAbs)) {
      throw new Error(`pb-ssr: server entry is missing: ${entryAbs}`);
    }
    return entryAbs;
  }

  for (const candidate of DEFAULT_ENTRY_CANDIDATES) {
    const candidateAbs = path.resolve(root, candidate);
    if (fs.existsSync(candidateAbs)) {
      return candidateAbs;
    }
  }

  const fallbackAbs = path.resolve(root, DEFAULT_ENTRY_CANDIDATES[0]);
  throw new Error(
    `pb-ssr: server entry is missing: ${fallbackAbs} (also checked ${DEFAULT_ENTRY_CANDIDATES.slice(1).join(', ')})`,
  );
}

/**
 * Detect whether the active Vite version uses Rolldown (Vite 8+) vs Rollup (Vite 5/6/7).
 */
export function usesRolldown(config?: ResolvedConfig): boolean {
  // Read the version before feature detection: Vite 8 declares rolldownVersion,
  // so TypeScript narrows the module namespace to never in the opposite branch.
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
 * Vite plugin that builds a self-contained IIFE SSR bundle for `pbssr`
 * and optionally emits prerendered companion assets.
 */
export function pbSsrPlugin(options: PbSsrPluginOptions = {}): Plugin {
  const outFile = options.outFile ?? 'server/entry-server.cjs';
  const globalName = options.globalName ?? '__PB_SSR__';
  if (!/^[A-Za-z_$][A-Za-z0-9_$]*$/.test(globalName)) {
    throw new Error(`pb-ssr: globalName must be a valid JavaScript identifier, got ${JSON.stringify(globalName)}`);
  }
  const clientOnlyPackages = options.clientOnlyPackages ?? [];
  const clientStubs = options.clientStubs ?? {};
  const excludePlugins = options.excludePlugins ?? DEFAULT_EXCLUDE_PLUGINS;
  const target = options.target ?? 'es2020';
  const conditions = options.conditions ?? DEFAULT_CONDITIONS;
  const sourcemap = options.sourcemap ?? false;
  const enableInTest = options.enableInTest ?? false;

  let resolvedConfig: ResolvedConfig | undefined;
  let buildingSsr = false;

  return {
    name: 'pb-ssr',
    apply: 'build',
    config(config) {
      if (config.build?.ssr) return;
      return { build: {
        manifest: config.build?.manifest ?? true,
        ssrManifest: config.build?.ssrManifest ?? true,
      } };
    },
    configResolved(config) {
      resolvedConfig = config;
    },
    async generateBundle() {
      const envSsr = (this as { environment?: { config?: { build?: { ssr?: unknown } } } })
        .environment?.config?.build?.ssr;
      const isSsr = envSsr ?? resolvedConfig?.build.ssr;
      if (isSsr || !options.prerenderAssets) return;

      const assets = await options.prerenderAssets();
      for (const [fileName, source] of Object.entries(assets)) {
        this.emitFile({ type: 'asset', fileName, source });
      }
    },
    async closeBundle() {
      if (!resolvedConfig || resolvedConfig.build.ssr || buildingSsr) return;
      if (process.env.VITEST && !enableInTest) return;

      const entryAbs = resolveEntryPath(resolvedConfig.root, options.entry);
      const clientOutDir = path.resolve(resolvedConfig.root, resolvedConfig.build.outDir);
      const outAbs = path.resolve(clientOutDir, outFile);
      const entryRelative = path.relative(clientOutDir, outAbs).split(path.sep).join('/');
      if (entryRelative.startsWith('../') || path.isAbsolute(entryRelative)) {
        throw new Error('pb-ssr: outFile must stay inside the build output directory');
      }
      const outDir = path.dirname(outAbs);
      const fileName = path.basename(outAbs);

      const inheritedPlugins = filterInheritedPlugins(resolvedConfig.plugins, excludePlugins);

      const bundlerOptions = {
        input: entryAbs,
        output: {
          entryFileNames: fileName,
          format: 'iife' as const,
          name: globalName,
          ...(usesRolldown(resolvedConfig)
            ? { codeSplitting: false as const }
            : { inlineDynamicImports: true }),
          footer: `if (typeof globalThis !== 'undefined' && typeof ${globalName} !== 'undefined') { globalThis.${globalName} = ${globalName}; }`,
        },
      };

      const ssrBuildOptions: BuildOptions & { rolldownOptions?: unknown } = {
        ssr: entryAbs,
        outDir,
        emptyOutDir: false,
        copyPublicDir: false,
        target,
        minify: resolvedConfig.build.minify,
        sourcemap,
      };

      if (usesRolldown(resolvedConfig)) {
        ssrBuildOptions.rolldownOptions = bundlerOptions;
      } else {
        ssrBuildOptions.rollupOptions = bundlerOptions;
      }

      buildingSsr = true;
      try {
        await build({
          configFile: false,
          root: resolvedConfig.root,
          mode: resolvedConfig.mode,
          envDir: resolvedConfig.envDir,
          envPrefix: resolvedConfig.envPrefix,
          logLevel: resolvedConfig.logLevel,
          plugins: [createClientStubPlugin(clientOnlyPackages, clientStubs), ...inheritedPlugins],
          resolve: {
            alias: resolvedConfig.resolve.alias,
            conditions,
          },
          define: {
            ...resolvedConfig.define,
            'process.env.NODE_ENV': JSON.stringify('production'),
            ...options.define,
          },
          ssr: {
            target: 'webworker',
            noExternal: true,
            resolve: {
              conditions,
            },
          },
          build: ssrBuildOptions,
        });
        const manifestPath = (value: boolean | string, fallback: string) =>
          typeof value === 'string' ? value : value ? fallback : undefined;
        let template = 'index.html';
        if (options.fallbackHead) {
          const original = fs.readFileSync(path.join(clientOutDir, 'index.html'), 'utf8');
          const marker = options.headMarker ?? '<!--pbssr-head-->';
          if (original.split(marker).length !== 2) throw new Error('pb-ssr: fallback head requires one head marker');
          template = 'server/template.html';
          fs.mkdirSync(path.join(clientOutDir, 'server'), { recursive: true });
          fs.writeFileSync(path.join(clientOutDir, template), original);
          const head = await options.fallbackHead();
          fs.writeFileSync(path.join(clientOutDir, 'index.html'), original.replace(marker, () => head));
        }
        const descriptor = {
          version: 1,
          entry: entryRelative,
          globalName,
          template,
          base: resolvedConfig.base,
          clientManifest: manifestPath(resolvedConfig.build.manifest, '.vite/manifest.json'),
          ssrManifest: manifestPath(resolvedConfig.build.ssrManifest, '.vite/ssr-manifest.json'),
        };
        const descriptorPath = path.join(clientOutDir, 'server/pbssr-manifest.json');
        fs.mkdirSync(path.dirname(descriptorPath), { recursive: true });
        fs.writeFileSync(descriptorPath, JSON.stringify(descriptor, null, 2) + '\n');
      } finally {
        buildingSsr = false;
      }
    },
  };
}

export default pbSsrPlugin;

// One package entry for the build integration.
export { pbSsrPlugin as pbssr };
