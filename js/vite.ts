import { AsyncLocalStorage } from 'node:async_hooks';
import fs from 'node:fs';
import type { IncomingMessage } from 'node:http';
import path from 'node:path';
import { type Plugin, type PluginOption, type ResolvedConfig, type UserConfig } from 'vite';
import { escapeHtml } from './server.js';
import {
  buildGojaBundle,
  createBoundaryGuardPlugin,
  createClientStubPlugin,
  createGojaBuildOptions,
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

/**
 * Vite plugin that provides dev SSR middleware and builds a self-contained IIFE SSR bundle for `pbssr`.
 */
export function pbssr(options: PbSsrPluginOptions = {}): Plugin[] {
  const outFile = options.outFile ?? 'server/entry-server.cjs';
  const globalName = options.globalName ?? '__PB_SSR__';
  if (!/^[A-Za-z_$][A-Za-z0-9_$]*$/.test(globalName)) {
    throw new Error(`pb-ssr: globalName must be a valid JavaScript identifier, got ${JSON.stringify(globalName)}`);
  }
  const requires = validateRequires('pb-ssr', options.requires);
  const clientOnlyPackages = options.clientOnlyPackages ?? [];
  const clientStubs = options.clientStubs ?? {};
  const excludePlugins = options.excludePlugins ?? DEFAULT_EXCLUDE_PLUGINS;
  const target = options.target ?? 'es2020';
  const conditions = options.conditions ?? DEFAULT_CONDITIONS;
  const sourcemap = options.sourcemap ?? true;
  const enableInTest = options.enableInTest ?? false;
  const devSsr = options.devSsr ?? true;
  const enforceBoundaries = options.enforceBoundaries ?? true;

  let resolvedConfig: ResolvedConfig | undefined;
  let rootOutDir = 'dist';
  let buildingSsr = false;
  const devStubPlugin = createClientStubPlugin(clientOnlyPackages, clientStubs);
  const devStubResolve = devStubPlugin.resolveId as ((id: string) => string | null) | undefined;
  const devStubLoad = devStubPlugin.load as ((id: string) => string | null) | undefined;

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
    resolveId(id, _importer, opts) {
      if (resolvedConfig?.command === 'serve' && opts?.ssr && devStubResolve) {
        return devStubResolve(id);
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
      const clientDirRelative = path.relative(rootOutDirAbs, clientOutDir).split(path.sep).join('/');
      assertPrivateServerOutput('pb-ssr', entryRelative, clientDirRelative);

      const inheritedPlugins = filterInheritedPlugins(resolvedConfig.plugins, excludePlugins);

      buildingSsr = true;
      try {
        await buildGojaBundle({
          resolvedConfig,
          entryAbs,
          outAbs,
          globalName,
          target,
          conditions,
          sourcemap,
          define: options.define,
          clientOnlyPackages,
          clientStubs,
          enforceBoundaries,
          plugins: inheritedPlugins,
        });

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
        const descriptorPath = path.join(rootOutDirAbs, 'server/pbssr-manifest.json');
        fs.mkdirSync(path.dirname(descriptorPath), { recursive: true });
        fs.writeFileSync(descriptorPath, JSON.stringify(descriptor, null, 2) + '\n');
      } finally {
        buildingSsr = false;
      }
    },
  };

  const enforceClientBoundaries = enforceBoundaries && !(process.env.VITEST && !enableInTest);
  return enforceClientBoundaries ? [createBoundaryGuardPlugin('client'), mainPlugin] : [mainPlugin];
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
        build: ssrBuildOptions,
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
    async closeBundle() {
      if (!resolvedConfig || resolvedConfig.command !== 'build' || buildingEmail) return;
      if (process.env.VITEST && !enableInTest) return;

      const rootOutDirAbs = path.resolve(resolvedConfig.root, rootOutDir);
      const outAbs = path.resolve(rootOutDirAbs, outFile);
      const entryRelative = path.relative(rootOutDirAbs, outAbs).split(path.sep).join('/');

      if (isStandalone) {
        assertPrivateServerOutput('pb-ssr-email', entryRelative);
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
        fs.mkdirSync(path.dirname(descriptorPath), { recursive: true });
        fs.writeFileSync(descriptorPath, JSON.stringify(descriptor, null, 2) + '\n');
        return;
      }

      if (resolvedConfig.build.ssr) return;

      const clientOutDir = path.resolve(resolvedConfig.root, resolvedConfig.build.outDir);
      const clientDirRelative = path.relative(rootOutDirAbs, clientOutDir).split(path.sep).join('/');
      assertPrivateServerOutput('pb-ssr-email', entryRelative, clientDirRelative);

      const entryAbs = resolveEmailEntryPath(resolvedConfig.root, options.entry);

      buildingEmail = true;
      try {
        await buildGojaBundle({
          resolvedConfig,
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
