import { AsyncLocalStorage } from 'node:async_hooks';
import fs from 'node:fs';
import type { IncomingMessage } from 'node:http';
import path from 'node:path';
import { build, type BuildOptions, type Plugin, type ResolvedConfig } from 'vite';
import {
  createBoundaryGuardPlugin,
  createClientStubPlugin,
  DEFAULT_CONDITIONS,
  DEFAULT_EXCLUDE_PLUGINS,
  extractFetchHandler,
  filterInheritedPlugins,
  resolveEntryPath,
  shouldHandleDevRequest,
  tryResolveEntryPath,
  usesRolldown,
} from './vite-internal.js';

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
   * `'process.env.NODE_ENV'`.
   */
  define?: Record<string, string>;
  /**
   * Whether to emit sourcemaps for the SSR bundle.
   * @default false
   */
  sourcemap?: boolean;
  /**
   * Allow the SSR sub-build to run when `process.env.VITEST` is set.
   * @default false
   */
  enableInTest?: boolean;
  /**
   * Enable SSR middleware in Vite's dev server.
   * @default true
   */
  devSsr?: boolean;
  /**
   * Optional per-request context factory for Vite dev SSR.
   * Merged with `{ template }` before invoking the SSR handler.
   */
  devContext?: (req: IncomingMessage) => Record<string, unknown> | Promise<Record<string, unknown>>;
  /**
   * Enforce build-time import boundaries:
   * - Reject server-only entrypoints (`pbssr/server`, `pbssr/react-server`, `pbssr/vite`, `server-only`) in browser code.
   * - Reject unstubbed Node.js built-in modules in the Goja SSR bundle.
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

/**
 * Vite plugin that provides dev SSR middleware and builds a self-contained IIFE SSR bundle for `pbssr`.
 */
export function pbssr(options: PbSsrPluginOptions = {}): Plugin {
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
  const devSsr = options.devSsr ?? true;
  const enforceBoundaries = options.enforceBoundaries ?? true;

  let resolvedConfig: ResolvedConfig | undefined;
  let rootOutDir = 'dist';
  let buildingSsr = false;
  const devStubPlugin = createClientStubPlugin(clientOnlyPackages, clientStubs);
  const devStubResolve = devStubPlugin.resolveId as ((id: string) => string | null) | undefined;
  const devStubLoad = devStubPlugin.load as ((id: string) => string | null) | undefined;
  const clientGuardPlugin = enforceBoundaries ? createBoundaryGuardPlugin('client') : undefined;
  const clientGuardResolve = clientGuardPlugin?.resolveId as
    | ((id: string, importer: string | undefined, opts?: { ssr?: boolean }) => string | null)
    | undefined;

  return {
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
    resolveId(id, importer, opts) {
      if (resolvedConfig?.command === 'serve' && opts?.ssr && devStubResolve) {
        return devStubResolve(id);
      }
      if (
        clientGuardResolve &&
        (resolvedConfig?.command === 'build' || resolvedConfig?.command === 'serve') &&
        !opts?.ssr
      ) {
        return clientGuardResolve(id, importer, opts);
      }
      return null;
    },
    load(id) {
      if (resolvedConfig?.command === 'serve' && devStubLoad) {
        return devStubLoad(id);
      }
      return null;
    },
    configureServer(server) {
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
            const extraContext = (await options.devContext?.(req)) ?? {};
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
    async closeBundle() {
      if (!resolvedConfig || resolvedConfig.command !== 'build' || resolvedConfig.build.ssr || buildingSsr) return;
      if (process.env.VITEST && !enableInTest) return;

      const entryAbs = resolveEntryPath(resolvedConfig.root, options.entry);
      const clientOutDir = path.resolve(resolvedConfig.root, resolvedConfig.build.outDir);
      const rootOutDirAbs = path.resolve(resolvedConfig.root, rootOutDir);
      const outAbs = path.resolve(rootOutDirAbs, outFile);
      const entryRelative = path.relative(rootOutDirAbs, outAbs).split(path.sep).join('/');
      if (entryRelative.startsWith('../') || path.isAbsolute(entryRelative)) {
        throw new Error('pb-ssr: outFile must stay inside the build output directory');
      }
      const clientDirRelative = path.relative(rootOutDirAbs, clientOutDir).split(path.sep).join('/');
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

      const nodeEnv = resolvedConfig.mode === 'development' ? 'development' : 'production';

      buildingSsr = true;
      try {
        await build({
          configFile: false,
          root: resolvedConfig.root,
          mode: resolvedConfig.mode,
          envDir: resolvedConfig.envDir,
          envPrefix: resolvedConfig.envPrefix,
          logLevel: resolvedConfig.logLevel,
          plugins: [
            createClientStubPlugin(clientOnlyPackages, clientStubs),
            ...(enforceBoundaries ? [createBoundaryGuardPlugin('ssr')] : []),
            ...inheritedPlugins,
          ],
          resolve: {
            alias: resolvedConfig.resolve.alias,
            conditions,
          },
          define: {
            ...resolvedConfig.define,
            'process.env.NODE_ENV': JSON.stringify(nodeEnv),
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

        const descriptor = {
          version: 1,
          clientDir: clientDirRelative,
          entry: entryRelative,
          globalName,
          template: path.posix.join(clientDirRelative, 'index.html'),
        };
        const descriptorPath = path.join(rootOutDirAbs, 'server/pbssr-manifest.json');
        fs.mkdirSync(path.dirname(descriptorPath), { recursive: true });
        fs.writeFileSync(descriptorPath, JSON.stringify(descriptor, null, 2) + '\n');
      } finally {
        buildingSsr = false;
      }
    },
  };
}

export default pbssr;
