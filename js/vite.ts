import { AsyncLocalStorage } from 'node:async_hooks';
import fs from 'node:fs';
import type { IncomingMessage } from 'node:http';
import path from 'node:path';
import { type Plugin, type PluginOption, type ResolvedConfig, type UserConfig, type ViteDevServer } from 'vite';
import { escapeHtml } from './server.js';
import {
  buildAndPublishGojaBundle,
  type ClientStubEntry,
  type ClientStubOptions,
  createBoundaryGuardPlugin,
  createClientStubPlugin,
  createFailFastStubSource,
  createGojaBuildOptions,
  createGojaStageDir,
  createGojaSupportPlugins,
  createNativeModuleBridgePlugin,
  createPolyfillPlugin,
  DEFAULT_CONDITIONS,
  DEFAULT_EXCLUDE_PLUGINS,
  extractFetchHandler,
  filterInheritedPlugins,
  type NativeModuleConfig,
  type NativeModuleSpec,
  normalizeNativeModules,
  normalizePolyfills,
  PBSSR_CLIENT_STUB_CALLED,
  PBSSR_NATIVE_MODULE_UNAVAILABLE,
  publishStagedGojaRevision,
  type PolyfillSpec,
  resolveEntryPath,
  resolveLibraryEntryPath,
  resolvePluginOptions,
  shouldHandleDevRequest,
  tryResolveEntryPath,
  usesRolldown,
  validateClientStubs,
} from './vite-internal.js';

export { createFailFastStubSource, PBSSR_CLIENT_STUB_CALLED, PBSSR_NATIVE_MODULE_UNAVAILABLE };
export type {
  ClientStubEntry as PbSsrClientStubEntry,
  ClientStubOptions as PbSsrClientStubOptions,
  NativeModuleConfig as PbSsrNativeModuleOptions,
  NativeModuleSpec as PbSsrNativeModuleSpec,
  PolyfillSpec as PbSsrPolyfillSpec,
};

export type PbSsrDevMode = 'node' | 'native';

export interface PbSsrNativeBuildEvent {
  /** Whether the native Goja SSR rebuild succeeded and was atomically published. */
  ok: boolean;
  /** Monotonic count of successfully published native dev revisions (unchanged on failure). */
  revision: number;
  /** Duration of the build attempt in milliseconds. */
  durationMs: number;
  /** Root output directory containing `server/` and `client/`. */
  outDir: string;
  /** Published server bundle path. */
  bundlePath: string;
  /** Published `server/pbssr-manifest.json` path. */
  manifestPath: string;
  /** Build error when `ok` is `false`. */
  error?: Error;
}

export interface PbSsrDevOptions {
  /**
   * Development SSR execution mode:
   * - `'node'` (default): fast Node SSR dev middleware via `server.ssrLoadModule`.
   * - `'native'`: production-equivalent Goja dev mode. Vite watches and rebuilds the
   *   Goja CJS bundle + private `.map` + `server/pbssr-manifest.json` using the
   *   production bundling pipeline and publishes complete artifacts atomically so Go
   *   owns SSR (`WithDevReload()` / `Dev: true`) while Vite serves client assets & HMR.
   *   Never silently falls back to Node SSR.
   * @default 'node'
   */
  mode?: PbSsrDevMode;
  /**
   * Output directory for native dev artifacts, relative to Vite root or absolute.
   * Defaults to the resolved `build.outDir` root (typically `dist`).
   */
  outDir?: string;
  /**
   * Debounce delay in milliseconds before triggering a native rebuild after file changes.
   * @default 50
   */
  debounceMs?: number;
  /**
   * Optional callback invoked after each native dev build attempt.
   */
  onBuild?: (event: PbSsrNativeBuildEvent) => void;
  /**
   * Optional per-request context factory for fast Node dev SSR (`dev.mode: 'node'`).
   * Merged with `{ template }` before invoking the SSR handler.
   */
  context?: (req: IncomingMessage) => Record<string, unknown> | Promise<Record<string, unknown>>;
}

export interface PbSsrSsrOptions {
  /**
   * Factory returning fresh Vite/Rollup plugins exclusively for the Goja SSR build
   * so SSR plugins do not share mutable state with client plugins.
   * When omitted, non-excluded client plugins are inherited.
   */
  plugins?: () => PluginOption | PluginOption[];
  /**
   * Resolve conditions for the Goja SSR bundle. Overrides top-level `conditions`.
   */
  conditions?: string[];
  /**
   * ECMAScript target for the compiled Goja SSR bundle. Overrides top-level `target`.
   */
  target?: string;
  /**
   * Extra `define` replacements merged into the Goja SSR bundle.
   */
  define?: Record<string, string>;
  /**
   * Browser-only packages/specifiers stubbed with fail-fast modules in SSR.
   * Merged with top-level `clientOnlyPackages`.
   */
  clientOnlyPackages?: Array<string | RegExp>;
  /**
   * Explicit stubs for unreachable client-only modules in the SSR bundle.
   * String values provide custom ESM source; `{ exports?, reason? }` generates a
   * fail-fast stub that throws `PBSSR_CLIENT_STUB_CALLED` if invoked at runtime.
   * Merged with top-level `clientStubs`.
   */
  clientStubs?: Record<string, ClientStubEntry>;
  /**
   * Explicit compatible polyfill modules mapped by specifier -> path/specifier or
   * `{ path } | { source }`. Unlike stubs, polyfills provide real runtime implementations.
   */
  polyfills?: Record<string, PolyfillSpec>;
  /**
   * Explicit named native Goja modules bridged to per-runtime CommonJS
   * `globalThis.require(id)` in Goja builds (reconciled with `pbssr/nodejs`
   * `Options.NativeModules`) and wired to explicit dev shims or fail-fast
   * diagnostics in fast Node dev mode.
   */
  nativeModules?: Record<string, NativeModuleSpec>;
  /**
   * Plugin names from the client build to exclude when inheriting plugins
   * (ignored when `ssr.plugins` factory is provided).
   */
  excludePlugins?: Array<string | RegExp>;
  /**
   * Emit private external sourcemaps alongside the SSR bundle in `server/`.
   * Overrides top-level `sourcemap`.
   */
  sourcemap?: boolean;
  /**
   * Optional explicit PBSSR runtime capability IDs recorded in `server/pbssr-manifest.json`.
   * Merged with top-level `requires`.
   */
  requires?: string[];
}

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
   * Browser-only packages/specifiers stubbed with fail-fast modules that throw
   * `PBSSR_CLIENT_STUB_CALLED` if accessed at runtime during SSR.
   * @default []
   */
  clientOnlyPackages?: Array<string | RegExp>;
  /**
   * Optional map of package/specifier (or prefix) to custom ESM source or fail-fast
   * stub options (`{ exports?, reason? }`) for unreachable client-only modules.
   * @default {}
   */
  clientStubs?: Record<string, ClientStubEntry>;
  /**
   * Plugin names from the client build to exclude from the SSR build.
   * @default [/^pb-ssr/, /^vite-plugin-pwa/]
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
   * `'process.env.NODE_ENV'`.
   */
  define?: Record<string, string>;
  /**
   * Whether to emit private external sourcemaps alongside the SSR bundle in `server/`.
   * Server sourcemaps are never emitted into `clientDir`. Set to `false` to opt out.
   * @default true
   */
  sourcemap?: boolean;
  /**
   * Optional explicit PBSSR runtime capability IDs recorded in `server/pbssr-manifest.json`
   * (for example `['web.fetch', 'web.streams.readable']`).
   */
  requires?: string[];
  /**
   * Allow the SSR sub-build and client boundary guard to run when `process.env.VITEST` is set.
   * @default false
   */
  enableInTest?: boolean;
  /**
   * Enable fast Node SSR middleware in Vite's dev server (applies when `dev.mode` is `'node'`).
   * @default true
   */
  devSsr?: boolean;
  /**
   * Optional per-request context factory for Vite dev SSR.
   * Merged with `{ template }` before invoking the SSR handler.
   */
  devContext?: (req: IncomingMessage) => Record<string, unknown> | Promise<Record<string, unknown>>;
  /**
   * Development execution configuration (`mode: 'node' | 'native'`, output directory, build hook).
   */
  dev?: PbSsrDevOptions;
  /**
   * Explicit Goja SSR build customization (independent plugin factory, conditions, target,
   * fail-fast stubs, compatible polyfills, and native module bridges).
   */
  ssr?: PbSsrSsrOptions;
  /**
   * Enforce build-time import boundaries:
   * - Reject server-only entrypoints (`pbssr/server`, `pbssr/react-server`, `pbssr/vite`, `server-only`)
   *   and native modules in browser code.
   * - Reject unstubbed Node.js built-in modules and undeclared `app:*` imports in Goja bundles.
   * @default true
   */
  enforceBoundaries?: boolean;
}

