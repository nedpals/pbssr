import { AsyncLocalStorage } from 'node:async_hooks';
import fs from 'node:fs';
import type { IncomingMessage } from 'node:http';
import path from 'node:path';
import type { Plugin, ResolvedConfig, ViteDevServer } from 'vite';
import { createCompatibilityError } from './diagnostics.js';
import { escapeHtml } from './server.js';
import {
  buildAndPublishGojaBundle,
  createBoundaryGuardPlugin,
  createClientStubPlugin,
  createNativeModuleBridgePlugin,
  createPolyfillPlugin,
  extractFetchHandler,
  filterInheritedPlugins,
  isClientOnlyModuleFile,
  resolvePluginOptions,
  shouldHandleDevRequest,
  tryResolveEntryPath,
} from './vite-internal.js';
import {
  buildTargetManifestData,
  createAdapterVirtualPlugin,
  resolveTargetEntryPath,
  tryResolveEmailEntryPath,
  tryResolveSsrEntry,
  type PbSsrDevOptions,
  type ResolvedPbSsrConfig,
  type ResolvedPbSsrTarget,
} from './vite-config.js';

export interface DevFetchStore {
  origin: string;
  cookie?: string;
}

export const devFetchStorage = new AsyncLocalStorage<DevFetchStore>();
const DEV_FETCH_WRAPPED = Symbol.for('pbssr.devFetchWrapped');

