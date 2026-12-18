import fs from 'node:fs';
import path from 'node:path';
import type { Plugin, PluginOption, ResolvedConfig, UserConfig } from 'vite';
import {
  createGojaBuildOptions,
  createGojaSupportPlugins,
  createBoundaryGuardPlugin,
  createImportBoundaryGuardPlugin,
  createFailFastStubSource,
  PBSSR_CLIENT_STUB_CALLED,
  PBSSR_NATIVE_MODULE_UNAVAILABLE,
  usesRolldown,
} from './vite-internal.js';
import {
  type PbSsrAdapter,
  type PbSsrAdapterContext,
  type PbSsrCommonTargetOptions,
  type PbSsrDevMode,
  type PbSsrDevOptions,
  type PbSsrEmailTargetOptions,
  type PbSsrLibraryTargetOptions,
  type PbSsrNativeBuildEvent,
  type PbSsrPluginOptions,
  type PbSsrSsrTargetOptions,
  type PbSsrTargetKind,
  type ResolvedPbSsrConfig,
  type ResolvedPbSsrTarget,
  type ValidatedTargetLayout,
  ADAPTER_CLIENT_ENTRY_URL,
  createAdapterVirtualPlugin,
  resolvePbSsrConfig,
  resolveTargetEntryPath,
  validateTargetLayout,
} from './vite-config.js';
import {
  type TargetStaging,
  buildAndPublishAllTargets,
  buildAndPublishPrimaryTarget,
  createTargetStaging,
} from './vite-build.js';
import {
  type NodeDevSupport,
  configureEmailPreviewServer,
  configureSsrDevServer,
  createNodeDevSupport,
} from './vite-dev.js';

export { reactAdapter, type ReactAdapterOptions } from './react-adapter.js';
export { createFailFastStubSource, PBSSR_CLIENT_STUB_CALLED, PBSSR_NATIVE_MODULE_UNAVAILABLE };
export type {
  ClientStubEntry as PbSsrClientStubEntry,
  ClientStubOptions as PbSsrClientStubOptions,
  NativeModuleConfig as PbSsrNativeModuleOptions,
  NativeModuleSpec as PbSsrNativeModuleSpec,
  PolyfillSpec as PbSsrPolyfillSpec,
} from './vite-internal.js';
export type {
  PbSsrAdapter,
  PbSsrAdapterContext,
  PbSsrCommonTargetOptions,
  PbSsrDevMode,
  PbSsrDevOptions,
  PbSsrEmailTargetOptions,
  PbSsrLibraryTargetOptions,
  PbSsrNativeBuildEvent,
  PbSsrPluginOptions,
  PbSsrSsrTargetOptions,
  PbSsrTargetKind,
};

function hasModuleEntryScript(html: string): boolean {
  const withoutComments = html.replace(/<!--[\s\S]*?-->/g, '');
  const scriptTagRe = /<script\b([^>]*)>/gi;
  let match: RegExpExecArray | null;
  while ((match = scriptTagRe.exec(withoutComments)) !== null) {
    const attrs = match[1] ?? '';
    const hasModuleType = /\btype\s*=\s*(?:"module"|'module'|module)\b/i.test(attrs);
    const hasSrc = /\bsrc\s*=\s*(?:"[^"]+"|'[^']+'|[^\s>]+)/i.test(attrs);
    if (hasModuleType && hasSrc) {
      return true;
    }
  }
  return false;
}

function injectModuleScript(html: string, src: string): string {
  const tag = `<script type="module" src="${src}"></script>`;
  if (/<\/body>/i.test(html)) {
    return html.replace(/<\/body>/i, `  ${tag}\n</body>`);
  }
  if (/<\/html>/i.test(html)) {
    return html.replace(/<\/html>/i, `${tag}\n</html>`);
  }
  return `${html}\n${tag}\n`;
}

function flattenSyncPlugins(input: PluginOption | PluginOption[]): Plugin[] {
  const out: Plugin[] = [];
  const visit = (item: PluginOption): void => {
    if (!item) return;
    if (Array.isArray(item)) {
      for (const child of item) visit(child);
    } else if (typeof item === 'object' && 'name' in item) {
      out.push(item as Plugin);
    }
  };
  visit(input);
  return out;
}