interface DevFetchStore {
  origin: string;
  cookie?: string;
}

const devFetchStorage = new AsyncLocalStorage<DevFetchStore>();
const DEV_FETCH_WRAPPED = Symbol.for('pbssr.devFetchWrapped');

/** Install a single idempotent fetch wrapper that resolves relative URLs and forwards same-origin cookies during dev SSR. */
function installDevFetchWrapper(): void {
  const g = globalThis as typeof globalThis & { [DEV_FETCH_WRAPPED]?: boolean };
  if (g[DEV_FETCH_WRAPPED] || typeof g.fetch !== 'function') return;
  g[DEV_FETCH_WRAPPED] = true;
  const originalFetch = g.fetch.bind(globalThis);

  g.fetch = (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
    const store = devFetchStorage.getStore();
    if (!store) {
      return originalFetch(input, init);
    }

    let nextInput: RequestInfo | URL = input;
    let resolvedUrl: URL | undefined;

    if (typeof input === 'string') {
      if (input.startsWith('/') && !input.startsWith('//')) {
        resolvedUrl = new URL(input, store.origin);
        nextInput = resolvedUrl.href;
      } else {
        try {
          resolvedUrl = new URL(input);
        } catch {
          // Let originalFetch handle non-standard URL inputs.
        }
      }
    } else if (input instanceof URL) {
      resolvedUrl = input;
    } else if (typeof Request !== 'undefined' && input instanceof Request) {
      if (input.url.startsWith('/') && !input.url.startsWith('//')) {
        resolvedUrl = new URL(input.url, store.origin);
        nextInput = new Request(resolvedUrl.href, input);
      } else {
        try {
          resolvedUrl = new URL(input.url);
        } catch {
          // Let originalFetch handle non-standard Request URLs.
        }
      }
    }

    let nextInit = init;
    if (resolvedUrl && resolvedUrl.origin === store.origin && store.cookie) {
      const existingHeaders = init?.headers !== undefined
        ? new Headers(init.headers)
        : nextInput instanceof Request
          ? new Headers(nextInput.headers)
          : new Headers();
      if (!existingHeaders.has('cookie')) {
        existingHeaders.set('cookie', store.cookie);
        nextInit = { ...init, headers: existingHeaders };
      }
    }

    return originalFetch(nextInput, nextInit);
  };
}

function toRequestHeaders(nodeHeaders: Record<string, string | string[] | undefined>): Headers {
  const headers = new Headers();
  for (const [key, value] of Object.entries(nodeHeaders)) {
    if (Array.isArray(value)) {
      for (const item of value) headers.append(key, item);
    } else if (value !== undefined) {
      headers.set(key, value);
    }
  }
  return headers;
}

const CAPABILITY_ID_RE = /^[a-z][a-z0-9_-]*(?:\.[a-z][a-z0-9_-]*)+$/;

function validateRequires(pluginName: string, requires: string[] | undefined): string[] | undefined {
  if (requires === undefined) return undefined;
  const normalized: string[] = [];
  const seen = new Set<string>();
  for (const id of requires) {
    if (typeof id !== 'string' || id.length === 0 || id.length > 128 || !CAPABILITY_ID_RE.test(id)) {
      throw new Error(
        `${pluginName}: invalid capability ID ${JSON.stringify(id)} in requires (expected lowercase dot-separated ID like "web.fetch")`,
      );
    }
    if (!seen.has(id)) {
      seen.add(id);
      normalized.push(id);
    }
  }
  return normalized;
}

function assertPrivateServerOutput(pluginName: string, entryRelative: string, clientDirRelative?: string): void {
  if (entryRelative === '' || entryRelative === '.' || entryRelative.startsWith('../') || path.isAbsolute(entryRelative)) {
    throw new Error(`${pluginName}: outFile must stay inside the build output directory`);
  }
  if (!clientDirRelative || clientDirRelative === '.') {
    return;
  }
  for (const candidate of [entryRelative, `${entryRelative}.map`]) {
    if (candidate === clientDirRelative || candidate.startsWith(`${clientDirRelative}/`)) {
      throw new Error(
        `${pluginName}: server output "${candidate}" must not be emitted inside clientDir "${clientDirRelative}"`,
      );
    }
  }
}

function isPathInsideDir(filePath: string, dirPath: string): boolean {
  const rel = path.relative(dirPath, filePath);
  return rel === '' || (!rel.startsWith('..') && !path.isAbsolute(rel));
}

function shouldIgnoreWatchedPath(filePath: string, outDirAbs: string): boolean {
  const normalized = path.resolve(filePath);
  if (isPathInsideDir(normalized, outDirAbs)) {
    return true;
  }
  const segments = normalized.split(path.sep);
  return segments.includes('node_modules') || segments.includes('.git');
}

/**
 * Vite plugin that provides dev SSR middleware (or production-equivalent native Goja
 * watch/rebuild mode via `dev: { mode: 'native' }`) and builds a self-contained IIFE
 * SSR bundle for `pbssr`.
 */