/** Install a single idempotent fetch wrapper that resolves relative URLs and forwards same-origin cookies during dev SSR. */
export function installDevFetchWrapper(): void {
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

export interface NodeDevSupport {
  resolveId(
    this: unknown,
    id: string,
    importer: string | undefined,
    opts?: { ssr?: boolean },
  ): Promise<string | { id: string } | null> | string | null;
  load(id: string): string | null;
  transform?(
    this: unknown,
    code: string,
    id: string,
    opts?: { ssr?: boolean },
  ): Promise<void> | void;
}

function isNodeModulesPath(value: string): boolean {
  const clean = value.split('?', 1)[0] ?? value;
  return clean.split(/[\\/]+/).some((segment) => segment === 'node_modules' || segment === '.pnpm');
}

function isAppSourceImporter(importer: string | undefined): importer is string {
  if (!importer || importer.startsWith('\0')) return false;
  return !isNodeModulesPath(importer);
}

function isAppSourceFile(id: string): boolean {
  const clean = id.split('?', 1)[0] ?? id;
  if (!clean || clean.startsWith('\0')) return false;
  if (!path.isAbsolute(clean)) return false;
  if (isNodeModulesPath(clean)) return false;
  return /\.(?:[cm]?[jt]sx?|vue|svelte|astro)$/i.test(clean);
}

type AstRecord = Record<string, unknown>;

function isAstRecord(value: unknown): value is AstRecord {
  return value !== null && typeof value === 'object' && !Array.isArray(value);
}

function stringLiteralValue(node: unknown): string | undefined {
  if (typeof node === 'string') return node;
  if (!isAstRecord(node)) return undefined;
  if (node.type === 'Literal' && typeof node.value === 'string') return node.value;
  return undefined;
}

function collectImportSpecifiers(node: unknown, out: string[], seen: WeakSet<object>): void {
  if (Array.isArray(node)) {
    for (const child of node) collectImportSpecifiers(child, out, seen);
    return;
  }
  if (!isAstRecord(node)) return;
  if (seen.has(node)) return;
  seen.add(node);

  const type = node.type;
  if (type === 'ImportDeclaration' && node.importKind !== 'type') {
    const source = stringLiteralValue(node.source);
    if (source) out.push(source);
  } else if ((type === 'ExportNamedDeclaration' || type === 'ExportAllDeclaration') && node.exportKind !== 'type') {
    const source = stringLiteralValue(node.source);
    if (source) out.push(source);
  } else if (type === 'ImportExpression') {
    const source = stringLiteralValue(node.source);
    if (source) out.push(source);
  } else if (type === 'CallExpression') {
    const callee = node.callee;
    const isRequire = isAstRecord(callee) && callee.type === 'Identifier' && callee.name === 'require';
    const isDynamicImport = isAstRecord(callee) && callee.type === 'Import';
    if ((isRequire || isDynamicImport) && Array.isArray(node.arguments)) {
      const source = stringLiteralValue(node.arguments[0]);
      if (source) out.push(source);
    }
  }

  for (const value of Object.values(node)) {
    if (value && typeof value === 'object') collectImportSpecifiers(value, out, seen);
  }
}

function extractImportSpecifiersFallback(code: string): string[] {
  const specifiers: string[] = [];
  const seen = new Set<string>();
  const patterns = [
    /\b(?:import|export)\s+(?:type\s+)?(?:[^'";]*?\s+from\s+)?['"]([^'"]+)['"]/g,
    /\bimport\s*\(\s*['"]([^'"]+)['"]\s*\)/g,
    /\brequire\s*\(\s*['"]([^'"]+)['"]\s*\)/g,
  ];
  for (const pattern of patterns) {
    for (const match of code.matchAll(pattern)) {
      const specifier = match[1];
      if (specifier && !seen.has(specifier)) {
        seen.add(specifier);
        specifiers.push(specifier);
      }
    }
  }
  return specifiers;
}

function extractImportSpecifiers(code: string, parse?: (code: string) => unknown): string[] {
  if (parse) {
    try {
      const out: string[] = [];
      collectImportSpecifiers(parse(code), out, new WeakSet());
      return [...new Set(out)];
    } catch {
      // Fall back to a lightweight scan when the parser is unavailable.
    }
  }
  return extractImportSpecifiersFallback(code);
}

/**
 * Build the fast-Node dev support hooks (polyfills, native shims, client stubs,
 * and app-source boundary checks). Only used for explicit `dev.mode: 'node'`.
 */
export function createNodeDevSupport(
  target: ResolvedPbSsrTarget,
  getRoot: () => string,
): NodeDevSupport {
  const devPolyfillPlugin = target.polyfills.size > 0 ? createPolyfillPlugin(target.polyfills, getRoot) : undefined;
  const devNativePlugin =
    target.nativeModules.size > 0
      ? createNativeModuleBridgePlugin(target.nativeModules, 'node-dev', getRoot)
      : undefined;
  const devStubPlugin = createClientStubPlugin(target.clientOnlyPackages, target.clientStubs);
  const devBoundaryGuard = createBoundaryGuardPlugin('ssr', {
    nativeModules: new Set(target.nativeModules.keys()),
    root: getRoot,
  });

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

  const resolveId = async function (
    this: unknown,
    id: string,
    importer: string | undefined,
    opts?: { ssr?: boolean },
  ): Promise<string | { id: string } | null> {
    if (!opts?.ssr) return null;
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
    if (target.enforceBoundaries && devBoundaryResolve) {
      const cleanId = id.split('?', 1)[0] ?? id;
      if (cleanId.startsWith('app:')) {
        return devBoundaryResolve(id, importer, opts);
      }
      if (isClientOnlyModuleFile(cleanId)) {
        if (!importer || !isNodeModulesPath(importer)) {
          return devBoundaryResolve(id, importer, opts);
        }
        return null;
      }
      if (isAppSourceImporter(importer)) {
        return devBoundaryResolve(id, importer, opts);
      }
    }
    return null;
  };

  return {
    resolveId,
    load(id) {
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
    async transform(this: unknown, code, id, opts) {
      if (opts?.ssr === false) return;
      if (!target.enforceBoundaries) return;
      if (!isAppSourceFile(id)) return;
      const parse = (this as { parse?: (code: string) => unknown } | undefined)?.parse;
      const specifiers = extractImportSpecifiers(code, typeof parse === 'function' ? parse.bind(this) : undefined);
      for (const specifier of specifiers) {
        await resolveId.call(this, specifier, id, { ssr: true });
      }
    },
  };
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

async function resolveSsrDevPlugins(target: ResolvedPbSsrTarget, config: ResolvedConfig): Promise<Plugin[]> {
  const adapterPlugin = createAdapterVirtualPlugin(target, () => config.root);
  const base = target.pluginsFactory
    ? await resolvePluginOptions(target.pluginsFactory())
    : target.freshPluginsFactory
      ? await resolvePluginOptions(target.freshPluginsFactory())
      : filterInheritedPlugins(config.plugins, target.excludePlugins);
  return adapterPlugin ? [adapterPlugin, ...base] : base;
}

export async function configureNativeDevServer(
  server: ViteDevServer,
  target: ResolvedPbSsrTarget,
  options: {
    dev: PbSsrDevOptions;
    rootOutDir: string;
    getResolvedConfig: () => ResolvedConfig | undefined;
  },
): Promise<void> {
  const config = server.config;
  const rootOutDirAbs = options.dev.outDir
    ? path.resolve(config.root, options.dev.outDir)
    : path.resolve(config.root, options.rootOutDir);
  const clientDirRelative = 'client';
  const clientOutDirAbs = path.join(rootOutDirAbs, clientDirRelative);
  const outAbs = path.resolve(rootOutDirAbs, target.outFile);
  const entryRelative = path.relative(rootOutDirAbs, outAbs).split(path.sep).join('/');
  assertPrivateServerOutput(target.pluginName, entryRelative, clientDirRelative);
  const manifestPath = path.resolve(rootOutDirAbs, target.manifestPath);

  const devDebounceMs = options.dev.debounceMs ?? 50;
  type NativeDevState =
    | { kind: 'idle'; revision: number; debounceTimer?: ReturnType<typeof setTimeout> }
    | { kind: 'building'; revision: number; activeBuild: Promise<void>; rebuildQueued: boolean }
    | { kind: 'closed'; revision: number };
  let state: NativeDevState = { kind: 'idle', revision: 0 };
  const isClosed = (): boolean => state.kind === 'closed';

  const setRevision = (revision: number): void => {
    if (isClosed()) {
      state = { kind: 'closed', revision };
    } else if (state.kind === 'building') {
      state = { ...state, revision };
    } else {
      state = { ...state, revision };
    }
  };

  const runBuildOnce = async (): Promise<void> => {
    if (isClosed()) return;
    const revision = state.revision;
    const started = Date.now();
    try {
      const entry = resolveTargetEntryPath(config.root, target);
      const ssrPlugins = await resolveSsrDevPlugins(target, options.getResolvedConfig() ?? config);
      const indexHtmlPath = path.join(config.root, 'index.html');

      await buildAndPublishGojaBundle({
        resolvedConfig: config,
        rootOutDirAbs,
        entryAbs: entry,
        outAbs,
        globalName: target.globalName,
        target: target.target,
        conditions: target.conditions,
        sourcemap: target.sourcemap,
        define: target.define,
        clientOnlyPackages: target.clientOnlyPackages,
        clientStubs: target.clientStubs,
        polyfills: target.polyfills,
        nativeModules: target.nativeModules,
        enforceBoundaries: target.enforceBoundaries,
        plugins: ssrPlugins,
        minify: false,
        manifest: {
          path: manifestPath,
          data: buildTargetManifestData(target, clientDirRelative),
        },
        prepareTemplate: async () => {
          const transformed = fs.existsSync(indexHtmlPath)
            ? await server.transformIndexHtml('/', fs.readFileSync(indexHtmlPath, 'utf8'))
            : undefined;
          if (isClosed()) {
            throw new Error('pbssr: dev server closed before publish');
          }
          if (transformed !== undefined) {
            return { path: path.join(clientOutDirAbs, 'index.html'), content: transformed };
          }
          return undefined;
        },
      });

      const nextRevision = revision + 1;
      setRevision(nextRevision);
      const durationMs = Date.now() - started;
      config.logger.info(
        `[pbssr] native Goja SSR bundle published (rev ${nextRevision}, ${durationMs}ms) -> ${path.relative(config.root, outAbs)}`,
      );
      options.dev.onBuild?.({
        ok: true,
        revision: nextRevision,
        durationMs,
        outDir: rootOutDirAbs,
        bundlePath: outAbs,
        manifestPath,
      });
    } catch (err) {
      if (isClosed()) return;
      const error = err instanceof Error ? err : new Error(String(err));
      const durationMs = Date.now() - started;
      const revisionNote =
        revision > 0
          ? ` Last successful publication was rev ${revision}.`
          : ' No valid bundle has been published yet.';
      config.logger.error(
        `[pbssr] native Goja SSR rebuild failed (${durationMs}ms): ${error.message}.${revisionNote} (Native mode does not fall back to Node SSR.)`,
      );
      options.dev.onBuild?.({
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
    if (state.kind === 'closed') return Promise.resolve();
    if (state.kind === 'building') {
      state = { ...state, rebuildQueued: true };
      return state.activeBuild;
    }
    const revision = state.revision;
    let active!: Promise<void>;
    const run = async (): Promise<void> => {
      try {
        do {
          if (isClosed()) break;
          state = { kind: 'building', revision: state.revision, activeBuild: active, rebuildQueued: false };
          await runBuildOnce();
        } while (state.kind === 'building' && state.rebuildQueued);
      } finally {
        if (state.kind === 'building') {
          state = { kind: 'idle', revision: state.revision };
        }
      }
    };
    active = Promise.resolve().then(run);
    state = { kind: 'building', revision, activeBuild: active, rebuildQueued: false };
    return active;
  };

  const scheduleRebuild = (changedPath: string): void => {
    if (state.kind === 'closed' || shouldIgnoreWatchedPath(changedPath, rootOutDirAbs)) {
      return;
    }
    if (state.kind === 'building') {
      state = { ...state, rebuildQueued: true };
      return;
    }
    if (state.debounceTimer !== undefined) {
      clearTimeout(state.debounceTimer);
    }
    const timer = setTimeout(() => {
      if (state.kind !== 'idle') return;
      state = { ...state, debounceTimer: undefined };
      void triggerBuild();
    }, devDebounceMs);
    state = { ...state, debounceTimer: timer };
  };

  const initialEntry = tryResolveEntryPath(config.root, target.entryOption);
  if (initialEntry) {
    server.watcher.add(initialEntry);
  }
  server.watcher.on('change', scheduleRebuild);
  server.watcher.on('add', scheduleRebuild);
  server.watcher.on('unlink', scheduleRebuild);

  const origClose = server.close.bind(server);
  server.close = async () => {
    const activeBuild = state.kind === 'building' ? state.activeBuild : undefined;
    if (state.kind === 'idle' && state.debounceTimer !== undefined) {
      clearTimeout(state.debounceTimer);
    }
    const revision = state.revision;
    state = { kind: 'closed', revision };
    server.watcher.off('change', scheduleRebuild);
    server.watcher.off('add', scheduleRebuild);
    server.watcher.off('unlink', scheduleRebuild);
    if (activeBuild) {
      await activeBuild.catch(() => {});
    }
    return origClose();
  };

  config.logger.info(
    `[pbssr] native Goja dev mode enabled: watching SSR bundle -> ${path.relative(config.root, outAbs)} (Go owns SSR; Node SSR middleware disabled)`,
  );

  await triggerBuild();
}

export interface SsrDevServerOptions {
  target: ResolvedPbSsrTarget;
  dev: PbSsrDevOptions;
  resolved: ResolvedPbSsrConfig;
  rootOutDir: string;
  getResolvedConfig: () => ResolvedConfig | undefined;
}

function devErrorHints(error: Error): string[] {
  const hints = (error as { hints?: unknown }).hints;
  if (Array.isArray(hints)) {
    const filtered = hints.filter((hint): hint is string => typeof hint === 'string' && hint.trim() !== '');
    if (filtered.length > 0) return filtered;
  }
  const lines = error.message.split('\n');
  const start = lines.findIndex((line) => line.trim() === 'Suggested fixes:');
  if (start !== -1) {
    const parsed: string[] = [];
    for (const line of lines.slice(start + 1)) {
      const trimmed = line.trim();
      if (trimmed === '') continue;
      const match = /^-\s+(.*)$/.exec(trimmed);
      if (match?.[1]) {
        parsed.push(match[1]);
      } else {
        break;
      }
    }
    if (parsed.length > 0) return parsed;
  }

  const message = error.message;
  if (message.includes('PBSSR_CLIENT_STUB_CALLED') || message.includes('client-only stub')) {
    return [
      'A client-only stubbed dependency executed during SSR. Gate it behind a client lifecycle (useEffect/onMount) or replace the stub with a server-compatible implementation.',
    ];
  }
  if (message.includes('PBSSR_NODE_STREAM_UNSUPPORTED')) {
    return [
      'A stubbed node:stream API executed during SSR. Use Web Streams, gate it behind a client lifecycle, or alias node:stream to readable-stream via ssr.polyfills.',
    ];
  }
  const browserGlobal = /(?:window|document|localStorage|navigator|HTMLElement|Element|MutationObserver) is not defined/.exec(message);
  if (browserGlobal) {
    return [
      'Move browser-only code into useEffect or a client mount, or stub the dependency with clientOnlyPackages/clientStubs.',
    ];
  }
  const nodeGlobal = /(?:Buffer|process|__dirname|__filename|require) is not defined/.exec(message);
  if (nodeGlobal) {
    return [
      'Use pbssr/nodejs for Buffer/process support or move Node and OS work to your Go host.',
    ];
  }
  if (message.includes('not allowed during SSR') || message.includes('network requests are disabled')) {
    return [
      'Configure fetch.AllowRoutes / fetch.Config.AllowFetch on the Go host, or pass -fixture to pbssr-check when testing.',
    ];
  }
  return ['Inspect the stack trace above, fix the failing server module, and save a file to reload this page.'];
}

function devErrorImportChain(error: Error): string[] {
  const chain = (error as { importChain?: unknown }).importChain;
  if (Array.isArray(chain) && chain.every((item) => typeof item === 'string')) {
    return chain;
  }
  const match = /Import chain:\s*([^\n]+)/.exec(error.message);
  if (!match?.[1]) return [];
  return match[1]
    .split(' -> ')
    .map((item) => item.trim())
    .filter((item) => item !== '');
}

function renderDevSsrErrorHtml(input: {
  method: string;
  url: string;
  message: string;
  stack: string;
  chain: string[];
  hints: string[];
}): string {
  const chainLine = input.chain.length > 0 ? `Import chain: ${input.chain.join(' -> ')}` : '';
  const stackParts = [chainLine, input.stack.trim() || input.message].filter((part) => part !== '');
  const hintsHtml = input.hints.length > 0
    ? `<section aria-labelledby="hints-heading">
      <h2 id="hints-heading">Suggested fixes</h2>
      <ul class="hints">${input.hints.map((hint) => `<li>${escapeHtml(hint)}</li>`).join('')}</ul>
    </section>`
    : '';
  return `<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8" />
  <meta name="viewport" content="width=device-width, initial-scale=1" />
  <title>PBSSR dev SSR error</title>
  <style>
    :root { color-scheme: light; }
    * { box-sizing: border-box; }
    body { margin: 0; background: #f8fafc; color: #0f172a; font-family: ui-sans-serif, system-ui, -apple-system, "Segoe UI", sans-serif; line-height: 1.5; }
    .page { max-width: 880px; margin: 0 auto; padding: 48px 24px 64px; }
    .eyebrow { margin: 0 0 12px; font-size: 12px; font-weight: 700; letter-spacing: 0.08em; text-transform: uppercase; color: #b91c1c; }
    h1 { margin: 0 0 12px; font-size: clamp(1.75rem, 4vw, 2.25rem); line-height: 1.2; letter-spacing: -0.02em; }
    .lede { margin: 0 0 32px; max-width: 68ch; color: #334155; font-size: 1rem; }
    h2 { margin: 0 0 8px; font-size: 0.9375rem; letter-spacing: 0.01em; color: #1e293b; }
    section { margin: 0 0 24px; }
    .code { margin: 0; padding: 16px; border: 1px solid #cbd5e1; border-radius: 10px; background: #ffffff; color: #0f172a; font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace; font-size: 0.8125rem; line-height: 1.55; white-space: pre-wrap; word-break: break-word; overflow-x: auto; }
    .hints { margin: 0; padding-left: 1.25rem; color: #1e293b; }
    .hints li { margin: 0 0 6px; }
    code { font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace; font-size: 0.875em; }
    .footnote { margin: 32px 0 0; padding-top: 16px; border-top: 1px solid #cbd5e1; color: #475569; font-size: 0.875rem; }
  </style>
</head>
<body>
  <main class="page" role="alert" aria-labelledby="title">
    <p class="eyebrow">PBSSR · Node dev SSR</p>
    <h1 id="title">Server-side rendering failed</h1>
    <p class="lede">The request to <code>${escapeHtml(input.method)} ${escapeHtml(input.url)}</code> failed while rendering in Node.js dev mode. PBSSR returned HTTP 500 instead of silently serving the client shell.</p>
    <section aria-labelledby="error-heading">
      <h2 id="error-heading">Error</h2>
      <pre class="code" tabindex="0">${escapeHtml(input.message)}</pre>
    </section>
    <section aria-labelledby="stack-heading">
      <h2 id="stack-heading">Stack and import chain</h2>
      <pre class="code" tabindex="0">${escapeHtml(stackParts.join('\n\n'))}</pre>
    </section>
    ${hintsHtml}
    <p class="footnote">Production SSR runs in Goja. Use <code>dev: { mode: 'native' }</code> or <code>pbssr-check</code> to verify the Goja runtime. Saving a file reloads this page automatically.</p>
  </main>
  <script type="module" src="/@vite/client"></script>
</body>
</html>`;
}

export async function configureSsrDevServer(
  server: ViteDevServer,
  opts: SsrDevServerOptions,
): Promise<void> {
  const devMode = opts.dev.mode ?? 'node';
  if (devMode === 'native') {
    // Email preview remains Node-based during development unless disabled.
    await configureNativeDevServer(server, opts.target, {
      dev: opts.dev,
      rootOutDir: opts.rootOutDir,
      getResolvedConfig: opts.getResolvedConfig,
    });
    return;
  }

  installDevFetchWrapper();
  const devContextFactory = opts.dev.context;
  const target = opts.target;
  const fallbackToSpa = opts.dev.fallbackToSpa === true;

  server.config.logger.info(
    '[pbssr] Vite dev SSR runs in Node.js; use dev: { mode: "native" } or pbssr-check to verify the production Goja runtime.',
  );

  server.middlewares.use(async (req, res, next) => {
    const url = req.url ?? '/';
    if (!shouldHandleDevRequest(req.method, url, req.headers.accept)) {
      return next();
    }

    const entryAbs = tryResolveSsrEntry(server.config.root, target);
    const indexHtmlPath = path.join(server.config.root, 'index.html');
    if (!entryAbs || !fs.existsSync(indexHtmlPath)) {
      return next();
    }

    const entryLabel = entryAbs.startsWith('\0') || entryAbs.startsWith('/@')
      ? entryAbs
      : path.relative(server.config.root, entryAbs).split(path.sep).join('/');

    const failDevSsr = (error: Error): void => {
      server.ssrFixStacktrace(error);
      server.config.logger.error(String(error.stack ?? error.message));
      if (res.headersSent) {
        res.end();
        return;
      }
      if (fallbackToSpa) {
        res.setHeader('X-PBSSR-Runtime', 'node-dev-fallback');
        res.setHeader('X-PBSSR-Dev-Error', '1');
        return next();
      }
      try {
        server.ws.send({
          type: 'error',
          err: {
            message: error.message,
            stack: error.stack ?? error.message,
            id: entryAbs,
          },
        });
      } catch {
        // Ignore websocket send failures when no client is connected.
      }
      const html = renderDevSsrErrorHtml({
        method: req.method ?? 'GET',
        url,
        message: error.message,
        stack: error.stack ?? error.message,
        chain: devErrorImportChain(error),
        hints: devErrorHints(error),
      });
      res.statusCode = 500;
      res.setHeader('Content-Type', 'text/html; charset=utf-8');
      res.setHeader('X-PBSSR-Runtime', 'node-dev-error');
      res.end(req.method === 'HEAD' ? undefined : html);
    };

    try {
      const rawHtml = fs.readFileSync(indexHtmlPath, 'utf8');
      const template = await server.transformIndexHtml(url, rawHtml);
      const mod = await server.ssrLoadModule(entryAbs);
      const handler = extractFetchHandler(mod);
      if (!handler) {
        throw createCompatibilityError({
          headline: `pbssr: SSR entry ${entryLabel} does not export a Fetch handler (expected a default function, default.fetch, or named fetch export).`,
          why: 'The dev SSR middleware could not find a callable Fetch handler to render this request.',
          fixes: [
            `Export a default function, default.fetch, or named fetch(request, context) from ${entryLabel}.`,
          ],
        });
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
        throw createCompatibilityError({
          headline: `pbssr: SSR entry ${entryLabel} returned ${response === null ? 'null' : typeof response} instead of a Response.`,
          why: 'A dev SSR handler must resolve to a Web Response object.',
          fixes: [
            'Return a Response object from the Fetch handler, for example new Response(html, { headers: { "content-type": "text/html; charset=utf-8" } }).',
          ],
        });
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
      res.setHeader('X-PBSSR-Runtime', 'node-dev');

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
      failDevSsr(err instanceof Error ? err : new Error(String(err)));
    }
  });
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

export function configureEmailPreviewServer(
  server: ViteDevServer,
  target: ResolvedPbSsrTarget,
  resolved: ResolvedPbSsrConfig,
): void {
  const previewBase = target.previewBase ?? '';
  if (!previewBase) return;
  const redirectRoot = !resolved.byKind.ssr;
  server.middlewares.use(async (req, res, next) => {
    const method = req.method?.toUpperCase();
    if (method !== 'GET' && method !== 'HEAD') {
      return next();
    }

    const reqUrl = new URL(req.url ?? '/', 'http://localhost');
    const pathname = reqUrl.pathname;

    if (redirectRoot && pathname === '/') {
      res.statusCode = 302;
      res.setHeader('location', previewBase);
      res.end();
      return;
    }

    if (pathname !== previewBase && !pathname.startsWith(`${previewBase}/`)) {
      return next();
    }

    const entryAbs = tryResolveEmailEntryPath(server.config.root, target.entryOption);
    if (!entryAbs) {
      res.statusCode = 404;
      res.setHeader('content-type', 'text/plain; charset=utf-8');
      res.end('pbssr: email entry not found. Create src/entry-email.tsx or set pbssr({ email: { entry } }).');
      return;
    }

    try {
      const mod = await server.ssrLoadModule(entryAbs);
      const bundle = extractEmailBundle(mod);
      if (!bundle) {
        res.statusCode = 500;
        res.setHeader('content-type', 'text/plain; charset=utf-8');
        res.end('pbssr: email entry does not export a defineEmails() bundle.');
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
}

export function assertPrivateServerOutput(
  pluginName: string,
  entryRelative: string,
  clientDirRelative?: string,
): void {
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