/**
 * Unified Vite plugin for PBSSR's explicit targets (`ssr`, `email`, `library`).
 *
 * - `pbssr()` / `pbssr({})` defaults to `{ ssr: true }`.
 * - Passing any explicit target key disables omitted targets (no auto-detection).
 * - All enabled targets publish independent manifests and immutable generations
 *   under `dist/server/<target>/`.
 */
export function pbssr(options: PbSsrPluginOptions = {}): Plugin[] {
  const resolved: ResolvedPbSsrConfig = resolvePbSsrConfig(options);
  const enableInTest = resolved.enableInTest;
  const skipInTest = Boolean(process.env.VITEST) && !enableInTest;

  const ssrTarget = resolved.byKind.ssr;
  const emailTarget = resolved.byKind.email;
  const libraryTarget = resolved.byKind.library;
  const primaryNonSsrTarget = !ssrTarget ? (emailTarget ?? libraryTarget) : undefined;

  let resolvedConfig: ResolvedConfig | undefined;
  let activeRoot = process.cwd();
  let rootOutDir = 'dist';
  let layout: ValidatedTargetLayout | undefined;
  type BuildPhase =
    | { kind: 'idle' }
    | { kind: 'clientWritten' }
    | { kind: 'primaryStaged'; target: ResolvedPbSsrTarget; staging: TargetStaging }
    | { kind: 'primaryWritten'; target: ResolvedPbSsrTarget; staging: TargetStaging }
    | { kind: 'publishing' };
  let buildPhase: BuildPhase = { kind: 'idle' };
  let nodeDevSupport: NodeDevSupport | undefined;

  const getRoot = () => resolvedConfig?.root ?? activeRoot;
  const getNodeDevSupport = (): NodeDevSupport | undefined => {
    if (!ssrTarget) return undefined;
    if (!nodeDevSupport) {
      nodeDevSupport = createNodeDevSupport(ssrTarget, getRoot);
    }
    return nodeDevSupport;
  };

  const cleanupPrimaryStaging = (): void => {
    if (buildPhase.kind !== 'primaryStaged' && buildPhase.kind !== 'primaryWritten') return;
    try {
      fs.rmSync(buildPhase.staging.stageDir, { recursive: true, force: true });
    } catch {
      // Best-effort cleanup.
    }
    buildPhase = { kind: 'idle' };
  };

  const mainPlugin: Plugin = {
    name: 'pbssr',
    config(userConfig, env) {
      activeRoot = userConfig.root ? path.resolve(userConfig.root) : process.cwd();
      const rawOutDir = (userConfig.build?.outDir ?? 'dist').replace(/\/+$/, '') || 'dist';
      rootOutDir = rawOutDir.endsWith('/client')
        ? rawOutDir.slice(0, -'/client'.length) || '.'
        : rawOutDir;
      layout = validateTargetLayout(resolved, activeRoot, rootOutDir);

      if (env.command !== 'build' || userConfig.build?.ssr) {
        return;
      }

      if (ssrTarget) {
        return {
          build: {
            outDir: path.posix.join(rootOutDir, layout.clientDirRelative),
            // Retain previously emitted hashed client assets so old HTML from
            // pinned generations keeps loading across rolling deploys.
            emptyOutDir: userConfig.build?.emptyOutDir ?? false,
          },
        };
      }

      if (!primaryNonSsrTarget) return;

      const entryAbs = resolveTargetEntryPath(activeRoot, primaryNonSsrTarget);
      const rootOutDirAbs = path.resolve(activeRoot, rootOutDir);
      const staging = createTargetStaging(primaryNonSsrTarget, rootOutDirAbs);
      buildPhase = { kind: 'primaryStaged', target: primaryNonSsrTarget, staging };

      const outAbs = staging.outAbs;
      const isRolldown = usesRolldown();
      const { build: ssrBuildOptions, ssr } = createGojaBuildOptions({
        entryAbs,
        outDir: path.dirname(outAbs),
        fileName: path.basename(outAbs),
        globalName: primaryNonSsrTarget.globalName,
        target: primaryNonSsrTarget.target,
        conditions: primaryNonSsrTarget.conditions,
        sourcemap: primaryNonSsrTarget.sourcemap,
        minify: userConfig.build?.minify,
        isRolldown,
      });
      const nodeEnv = env.mode === 'development' ? 'development' : 'production';
      const userWithOxc = userConfig as UserConfig & { oxc?: unknown };
      const jsxConfig =
        primaryNonSsrTarget.kind === 'email'
          ? isRolldown
            ? !userWithOxc.oxc
              ? { oxc: { jsx: { runtime: 'automatic' as const, development: nodeEnv === 'development' } } }
              : {}
            : !userConfig.esbuild
              ? { esbuild: { jsx: 'automatic' as const, jsxDev: nodeEnv === 'development' } }
              : {}
          : {};

      return {
        resolve: {
          conditions: primaryNonSsrTarget.conditions,
        },
        define: {
          'process.env.NODE_ENV': JSON.stringify(nodeEnv),
          ...(primaryNonSsrTarget.define ?? {}),
        },
        ...jsxConfig,
        ssr,
        build: { ...ssrBuildOptions, outDir: staging.stageDir, emptyOutDir: false },
      } as UserConfig;
    },
    configResolved(config) {
      resolvedConfig = config;
    },
    transformIndexHtml: {
      order: 'pre',
      handler(html) {
        if (!ssrTarget || skipInTest) return;
        if (hasModuleEntryScript(html)) return;
        const root = getRoot();
        if (ssrTarget.clientEntryOption !== undefined) {
          const clientAbs = path.resolve(root, ssrTarget.clientEntryOption);
          if (!fs.existsSync(clientAbs)) {
            throw new Error(`pbssr: ssr.clientEntry is missing: ${clientAbs}`);
          }
          const rel = path.relative(root, clientAbs).split(path.sep).join('/');
          if (rel.startsWith('..') || path.isAbsolute(rel)) {
            throw new Error(`pbssr: ssr.clientEntry must be inside Vite root (${root}), got ${clientAbs}`);
          }
          return injectModuleScript(html, `/${rel}`);
        }
        if (ssrTarget.adapter?.clientEntry) {
          return injectModuleScript(html, ADAPTER_CLIENT_ENTRY_URL);
        }
        return;
      },
    },
    async resolveId(id, importer, opts) {
      if (!resolvedConfig || resolvedConfig.command !== 'serve') return null;
      if ((resolved.dev.mode ?? 'node') !== 'node') return null;
      if (!ssrTarget || !opts?.ssr) return null;
      const support = getNodeDevSupport();
      return support ? support.resolveId.call(this, id, importer, opts) : null;
    },
    load(id) {
      if (!resolvedConfig || resolvedConfig.command !== 'serve') return null;
      if ((resolved.dev.mode ?? 'node') !== 'node') return null;
      if (!ssrTarget) return null;
      const support = getNodeDevSupport();
      return support ? support.load(id) : null;
    },
    async transform(code, id, opts) {
      if (!resolvedConfig || resolvedConfig.command !== 'serve') return null;
      if ((resolved.dev.mode ?? 'node') !== 'node') return null;
      if (!ssrTarget || !opts?.ssr) return null;
      const support = getNodeDevSupport();
      if (support?.transform) {
        await support.transform.call(this, code, id, opts);
      }
      return null;
    },
    async configureServer(server) {
      if (emailTarget) {
        configureEmailPreviewServer(server, emailTarget, resolved);
      }
      if (ssrTarget) {
        await configureSsrDevServer(server, {
          target: ssrTarget,
          dev: resolved.dev,
          resolved,
          rootOutDir,
          getResolvedConfig: () => resolvedConfig,
        });
      }
    },
    buildEnd(error) {
      if (error) {
        cleanupPrimaryStaging();
        buildPhase = { kind: 'idle' };
      }
    },
    writeBundle() {
      if (!resolvedConfig || resolvedConfig.command !== 'build' || skipInTest) {
        return;
      }
      if (ssrTarget) {
        if (!resolvedConfig.build.ssr && buildPhase.kind === 'idle') {
          buildPhase = { kind: 'clientWritten' };
        }
        return;
      }
      if (buildPhase.kind === 'primaryStaged') {
        buildPhase = {
          kind: 'primaryWritten',
          target: buildPhase.target,
          staging: buildPhase.staging,
        };
      }
    },
    async closeBundle(error) {
      if (error) {
        cleanupPrimaryStaging();
        buildPhase = { kind: 'idle' };
        return;
      }
      if (!resolvedConfig || resolvedConfig.command !== 'build' || buildPhase.kind === 'publishing') {
        return;
      }
      if (ssrTarget && resolvedConfig.build.ssr) {
        return;
      }
      if (skipInTest) {
        cleanupPrimaryStaging();
        buildPhase = { kind: 'idle' };
        return;
      }

      if (!layout) {
        layout = validateTargetLayout(resolved, resolvedConfig.root, rootOutDir);
      }

      if (ssrTarget) {
        if (buildPhase.kind !== 'clientWritten') {
          return;
        }
        buildPhase = { kind: 'publishing' };
        try {
          await buildAndPublishAllTargets({
            resolvedConfig,
            resolved,
            layout,
          });
        } finally {
          buildPhase = { kind: 'idle' };
        }
        return;
      }

      if (!primaryNonSsrTarget || buildPhase.kind !== 'primaryWritten') {
        cleanupPrimaryStaging();
        return;
      }
      const primary = { target: buildPhase.target, staging: buildPhase.staging };
      buildPhase = { kind: 'publishing' };
      try {
        await buildAndPublishPrimaryTarget({
          resolvedConfig,
          resolved,
          layout,
          primary,
        });
      } finally {
        buildPhase = { kind: 'idle' };
      }
    },
  };

  const plugins: Plugin[] = [];
  if (ssrTarget && !skipInTest) {
    const adapterVirtualPlugin = createAdapterVirtualPlugin(ssrTarget, getRoot);
    if (adapterVirtualPlugin) {
      plugins.push(adapterVirtualPlugin);
    }
    if (ssrTarget.enforceBoundaries) {
      plugins.push(createImportBoundaryGuardPlugin({ role: 'client', root: getRoot }));
      plugins.push(
        createBoundaryGuardPlugin('client', {
          nativeModules: new Set(ssrTarget.nativeModules.keys()),
          root: getRoot,
        }),
      );
    }
  }
  if (primaryNonSsrTarget && !skipInTest) {
    plugins.push(
      ...createGojaSupportPlugins({
        root: getRoot,
        polyfills: primaryNonSsrTarget.polyfills,
        nativeModules: primaryNonSsrTarget.nativeModules,
        clientOnlyPackages: primaryNonSsrTarget.clientOnlyPackages,
        clientStubs: primaryNonSsrTarget.clientStubs,
        enforceBoundaries: primaryNonSsrTarget.enforceBoundaries,
      }),
    );
    if (primaryNonSsrTarget.freshPluginsFactory) {
      try {
        plugins.push(...flattenSyncPlugins(primaryNonSsrTarget.freshPluginsFactory()));
      } catch {
        // Plugin factories that require async resolution are handled in the
        // sub-build path; surface errors during config resolution instead.
      }
    }
  }
  plugins.push(mainPlugin);
  return plugins;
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
 * for `pbssr({ ssr: { clientStubs } })`.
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
 * Spread into `pbssr({ defaults: { clientStubs: ... } })` is intentionally
 * disallowed; pass it per target: `pbssr({ ssr: { clientStubs: { ...nodeStreamStubs() } } })`.
 */
export function nodeStreamStubs(options: NodeStreamStubOptions = {}): Record<string, string> {
  const source = createNodeStreamStubSource(options);
  return {
    'node:stream': source,
    stream: source,
  };
}

export default pbssr;