export function pbssr(options: PbSsrPluginOptions = {}): Plugin[] {
  const outFile = options.outFile ?? 'server/entry-server.cjs';
  const globalName = options.globalName ?? '__PB_SSR__';
  if (!/^[A-Za-z_$][A-Za-z0-9_$]*$/.test(globalName)) {
    throw new Error(`pb-ssr: globalName must be a valid JavaScript identifier, got ${JSON.stringify(globalName)}`);
  }

  const devMode: PbSsrDevMode = options.dev?.mode ?? 'node';
  if (devMode !== 'node' && devMode !== 'native') {
    throw new Error(`pb-ssr: invalid dev.mode ${JSON.stringify(devMode)} (expected "node" or "native")`);
  }
  const devDebounceMs = options.dev?.debounceMs ?? 50;
  if (!Number.isFinite(devDebounceMs) || devDebounceMs < 0) {
    throw new Error(`pb-ssr: dev.debounceMs must be a non-negative number, got ${JSON.stringify(devDebounceMs)}`);
  }

  const combinedRequires =
    options.requires !== undefined || options.ssr?.requires !== undefined
      ? [...(options.requires ?? []), ...(options.ssr?.requires ?? [])]
      : undefined;
  const requires = validateRequires('pb-ssr', combinedRequires);

  const clientOnlyPackages = [
    ...(options.clientOnlyPackages ?? []),
    ...(options.ssr?.clientOnlyPackages ?? []),
  ];
  const clientStubs: Record<string, ClientStubEntry> = {
    ...(options.clientStubs ?? {}),
    ...(options.ssr?.clientStubs ?? {}),
  };
  validateClientStubs('pb-ssr', clientStubs);

  const polyfills = normalizePolyfills('pb-ssr', options.ssr?.polyfills);
  const nativeModules = normalizeNativeModules('pb-ssr', options.ssr?.nativeModules);
  const nativeSpecifierSet = new Set(nativeModules.keys());

  const excludePlugins = options.ssr?.excludePlugins ?? options.excludePlugins ?? DEFAULT_EXCLUDE_PLUGINS;
  const ssrPluginsFactory = options.ssr?.plugins;
  const target = options.ssr?.target ?? options.target ?? 'es2020';
  const conditions = options.ssr?.conditions ?? options.conditions ?? DEFAULT_CONDITIONS;
  const sourcemap = options.ssr?.sourcemap ?? options.sourcemap ?? true;
  const mergedDefine =
    options.define || options.ssr?.define
      ? { ...options.define, ...options.ssr?.define }
      : undefined;
  const enableInTest = options.enableInTest ?? false;
  const devSsr = options.devSsr ?? true;
  const devContextFactory = options.dev?.context ?? options.devContext;
  const enforceBoundaries = options.enforceBoundaries ?? true;

  let resolvedConfig: ResolvedConfig | undefined;
  let rootOutDir = 'dist';
  let buildingSsr = false;

  const getRoot = () => resolvedConfig?.root ?? process.cwd();
  const devPolyfillPlugin = polyfills.size > 0 ? createPolyfillPlugin(polyfills, getRoot) : undefined;
  const devNativePlugin =
    nativeModules.size > 0 ? createNativeModuleBridgePlugin(nativeModules, 'node-dev', getRoot) : undefined;
  const devStubPlugin = createClientStubPlugin(clientOnlyPackages, clientStubs);
  const devBoundaryGuard = createBoundaryGuardPlugin('ssr', { nativeModules: nativeSpecifierSet });

  const devPolyfillResolve = devPolyfillPlugin?.resolveId as
    | ((this: unknown, id: string, importer?: string) => Promise<unknown> | unknown)
    | undefined;
  const devPolyfillLoad = devPolyfillPlugin?.load as ((id: string) => string | null) | undefined;
  const devNativeResolve = devNativePlugin?.resolveId as ((id: string) => string | null) | undefined;
  const devNativeLoad = devNativePlugin?.load as ((id: string) => string | null) | undefined;
  const devStubResolve = devStubPlugin.resolveId as ((id: string) => string | null) | undefined;
  const devStubLoad = devStubPlugin.load as ((id: string) => string | null) | undefined;
  const devBoundaryResolve = devBoundaryGuard.resolveId as
    | ((id: string, importer?: string, opts?: { ssr?: boolean }) => string | null)
    | undefined;

  async function resolveBuildSsrPlugins(config: ResolvedConfig): Promise<Plugin[]> {
    if (ssrPluginsFactory) {
      return resolvePluginOptions(ssrPluginsFactory());
    }
    return filterInheritedPlugins(config.plugins, excludePlugins);
  }

  function buildManifestData(entryRelative: string, clientDirRelative: string): Record<string, unknown> {
    const descriptor: Record<string, unknown> = {
      version: 2,
      kind: 'ssr',
      clientDir: clientDirRelative,
      entry: entryRelative,
      globalName,
      global: globalName,
      template: path.posix.join(clientDirRelative, 'index.html'),
    };
    if (requires && requires.length > 0) {
      descriptor.requires = requires;
    }
    return descriptor;
  }

  async function configureNativeDevServer(server: ViteDevServer): Promise<void> {
    const config = server.config;
    const rootOutDirAbs = options.dev?.outDir
      ? path.resolve(config.root, options.dev.outDir)
      : path.resolve(config.root, rootOutDir);
    const clientDirRelative = 'client';
    const clientOutDirAbs = path.join(rootOutDirAbs, clientDirRelative);
    const outAbs = path.resolve(rootOutDirAbs, outFile);
    const entryRelative = path.relative(rootOutDirAbs, outAbs).split(path.sep).join('/');
    assertPrivateServerOutput('pb-ssr', entryRelative, clientDirRelative);
    const manifestPath = path.join(rootOutDirAbs, 'server/pbssr-manifest.json');

    let revision = 0;
    let building = false;
    let rebuildQueued = false;
    let closed = false;
    let debounceTimer: ReturnType<typeof setTimeout> | undefined;
    let activeBuild: Promise<void> | undefined;

    const runBuildOnce = async (): Promise<void> => {
      if (closed) return;
      const started = Date.now();
      try {
        const entryAbs = resolveEntryPath(config.root, options.entry);
        const ssrPlugins = await resolveBuildSsrPlugins(config);
        const indexHtmlPath = path.join(config.root, 'index.html');

        await buildAndPublishGojaBundle({
          resolvedConfig: config,
          rootOutDirAbs,
          entryAbs,
          outAbs,
          globalName,
          target,
          conditions,
          sourcemap,
          define: mergedDefine,
          clientOnlyPackages,
          clientStubs,
          polyfills,
          nativeModules,
          enforceBoundaries,
          plugins: ssrPlugins,
          minify: false,
          manifest: {
            path: manifestPath,
            data: buildManifestData(entryRelative, clientDirRelative),
          },
          prepareTemplate: async () => {
            const transformed = fs.existsSync(indexHtmlPath)
              ? await server.transformIndexHtml('/', fs.readFileSync(indexHtmlPath, 'utf8'))
              : undefined;
            if (closed) {
              throw new Error('pb-ssr: dev server closed before publish');
            }
            if (transformed !== undefined) {
              return { path: path.join(clientOutDirAbs, 'index.html'), content: transformed };
            }
          },
        });

        revision += 1;
        const durationMs = Date.now() - started;
        config.logger.info(
          `[pb-ssr] native Goja SSR bundle published (rev ${revision}, ${durationMs}ms) -> ${path.relative(config.root, outAbs)}`,
        );
        options.dev?.onBuild?.({
          ok: true,
          revision,
          durationMs,
          outDir: rootOutDirAbs,
          bundlePath: outAbs,
          manifestPath,
        });
      } catch (err) {
        if (closed) return;
        const error = err instanceof Error ? err : new Error(String(err));
        const durationMs = Date.now() - started;
        const revisionNote =
          revision > 0
            ? ` Last successful publication was rev ${revision}.`
            : ' No valid bundle has been published yet.';
        config.logger.error(
          `[pb-ssr] native Goja SSR rebuild failed (${durationMs}ms): ${error.message}.${revisionNote} (Native mode does not fall back to Node SSR.)`,
        );
        options.dev?.onBuild?.({
          ok: false,
          revision,
          durationMs,
          outDir: rootOutDirAbs,
          bundlePath: outAbs,
          manifestPath,
          error,
        });
      }
    };

    const triggerBuild = (): Promise<void> => {
      if (closed) return Promise.resolve();
      if (building) {
        rebuildQueued = true;
        return activeBuild ?? Promise.resolve();
      }
      building = true;
      const run = (async () => {
        try {
          do {
            rebuildQueued = false;
            await runBuildOnce();
          } while (rebuildQueued && !closed);
        } finally {
          building = false;
          activeBuild = undefined;
        }
      })();
      activeBuild = run;
      return run;
    };

    const scheduleRebuild = (changedPath: string): void => {
      if (closed || shouldIgnoreWatchedPath(changedPath, rootOutDirAbs)) {
        return;
      }
      if (debounceTimer !== undefined) {
        clearTimeout(debounceTimer);
      }
      debounceTimer = setTimeout(() => {
        debounceTimer = undefined;
        void triggerBuild();
      }, devDebounceMs);
    };

    const initialEntry = tryResolveEntryPath(config.root, options.entry);
    if (initialEntry) {
      server.watcher.add(initialEntry);
    }
    server.watcher.on('change', scheduleRebuild);
    server.watcher.on('add', scheduleRebuild);
    server.watcher.on('unlink', scheduleRebuild);

    const origClose = server.close.bind(server);
    server.close = async () => {
      closed = true;
      if (debounceTimer !== undefined) {
        clearTimeout(debounceTimer);
        debounceTimer = undefined;
      }
      server.watcher.off('change', scheduleRebuild);
      server.watcher.off('add', scheduleRebuild);
      server.watcher.off('unlink', scheduleRebuild);
      if (activeBuild) {
        await activeBuild.catch(() => {});
      }
      return origClose();
    };

    config.logger.info(
      `[pb-ssr] native Goja dev mode enabled: watching SSR bundle -> ${path.relative(config.root, outAbs)} (Go owns SSR; Node SSR middleware disabled)`,
    );

    // Run initial build so the first Goja bundle, map, manifest, and template are ready on startup.
    await triggerBuild();
  }

  const mainPlugin: Plugin = {
    name: 'pb-ssr',
    config(userConfig) {
      if (userConfig.build?.ssr) return;
      const rawOutDir = (userConfig.build?.outDir ?? 'dist').replace(/\/+$/, '') || 'dist';
      rootOutDir = rawOutDir.endsWith('/client')
        ? rawOutDir.slice(0, -'/client'.length) || '.'
        : rawOutDir;
      return {
        build: {
          outDir: path.posix.join(rootOutDir, 'client'),
        },
      };
    },
    configResolved(config) {
      resolvedConfig = config;
    },
    async resolveId(id, importer, opts) {
      if (resolvedConfig?.command !== 'serve' || devMode !== 'node' || !opts?.ssr) {
        return null;
      }
      if (devPolyfillResolve) {
        const polyfilled = await devPolyfillResolve.call(this, id, importer);
        if (polyfilled) return polyfilled as string | { id: string };
      }
      if (devNativeResolve) {
        const nativeResolved = devNativeResolve(id);
        if (nativeResolved) return nativeResolved;
      }
      if (devStubResolve) {
        const stubbed = devStubResolve(id);
        if (stubbed) return stubbed;
      }
      const cleanId = id.split('?', 1)[0] ?? id;
      if (enforceBoundaries && cleanId.startsWith('app:') && devBoundaryResolve) {
        return devBoundaryResolve(id, importer, opts);
      }
      return null;
    },
    load(id) {
      if (resolvedConfig?.command !== 'serve' || devMode !== 'node') {
        return null;
      }
      if (devPolyfillLoad) {
        const polyfilled = devPolyfillLoad(id);
        if (polyfilled !== null) return polyfilled;
      }
      if (devNativeLoad) {
        const nativeLoaded = devNativeLoad(id);
        if (nativeLoaded !== null) return nativeLoaded;
      }
      if (devStubLoad) {
        return devStubLoad(id);
      }
      return null;
    },
    async configureServer(server) {
      if (devMode === 'native') {
        await configureNativeDevServer(server);
        return;
      }
      if (!devSsr) return;
      installDevFetchWrapper();
      server.middlewares.use(async (req, res, next) => {
        const url = req.url ?? '/';
        if (!shouldHandleDevRequest(req.method, url, req.headers.accept)) {
          return next();
        }

        const entryAbs = tryResolveEntryPath(server.config.root, options.entry);
        const indexHtmlPath = path.join(server.config.root, 'index.html');
        if (!entryAbs || !fs.existsSync(indexHtmlPath)) {
          return next();
        }

        try {
          const rawHtml = fs.readFileSync(indexHtmlPath, 'utf8');
          const template = await server.transformIndexHtml(url, rawHtml);
          const mod = await server.ssrLoadModule(entryAbs);
          const handler = extractFetchHandler(mod);
          if (!handler) {
            server.config.logger.warn(
              `[pb-ssr] SSR entry ${path.relative(server.config.root, entryAbs)} does not export a Fetch handler (expected a default function, default.fetch, or named fetch export). Falling back to client-only HTML.`,
            );
            return next();
          }

          const protocol = req.headers['x-forwarded-proto'] === 'https' ? 'https' : 'http';
          const origin = `${protocol}://${req.headers.host ?? 'localhost'}`;
          const request = new Request(origin + url, {
            method: req.method,
            headers: toRequestHeaders(req.headers),
          });
          const extraContext = (await devContextFactory?.(req)) ?? {};
          const context = { ...extraContext, template };
          const response = await devFetchStorage.run(
            { origin, cookie: req.headers.cookie },
            () => handler(request, context),
          );
          if (!(response instanceof Response)) {
            server.config.logger.warn(
              `[pb-ssr] SSR entry ${path.relative(server.config.root, entryAbs)} returned ${response === null ? 'null' : typeof response} instead of a Response. Falling back to client-only HTML.`,
            );
            return next();
          }

          res.statusCode = response.status;
          const setCookies = typeof response.headers.getSetCookie === 'function'
            ? response.headers.getSetCookie()
            : [];
          for (const [key, value] of response.headers.entries()) {
            if (key.toLowerCase() === 'set-cookie') continue;
            res.setHeader(key, value);
          }
          if (setCookies.length > 0) {
            res.setHeader('set-cookie', setCookies);
          }

          if (req.method === 'HEAD' || !response.body) {
            res.end();
            return;
          }

          const reader = response.body.getReader();
          for (;;) {
            const { done, value } = await reader.read();
            if (done) break;
            if (value) res.write(value);
          }
          res.end();
        } catch (err) {
          if (err instanceof Error) {
            server.ssrFixStacktrace(err);
          }
          server.config.logger.error(String(err instanceof Error ? err.stack ?? err.message : err));
          if (!res.headersSent) {
            next();
          } else {
            res.end();
          }
        }
      });
    },
    async closeBundle(error) {
      if (error) return;
      if (!resolvedConfig || resolvedConfig.command !== 'build' || resolvedConfig.build.ssr || buildingSsr) return;
      if (process.env.VITEST && !enableInTest) return;

      const entryAbs = resolveEntryPath(resolvedConfig.root, options.entry);
      const clientOutDir = path.resolve(resolvedConfig.root, resolvedConfig.build.outDir);
      const rootOutDirAbs = path.resolve(resolvedConfig.root, rootOutDir);
      const outAbs = path.resolve(rootOutDirAbs, outFile);
      const entryRelative = path.relative(rootOutDirAbs, outAbs).split(path.sep).join('/');
      const clientDirRelative = path.relative(rootOutDirAbs, clientOutDir).split(path.sep).join('/');
      assertPrivateServerOutput('pb-ssr', entryRelative, clientDirRelative);

      const ssrPlugins = await resolveBuildSsrPlugins(resolvedConfig);

      buildingSsr = true;
      try {
        await buildAndPublishGojaBundle({
          resolvedConfig,
          rootOutDirAbs,
          entryAbs,
          outAbs,
          globalName,
          target,
          conditions,
          sourcemap,
          define: mergedDefine,
          clientOnlyPackages,
          clientStubs,
          polyfills,
          nativeModules,
          enforceBoundaries,
          plugins: ssrPlugins,
          manifest: {
            path: path.join(rootOutDirAbs, 'server/pbssr-manifest.json'),
            data: buildManifestData(entryRelative, clientDirRelative),
          },
          prepareTemplate: async () => {
            const templatePath = path.join(rootOutDirAbs, ...clientDirRelative.split('/'), 'index.html');
            if (!fs.existsSync(templatePath)) {
              throw new Error(`pb-ssr: client template ${templatePath} was not produced before SSR publication (check the Vite client build output)`);
            }
            return { path: templatePath, content: fs.readFileSync(templatePath, 'utf8') };
          },
        });
      } finally {
        buildingSsr = false;
      }
    },
  };

  const enforceClientBoundaries = enforceBoundaries && !(process.env.VITEST && !enableInTest);
  return enforceClientBoundaries
    ? [createBoundaryGuardPlugin('client', { nativeModules: nativeSpecifierSet }), mainPlugin]
    : [mainPlugin];
}

export interface PbSsrLibraryPluginOptions {
  /**
   * Library entry file path, relative to Vite root or absolute.
   * When omitted, probes `src/index.{ts,tsx,js,jsx}` then `index.{ts,tsx,js,jsx}`.
   * @default 'src/index.ts'
   */
  entry?: string;
  /**
   * Output bundle path relative to Vite `build.outDir`.
   * @default 'server/entry-library.cjs'
   */
  outFile?: string;
  /**
   * Global variable name exposed on `globalThis` by the IIFE library bundle.
   * Reconciled with `global` (must match if both are provided).
   * @default '__PB_SSR__'
   */
  globalName?: string;
  /**
   * Alias for `globalName` matching v2 `pbssr-manifest.json` (`global`).
   */
  global?: string;
  /**
   * Browser-only packages/specifiers stubbed with fail-fast stubs.
   * @default []
   */
  clientOnlyPackages?: Array<string | RegExp>;
  /**
   * Explicit fail-fast or custom stubs for unreachable modules.
   * @default {}
   */
  clientStubs?: Record<string, ClientStubEntry>;
  /**
   * Explicit compatible polyfill modules mapped by specifier -> path/specifier or `{ path } | { source }`.
   */
  polyfills?: Record<string, PolyfillSpec>;
  /**
   * Explicit named native Goja modules bridged to per-runtime CommonJS `globalThis.require(id)`.
   */
  nativeModules?: Record<string, NativeModuleSpec>;
  /**
   * Extra `define` replacements.
   */
  define?: Record<string, string>;
  /**
   * ECMAScript target for the compiled Goja library bundle.
   * @default 'es2020'
   */
  target?: string;
  /**
   * Resolve conditions for the Goja library bundle.
   * @default ['worker', 'browser', 'module', 'import', 'default']
   */
  conditions?: string[];
  /**
   * Emit private external sourcemaps alongside the library bundle in `server/`.
   * Set to `false` to opt out.
   * @default true
   */
  sourcemap?: boolean;
  /**
   * Optional explicit PBSSR runtime capability IDs recorded in `server/pbssr-manifest.json`.
   */
  requires?: string[];
  /**
   * Allow the library build to run when `process.env.VITEST` is set.
   * @default false
   */
  enableInTest?: boolean;
  /**
   * Enforce Goja import boundaries (reject unstubbed Node.js built-ins and undeclared `app:*` imports).
   * @default true
   */
  enforceBoundaries?: boolean;
}

/**
 * Vite plugin that builds a general-purpose Goja ES2020 CJS/IIFE JavaScript library
 * bundle with NO HTML template, NO client bundle, and NO HTTP/SSR handler requirement.
 *
 * Emits the compiled bundle, private external `.map` (default on), and a `"kind": "library"`
 * `server/pbssr-manifest.json` suitable for direct invocation from Go via `runtime.New` +
 * `runtime.Call` (and validation via `pbssr-check -dir <dist>`).
 */
export function pbssrLibrary(options: PbSsrLibraryPluginOptions = {}): Plugin[] {
  const outFile = options.outFile ?? 'server/entry-library.cjs';
  if (options.globalName !== undefined && options.global !== undefined && options.globalName !== options.global) {
    throw new Error(
      `pb-ssr-library: conflicting globalName ${JSON.stringify(options.globalName)} and global ${JSON.stringify(options.global)}`,
    );
  }
  const globalName = options.globalName ?? options.global ?? '__PB_SSR__';
  if (!/^[A-Za-z_$][A-Za-z0-9_$]*$/.test(globalName)) {
    throw new Error(`pb-ssr-library: globalName must be a valid JavaScript identifier, got ${JSON.stringify(globalName)}`);
  }

  const requires = validateRequires('pb-ssr-library', options.requires);
  const clientOnlyPackages = options.clientOnlyPackages ?? [];
  const clientStubs = options.clientStubs ?? {};
  validateClientStubs('pb-ssr-library', clientStubs);
  const polyfills = normalizePolyfills('pb-ssr-library', options.polyfills);
  const nativeModules = normalizeNativeModules('pb-ssr-library', options.nativeModules);

  const target = options.target ?? 'es2020';
  const conditions = options.conditions ?? DEFAULT_CONDITIONS;
  const sourcemap = options.sourcemap ?? true;
  const enableInTest = options.enableInTest ?? false;
  const enforceBoundaries = options.enforceBoundaries ?? true;

  let resolvedConfig: ResolvedConfig | undefined;
  let rootOutDir = 'dist';
  let activeRoot = process.cwd();
  let stagedBuild: { stageDir: string; stagedOutAbs: string } | undefined;
  const getRoot = () => resolvedConfig?.root ?? activeRoot;

  const mainPlugin: Plugin = {
    name: 'pb-ssr-library',
    config(userConfig, env) {
      activeRoot = userConfig.root ? path.resolve(userConfig.root) : process.cwd();
      rootOutDir = (userConfig.build?.outDir ?? 'dist').replace(/\/+$/, '') || 'dist';

      if (env.command !== 'build' || userConfig.build?.ssr) {
        return;
      }

      const entryAbs = resolveLibraryEntryPath(activeRoot, options.entry);
      const rootOutDirAbs = path.resolve(activeRoot, rootOutDir);
      const outAbs = path.resolve(rootOutDirAbs, outFile);
      const entryRelative = path.relative(rootOutDirAbs, outAbs).split(path.sep).join('/');
      assertPrivateServerOutput('pb-ssr-library', entryRelative);

      const isRolldown = usesRolldown();
      const { build: ssrBuildOptions, ssr } = createGojaBuildOptions({
        entryAbs,
        outDir: path.dirname(outAbs),
        fileName: path.basename(outAbs),
        globalName,
        target,
        conditions,
        sourcemap,
        minify: userConfig.build?.minify,
        isRolldown,
      });
      const stage = createGojaStageDir(path.dirname(outAbs), path.basename(outAbs));
      stagedBuild = stage;
      const nodeEnv = env.mode === 'development' ? 'development' : 'production';

      return {
        resolve: {
          conditions,
        },
        define: {
          'process.env.NODE_ENV': JSON.stringify(nodeEnv),
          ...options.define,
        },
        ssr,
        build: { ...ssrBuildOptions, outDir: stage.stageDir },
      } as UserConfig;
    },
    configResolved(config) {
      resolvedConfig = config;
    },
    buildEnd(error) {
      if (error && stagedBuild) {
        fs.rmSync(stagedBuild.stageDir, { recursive: true, force: true });
        stagedBuild = undefined;
      }
    },
    closeBundle() {
      if (!resolvedConfig || resolvedConfig.command !== 'build') return;
      if (process.env.VITEST && !enableInTest) return;
      const staged = stagedBuild;
      stagedBuild = undefined;
      if (!staged) return;

      const rootOutDirAbs = path.resolve(resolvedConfig.root, rootOutDir);
      const outAbs = path.resolve(rootOutDirAbs, outFile);
      const entryRelative = path.relative(rootOutDirAbs, outAbs).split(path.sep).join('/');
      assertPrivateServerOutput('pb-ssr-library', entryRelative);

      const descriptor: Record<string, unknown> = {
        version: 2,
        kind: 'library',
        entry: entryRelative,
        globalName,
        global: globalName,
      };
      if (requires && requires.length > 0) {
        descriptor.requires = requires;
      }
      const descriptorPath = path.join(rootOutDirAbs, 'server/pbssr-manifest.json');
      try {
        publishStagedGojaRevision({
          rootOutDirAbs,
          outAbs,
          stagedOutAbs: staged.stagedOutAbs,
          stageDir: staged.stageDir,
          sourcemap,
          manifest: { path: descriptorPath, data: descriptor },
        });
      } finally {
        fs.rmSync(staged.stageDir, { recursive: true, force: true });
      }
    },
  };

  const activeInTest = !(process.env.VITEST && !enableInTest);
  if (!activeInTest) {
    return [mainPlugin];
  }

  return [
    ...createGojaSupportPlugins({
      root: getRoot,
      polyfills,
      nativeModules,
      clientOnlyPackages,
      clientStubs,
      enforceBoundaries,
    }),
    mainPlugin,
  ];
}

export interface PbSsrEmailPluginOptions {
  /** Probes src/entry-email.{tsx,ts,jsx,js} then entry-email.{tsx,ts,jsx,js} when omitted. */
  entry?: string;
  /** Output path relative to root outDir. @default 'server/entry-email.cjs' */
  outFile?: string;
  /** Global variable exposed on globalThis. @default '__PB_EMAIL__' */
  globalName?: string;
  /** Explicitly force standalone (no web client build / index.html) vs co-hosted mode. Auto-detected when omitted. */
  standalone?: boolean;
  /** Dev preview base path during `vite dev`. Pass `false` to disable. @default '/__emails' */
  preview?: string | false;
  /** Custom module stubs merged on top of default prettier stubs. */
  stubs?: Record<string, string>;
  /** Extra define replacements. */
  define?: Record<string, string>;
  /** ECMAScript target (Goja-compatible). @default 'es2020' */
  target?: string;
  /** Resolve conditions. @default ['worker', 'browser', 'module', 'import', 'default'] */
  conditions?: string[];
  /**
   * Emit private external sourcemaps alongside the email bundle in `server/`.
   * Set to `false` to opt out.
   * @default true
   */
  sourcemap?: boolean;
  /**
   * Optional explicit PBSSR runtime capability IDs recorded in `server/pbssr-manifest.json`
   * when building a standalone email bundle.
   */
  requires?: string[];
  /** Allow email sub-build when VITEST is set. @default false */
  enableInTest?: boolean;
  /** Enforce Node built-in & client import guards. @default true */
  enforceBoundaries?: boolean;
}

const DEFAULT_EMAIL_ENTRY_CANDIDATES = [
  'src/entry-email.tsx',
  'src/entry-email.ts',
  'src/entry-email.jsx',
  'src/entry-email.js',
  'entry-email.tsx',
  'entry-email.ts',
  'entry-email.jsx',
  'entry-email.js',
] as const;

const DEFAULT_EMAIL_STUBS: Record<string, string> = {
  prettier: 'export default {}; export async function format(s) { return s; }',
};

function tryResolveEmailEntryPath(root: string, entry?: string): string | undefined {
  if (entry !== undefined) {
    const entryAbs = path.resolve(root, entry);
    return fs.existsSync(entryAbs) ? entryAbs : undefined;
  }
  for (const candidate of DEFAULT_EMAIL_ENTRY_CANDIDATES) {
    const candidateAbs = path.resolve(root, candidate);
    if (fs.existsSync(candidateAbs)) {
      return candidateAbs;
    }
  }
  return undefined;
}

function resolveEmailEntryPath(root: string, entry?: string): string {
  const resolved = tryResolveEmailEntryPath(root, entry);
  if (resolved) return resolved;

  if (entry !== undefined) {
    throw new Error(
      `pb-ssr-email: email entry is missing: ${path.resolve(root, entry)}. Create it exporting defineEmails({ ... }), or update pbssrEmail({ entry: '...' }) in your Vite config.`,
    );
  }
  const fallbackAbs = path.resolve(root, DEFAULT_EMAIL_ENTRY_CANDIDATES[0]);
  throw new Error(
    `pb-ssr-email: email entry is missing: ${fallbackAbs} (also checked ${DEFAULT_EMAIL_ENTRY_CANDIDATES.slice(1).join(', ')}). Create one exporting defineEmails({ ... }), or set pbssrEmail({ entry: '...' }) in your Vite config.`,
  );
}

function hasPluginNamed(plugins: readonly PluginOption[] | undefined, name: string): boolean {
  if (!plugins) return false;
  for (const item of plugins) {
    if (!item) continue;
    if (Array.isArray(item)) {
      if (hasPluginNamed(item, name)) return true;
    } else if (typeof item === 'object' && 'name' in item && item.name === name) {
      return true;
    }
  }
  return false;
}

function detectStandaloneEmailMode(userConfig: UserConfig, root: string): boolean {
  if (hasPluginNamed(userConfig.plugins, 'pb-ssr')) return false;
  const buildCfg = userConfig.build as (UserConfig['build'] & { rolldownOptions?: { input?: unknown } }) | undefined;
  if (buildCfg?.rollupOptions?.input || buildCfg?.rolldownOptions?.input || buildCfg?.lib) {
    return false;
  }
  return !fs.existsSync(path.join(root, 'index.html'));
}

function normalizePreviewBase(preview: string): string {
  const trimmed = preview.replace(/^\/+|\/+$/g, '');
  return trimmed ? `/${trimmed}` : '/__emails';
}

interface PreviewEmailBundle {
  list(): Array<{ name: string; previewProps?: unknown }>;
  render(
    name: string,
    props?: Record<string, unknown>,
  ): Promise<{ html: string; text: string; subject?: string }>;
}

function extractEmailBundle(mod: Record<string, unknown>): PreviewEmailBundle | undefined {
  const candidates = [mod.default, mod.emails, mod];
  for (const candidate of candidates) {
    if (
      candidate &&
      typeof candidate === 'object' &&
      'list' in candidate &&
      typeof candidate.list === 'function' &&
      'render' in candidate &&
      typeof candidate.render === 'function'
    ) {
      return candidate as PreviewEmailBundle;
    }
  }
  return undefined;
}

function renderEmailGalleryHtml(previewBase: string, templates: Array<{ name: string; previewProps?: unknown }>): string {
  const items = templates.length === 0
    ? '<p class="empty">No email templates registered.</p>'
    : `<ul class="list">${templates
        .map((t) => {
          const href = `${previewBase}/${encodeURIComponent(t.name)}`;
          return `<li><a href="${escapeHtml(href)}"><strong>${escapeHtml(t.name)}</strong></a></li>`;
        })
        .join('')}</ul>`;

  return `<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8" />
  <title>Email Previews</title>
  <style>
    body { font-family: system-ui, -apple-system, sans-serif; margin: 2rem auto; max-width: 720px; padding: 0 1rem; color: #111827; }
    h1 { font-size: 1.5rem; margin-bottom: 1rem; }
    .list { list-style: none; padding: 0; display: grid; gap: 0.5rem; }
    .list a { display: block; padding: 0.75rem 1rem; border: 1px solid #e5e7eb; border-radius: 8px; text-decoration: none; color: inherit; }
    .list a:hover { border-color: #6366f1; background: #f9fafb; }
    .empty { color: #6b7280; }
  </style>
</head>
<body>
  <h1>Email Previews</h1>
  ${items}
</body>
</html>`;
}

function renderEmailPreviewHtml(
  previewBase: string,
  name: string,
  rendered: { html: string; text: string; subject?: string },
): string {
  const selfPath = `${previewBase}/${encodeURIComponent(name)}`;
  const subjectLine = rendered.subject
    ? `<p class="meta"><strong>Subject:</strong> ${escapeHtml(rendered.subject)}</p>`
    : '';
  return `<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8" />
  <title>${escapeHtml(name)} — Email Preview</title>
  <style>
    body { font-family: system-ui, -apple-system, sans-serif; margin: 1.5rem auto; max-width: 960px; padding: 0 1rem; color: #111827; }
    header { display: flex; flex-wrap: wrap; align-items: baseline; justify-content: space-between; gap: 1rem; margin-bottom: 1rem; }
    h1 { font-size: 1.25rem; margin: 0; }
    nav { display: flex; gap: 0.75rem; font-size: 0.875rem; }
    nav a { color: #4f46e5; text-decoration: none; }
    nav a:hover { text-decoration: underline; }
    .meta { margin: 0.25rem 0 1rem; color: #374151; }
    iframe { width: 100%; min-height: 540px; border: 1px solid #e5e7eb; border-radius: 8px; background: #fff; }
    h2 { font-size: 1rem; margin: 1.5rem 0 0.5rem; }
    pre { padding: 1rem; border: 1px solid #e5e7eb; border-radius: 8px; background: #f9fafb; white-space: pre-wrap; word-break: break-word; font-size: 0.875rem; }
  </style>
</head>
<body>
  <header>
    <h1>${escapeHtml(name)}</h1>
    <nav>
      <a href="${escapeHtml(previewBase)}">All templates</a>
      <a href="${escapeHtml(`${selfPath}?format=html`)}">Raw HTML</a>
      <a href="${escapeHtml(`${selfPath}?format=text`)}">Plain Text</a>
      <a href="${escapeHtml(`${selfPath}?format=json`)}">JSON</a>
    </nav>
  </header>
  ${subjectLine}
  <iframe title="${escapeHtml(name)}" srcdoc="${escapeHtml(rendered.html)}"></iframe>
  <h2>Plain Text</h2>
  <pre>${escapeHtml(rendered.text)}</pre>
</body>
</html>`;
}

/**
 * Vite plugin that provides `/__emails` dev preview and builds a self-contained Goja IIFE email bundle.
 */
export function pbssrEmail(options: PbSsrEmailPluginOptions = {}): Plugin[] {
  const outFile = options.outFile ?? 'server/entry-email.cjs';
  const globalName = options.globalName ?? '__PB_EMAIL__';
  if (!/^[A-Za-z_$][A-Za-z0-9_$]*$/.test(globalName)) {
    throw new Error(`pb-ssr-email: globalName must be a valid JavaScript identifier, got ${JSON.stringify(globalName)}`);
  }
  const requires = validateRequires('pb-ssr-email', options.requires);
  const target = options.target ?? 'es2020';
  const conditions = options.conditions ?? DEFAULT_CONDITIONS;
  const sourcemap = options.sourcemap ?? true;
  const enableInTest = options.enableInTest ?? false;
  const enforceBoundaries = options.enforceBoundaries ?? true;
  const previewBase = options.preview === false ? '' : normalizePreviewBase(options.preview ?? '/__emails');
  const mergedStubs = { ...DEFAULT_EMAIL_STUBS, ...options.stubs };

  const stubPlugin = createClientStubPlugin([], mergedStubs);
  const stubResolve = stubPlugin.resolveId as ((id: string) => string | null) | undefined;
  const stubLoad = stubPlugin.load as ((id: string) => string | null) | undefined;
  const ssrBoundaryGuard = createBoundaryGuardPlugin('ssr');
  const ssrBoundaryResolve = ssrBoundaryGuard.resolveId as
    | ((id: string, importer?: string, opts?: { ssr?: boolean }) => string | null)
    | undefined;

  let resolvedConfig: ResolvedConfig | undefined;
  let rootOutDir = 'dist';
  let isStandalone = false;
  let buildingEmail = false;
  let stagedEmailBuild: { stageDir: string; stagedOutAbs: string } | undefined;

  const mainPlugin: Plugin = {
    name: 'pb-ssr-email',
    config(userConfig, env) {
      const root = userConfig.root ? path.resolve(userConfig.root) : process.cwd();
      isStandalone = options.standalone ?? detectStandaloneEmailMode(userConfig, root);

      const rawOutDir = (userConfig.build?.outDir ?? 'dist').replace(/\/+$/, '') || 'dist';
      rootOutDir = rawOutDir.endsWith('/client')
        ? rawOutDir.slice(0, -'/client'.length) || '.'
        : rawOutDir;

      if (!isStandalone || env.command !== 'build' || userConfig.build?.ssr) {
        return;
      }

      const entryAbs = resolveEmailEntryPath(root, options.entry);
      const rootOutDirAbs = path.resolve(root, rootOutDir);
      const outAbs = path.resolve(rootOutDirAbs, outFile);
      const entryRelative = path.relative(rootOutDirAbs, outAbs).split(path.sep).join('/');
      if (entryRelative.startsWith('../') || path.isAbsolute(entryRelative)) {
        throw new Error('pb-ssr-email: outFile must stay inside the build output directory');
      }

      const isRolldown = usesRolldown();
      const { build: ssrBuildOptions, ssr } = createGojaBuildOptions({
        entryAbs,
        outDir: path.dirname(outAbs),
        fileName: path.basename(outAbs),
        globalName,
        target,
        conditions,
        sourcemap,
        minify: userConfig.build?.minify,
        isRolldown,
      });
      const stage = createGojaStageDir(path.dirname(outAbs), path.basename(outAbs));
      stagedEmailBuild = stage;
      const nodeEnv = env.mode === 'development' ? 'development' : 'production';
      const userWithOxc = userConfig as UserConfig & { oxc?: unknown };
      const jsxConfig = isRolldown
        ? !userWithOxc.oxc
          ? { oxc: { jsx: { runtime: 'automatic' as const, development: nodeEnv === 'development' } } }
          : {}
        : !userConfig.esbuild
          ? { esbuild: { jsx: 'automatic' as const, jsxDev: nodeEnv === 'development' } }
          : {};

      return {
        resolve: {
          conditions,
        },
        define: {
          'process.env.NODE_ENV': JSON.stringify(nodeEnv),
          ...options.define,
        },
        ...jsxConfig,
        ssr,
        build: { ...ssrBuildOptions, outDir: stage.stageDir },
      } as UserConfig;
    },
    configResolved(config) {
      resolvedConfig = config;
    },
    resolveId(id, importer, opts) {
      const activeForEmail =
        (resolvedConfig?.command === 'serve' && opts?.ssr) ||
        (resolvedConfig?.command === 'build' && isStandalone);
      if (!activeForEmail) return null;

      if (stubResolve) {
        const stubbed = stubResolve(id);
        if (stubbed) return stubbed;
      }
      if (enforceBoundaries && resolvedConfig?.command === 'build' && isStandalone && ssrBoundaryResolve) {
        return ssrBoundaryResolve(id, importer, opts);
      }
      return null;
    },
    load(id) {
      const activeForEmail =
        resolvedConfig?.command === 'serve' ||
        (resolvedConfig?.command === 'build' && isStandalone);
      if (!activeForEmail) return null;
      return stubLoad ? stubLoad(id) : null;
    },
    configureServer(server) {
      if (!previewBase) return;
      server.middlewares.use(async (req, res, next) => {
        const method = req.method?.toUpperCase();
        if (method !== 'GET' && method !== 'HEAD') {
          return next();
        }

        const reqUrl = new URL(req.url ?? '/', 'http://localhost');
        const pathname = reqUrl.pathname;

        if (isStandalone && pathname === '/') {
          res.statusCode = 302;
          res.setHeader('location', previewBase);
          res.end();
          return;
        }

        if (pathname !== previewBase && !pathname.startsWith(`${previewBase}/`)) {
          return next();
        }

        const entryAbs = tryResolveEmailEntryPath(server.config.root, options.entry);
        if (!entryAbs) {
          res.statusCode = 404;
          res.setHeader('content-type', 'text/plain; charset=utf-8');
          res.end('pb-ssr-email: email entry not found. Create src/entry-email.tsx or set pbssrEmail({ entry }).');
          return;
        }

        try {
          const mod = await server.ssrLoadModule(entryAbs);
          const bundle = extractEmailBundle(mod);
          if (!bundle) {
            res.statusCode = 500;
            res.setHeader('content-type', 'text/plain; charset=utf-8');
            res.end('pb-ssr-email: email entry does not export a defineEmails() bundle.');
            return;
          }

          const subpath = pathname.slice(previewBase.length).replace(/^\/+/, '');
          if (subpath === '') {
            const html = renderEmailGalleryHtml(previewBase, bundle.list());
            res.statusCode = 200;
            res.setHeader('content-type', 'text/html; charset=utf-8');
            res.end(method === 'HEAD' ? undefined : html);
            return;
          }

          let name: string;
          try {
            name = decodeURIComponent(subpath);
          } catch {
            res.statusCode = 400;
            res.setHeader('content-type', 'text/plain; charset=utf-8');
            res.end('Invalid template name encoding');
            return;
          }

          const info = bundle.list().find((t) => t.name === name);
          if (!info) {
            res.statusCode = 404;
            res.setHeader('content-type', 'text/plain; charset=utf-8');
            res.end(`Unknown email template "${name}"`);
            return;
          }

          let queryProps: Record<string, unknown> = {};
          const propsParam = reqUrl.searchParams.get('props');
          if (propsParam !== null) {
            try {
              const parsed: unknown = JSON.parse(propsParam);
              if (parsed && typeof parsed === 'object' && !Array.isArray(parsed)) {
                queryProps = parsed as Record<string, unknown>;
              }
            } catch {
              res.statusCode = 400;
              res.setHeader('content-type', 'text/plain; charset=utf-8');
              res.end('Invalid JSON in props query parameter');
              return;
            }
          }

          const baseProps =
            info.previewProps && typeof info.previewProps === 'object' && !Array.isArray(info.previewProps)
              ? (info.previewProps as Record<string, unknown>)
              : {};
          const rendered = await bundle.render(name, { ...baseProps, ...queryProps });
          const format = reqUrl.searchParams.get('format');

          if (format === 'json') {
            res.statusCode = 200;
            res.setHeader('content-type', 'application/json; charset=utf-8');
            res.end(method === 'HEAD' ? undefined : JSON.stringify(rendered));
            return;
          }
          if (format === 'text') {
            res.statusCode = 200;
            res.setHeader('content-type', 'text/plain; charset=utf-8');
            if (rendered.subject) res.setHeader('x-email-subject', rendered.subject);
            res.end(method === 'HEAD' ? undefined : rendered.text);
            return;
          }
          if (format === 'html') {
            res.statusCode = 200;
            res.setHeader('content-type', 'text/html; charset=utf-8');
            if (rendered.subject) res.setHeader('x-email-subject', rendered.subject);
            res.end(method === 'HEAD' ? undefined : rendered.html);
            return;
          }

          const html = renderEmailPreviewHtml(previewBase, name, rendered);
          res.statusCode = 200;
          res.setHeader('content-type', 'text/html; charset=utf-8');
          res.end(method === 'HEAD' ? undefined : html);
        } catch (err) {
          if (err instanceof Error) {
            server.ssrFixStacktrace(err);
          }
          server.config.logger.error(String(err instanceof Error ? err.stack ?? err.message : err));
          if (!res.headersSent) {
            res.statusCode = 500;
            res.setHeader('content-type', 'text/plain; charset=utf-8');
            res.end(err instanceof Error ? err.message : String(err));
          } else {
            res.end();
          }
        }
      });
    },
    buildEnd(error) {
      if (error && stagedEmailBuild) {
        fs.rmSync(stagedEmailBuild.stageDir, { recursive: true, force: true });
        stagedEmailBuild = undefined;
      }
    },
    async closeBundle() {
      if (!resolvedConfig || resolvedConfig.command !== 'build' || buildingEmail) return;
      if (process.env.VITEST && !enableInTest) return;

      const rootOutDirAbs = path.resolve(resolvedConfig.root, rootOutDir);
      const outAbs = path.resolve(rootOutDirAbs, outFile);
      const entryRelative = path.relative(rootOutDirAbs, outAbs).split(path.sep).join('/');

      if (isStandalone) {
        assertPrivateServerOutput('pb-ssr-email', entryRelative);
        const staged = stagedEmailBuild;
        stagedEmailBuild = undefined;
        if (!staged) return;
        const descriptor: Record<string, unknown> = {
          version: 2,
          kind: 'email',
          entry: entryRelative,
          globalName,
          global: globalName,
        };
        if (requires && requires.length > 0) {
          descriptor.requires = requires;
        }
        const descriptorPath = path.join(rootOutDirAbs, 'server/pbssr-manifest.json');
        try {
          publishStagedGojaRevision({
            rootOutDirAbs,
            outAbs,
            stagedOutAbs: staged.stagedOutAbs,
            stageDir: staged.stageDir,
            sourcemap,
            manifest: { path: descriptorPath, data: descriptor },
          });
        } finally {
          fs.rmSync(staged.stageDir, { recursive: true, force: true });
        }
        return;
      }
      stagedEmailBuild = undefined;

      if (resolvedConfig.build.ssr) return;

      const clientOutDir = path.resolve(resolvedConfig.root, resolvedConfig.build.outDir);
      const clientDirRelative = path.relative(rootOutDirAbs, clientOutDir).split(path.sep).join('/');
      assertPrivateServerOutput('pb-ssr-email', entryRelative, clientDirRelative);

      const entryAbs = resolveEmailEntryPath(resolvedConfig.root, options.entry);

      buildingEmail = true;
      try {
        await buildAndPublishGojaBundle({
          resolvedConfig,
          rootOutDirAbs,
          entryAbs,
          outAbs,
          globalName,
          target,
          conditions,
          sourcemap,
          define: options.define,
          clientStubs: mergedStubs,
          enforceBoundaries,
          plugins: [],
          jsxAutomatic: true,
        });
      } finally {
        buildingEmail = false;
      }
    },
  };

  const enforceClientBoundaries = enforceBoundaries && !(process.env.VITEST && !enableInTest);
  return enforceClientBoundaries ? [createBoundaryGuardPlugin('client'), mainPlugin] : [mainPlugin];
}

export interface NodeStreamStubOptions {
  /**
   * Optional application-specific context appended to the fail-fast runtime error
   * message (for example, explaining which Web renderer should be used instead).
   */
  reason?: string;
}

/**
 * Generate ESM source for a fail-fast `node:stream` compatibility stub suitable
 * for `pbssr({ clientStubs })`.
 *
 * Use only for dead `node:stream` barrel imports that are never called at
 * runtime. Every constructor, static method, and helper function throws an
 * explicit error with `code = "PBSSR_NODE_STREAM_UNSUPPORTED"`. If Node streams
 * are actually executed at runtime, alias `node:stream` to upstream
 * `readable-stream` (plus its `buffer` and `events` dependencies) instead.
 */
export function createNodeStreamStubSource(options: NodeStreamStubOptions = {}): string {
  const extraReason = options.reason?.trim() ? ` ${options.reason.trim()}` : '';
  const suffix = JSON.stringify(
    ' from "node:stream" is unavailable in the Goja SSR runtime. ' +
      'Use Web Streams (ReadableStream/TransformStream) or a Web-standard renderer; ' +
      'if runtime Node stream execution is required, alias "node:stream" to upstream "readable-stream" instead of this fail-fast stub.' +
      extraReason,
  );
  return [
    'export const NODE_STREAM_UNSUPPORTED_CODE = "PBSSR_NODE_STREAM_UNSUPPORTED";',
    `const SUFFIX = ${suffix};`,
    'function unsupported(api) {',
    '  const err = new Error("pbssr: \\"" + api + "\\"" + SUFFIX);',
    '  err.code = NODE_STREAM_UNSUPPORTED_CODE;',
    '  throw err;',
    '}',
    'const INTERNAL_CTOR = Symbol("pbssr.nodeStreamStub");',
    'export class Stream { constructor(token) { if (token === INTERNAL_CTOR) return; unsupported("Stream"); } }',
    'export class Readable extends Stream {',
    '  constructor() { super(INTERNAL_CTOR); unsupported("Readable"); }',
    '  static from() { unsupported("Readable.from"); }',
    '  static fromWeb() { unsupported("Readable.fromWeb"); }',
    '  static toWeb() { unsupported("Readable.toWeb"); }',
    '  static isDisturbed() { unsupported("Readable.isDisturbed"); }',
    '  static isErrored() { unsupported("Readable.isErrored"); }',
    '  static isReadable() { unsupported("Readable.isReadable"); }',
    '}',
    'export class Writable extends Stream {',
    '  constructor() { super(INTERNAL_CTOR); unsupported("Writable"); }',
    '  static fromWeb() { unsupported("Writable.fromWeb"); }',
    '  static toWeb() { unsupported("Writable.toWeb"); }',
    '}',
    'export class Duplex extends Stream {',
    '  constructor(token) { super(INTERNAL_CTOR); if (token === INTERNAL_CTOR) return; unsupported("Duplex"); }',
    '  static from() { unsupported("Duplex.from"); }',
    '  static fromWeb() { unsupported("Duplex.fromWeb"); }',
    '  static toWeb() { unsupported("Duplex.toWeb"); }',
    '}',
    'export class Transform extends Duplex { constructor(token) { super(INTERNAL_CTOR); if (token === INTERNAL_CTOR) return; unsupported("Transform"); } }',
    'export class PassThrough extends Transform { constructor() { super(INTERNAL_CTOR); unsupported("PassThrough"); } }',
    'export function pipeline() { unsupported("pipeline"); }',
    'export function finished() { unsupported("finished"); }',
    'export function compose() { unsupported("compose"); }',
    'export function addAbortSignal() { unsupported("addAbortSignal"); }',
    'export function destroy() { unsupported("destroy"); }',
    'export default { NODE_STREAM_UNSUPPORTED_CODE, Stream, Readable, Writable, Duplex, Transform, PassThrough, pipeline, finished, compose, addAbortSignal, destroy };',
  ].join('\n');
}

/**
 * Return a `clientStubs` map (`'node:stream'` and `'stream'`) wired to the
 * consolidated fail-fast `node:stream` compatibility stub.
 *
 * Spread into `pbssr({ clientStubs: { ...nodeStreamStubs() } })`.
 */
export function nodeStreamStubs(options: NodeStreamStubOptions = {}): Record<string, string> {
  const source = createNodeStreamStubSource(options);
  return {
    'node:stream': source,
    stream: source,
  };
}

export default pbssr;
