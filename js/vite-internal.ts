import crypto from 'node:crypto';
import fs from 'node:fs';
import { builtinModules } from 'node:module';
import path from 'node:path';
import * as vite from 'vite';
import type { BuildOptions, Plugin, PluginOption, ResolvedConfig } from 'vite';
import {
  atomicWriteFile,
  createGojaStageDir,
  PBSSR_GENERATIONS_DIR,
  publishStagedGojaRevision,
  type PublishStagedGojaRevisionOptions,
} from './build-generation.js';
import { createCompatibilityError, createImportChainTracker } from './diagnostics.js';

export const DEFAULT_ENTRY_CANDIDATES = [
  'src/entry-server.tsx',
  'src/entry-server.ts',
  'src/entry-server.jsx',
  'src/entry-server.js',
] as const;

export const DEFAULT_LIBRARY_ENTRY_CANDIDATES = [
  'src/entry-library.tsx',
  'src/entry-library.ts',
  'src/entry-library.jsx',
  'src/entry-library.js',
] as const;

export const DEFAULT_EXCLUDE_PLUGINS: Array<string | RegExp> = [/^pbssr/, /^vite-plugin-pwa/];

export const DEFAULT_CONDITIONS = ['worker', 'browser', 'module', 'import', 'default'];

export const PBSSR_CLIENT_STUB_CALLED = 'PBSSR_CLIENT_STUB_CALLED';
export const PBSSR_NATIVE_MODULE_UNAVAILABLE = 'PBSSR_NATIVE_MODULE_UNAVAILABLE';

const STUB_PREFIX = '\0pbssr-stub:';
const POLYFILL_PREFIX = '\0pbssr-polyfill:';
const NATIVE_BRIDGE_PREFIX = '\0pbssr-native:';
const NATIVE_DEV_SHIM_PREFIX = '\0pbssr-native-dev-shim:';
const NATIVE_DEV_MISSING_PREFIX = '\0pbssr-native-dev-missing:';

const INTERNAL_DEV_PREFIX = /^\/(?:api\/|_\/|@|src\/|node_modules\/|__vite|__emails(?:\/|$))/;
const CLIENT_FORBIDDEN_MODULES = new Set([
  '@nedpals/pbssr/server',
  '@nedpals/pbssr/react-server',
  '@nedpals/pbssr/vite',
  '@nedpals/pbssr/email',
  'server-only',
]);
const NODE_BUILTINS = new Set(
  builtinModules.flatMap((mod) => (mod.startsWith('node:') ? [mod, mod.slice(5)] : [mod, `node:${mod}`])),
);
const NODEJS_POLYFILL_MODULES = new Set(['buffer', 'util', 'url']);
const FILE_OS_BUILTINS = new Set([
  'child_process',
  'cluster',
  'dgram',
  'dns',
  'dns/promises',
  'fs',
  'fs/promises',
  'inspector',
  'module',
  'net',
  'os',
  'path',
  'path/posix',
  'path/win32',
  'perf_hooks',
  'readline',
  'repl',
  'tls',
  'tty',
  'v8',
  'vm',
  'worker_threads',
  'zlib',
]);

const JS_IDENTIFIER_RE = /^[A-Za-z_$][A-Za-z0-9_$]*$/;
const RESERVED_EXPORT_NAMES = new Set([
  'await', 'break', 'case', 'catch', 'class', 'const', 'continue', 'debugger',
  'default', 'delete', 'do', 'else', 'enum', 'export', 'extends', 'false',
  'finally', 'for', 'function', 'if', 'import', 'in', 'instanceof', 'new',
  'null', 'return', 'super', 'switch', 'this', 'throw', 'true', 'try',
  'typeof', 'var', 'void', 'while', 'with', 'yield',
]);


export type DevFetchHandler = (
  request: Request,
  context: { template: string },
) => Response | Promise<Response>;

export interface ClientStubOptions {
  /**
   * Named exports exposed on the stub module. Each export throws an explicit
   * `PBSSR_CLIENT_STUB_CALLED` error if invoked, constructed, or property-accessed at runtime.
   */
  exports?: string[];
  /**
   * Optional explanation appended to the fail-fast runtime error message.
   */
  reason?: string;
}

export type ClientStubEntry = string | ClientStubOptions;

export type PolyfillSpec = string | { path?: string; source?: string };

export interface NormalizedPolyfill {
  path?: string;
  source?: string;
}

export interface NativeModuleConfig {
  /**
   * Named exports bridged from `globalThis.require(id)` in the Goja bundle.
   * Each export is verified at bundle initialization so missing exports fail fast.
   */
  exports?: string[];
  /**
   * Inline ESM dev shim used ONLY in fast Node dev mode (`dev.mode: 'node'`).
   * Mutually exclusive with `devShimPath`.
   */
  devShim?: string;
  /**
   * File path (relative to Vite root or absolute) to a dev shim module used ONLY
   * in fast Node dev mode (`dev.mode: 'node'`). Mutually exclusive with `devShim`.
   */
  devShimPath?: string;
  /**
   * Optional human-readable description included in missing-capability error messages.
   */
  description?: string;
}

export type NativeModuleSpec = true | string[] | NativeModuleConfig;

export interface NormalizedNativeModule {
  specifier: string;
  exports: string[];
  devShim?: string;
  devShimPath?: string;
  description?: string;
}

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

function validateExportName(pluginName: string, specifier: string, name: string): void {
  if (typeof name !== 'string' || !JS_IDENTIFIER_RE.test(name) || RESERVED_EXPORT_NAMES.has(name)) {
    throw new Error(
      `${pluginName}: invalid export name ${JSON.stringify(name)} for module ${JSON.stringify(specifier)} (expected a valid non-reserved JS identifier)`,
    );
  }
}

export function normalizeNativeModules(
  pluginName: string,
  raw?: Record<string, NativeModuleSpec>,
): Map<string, NormalizedNativeModule> {
  const result = new Map<string, NormalizedNativeModule>();
  if (!raw) return result;

  for (const [specifier, spec] of Object.entries(raw)) {
    if (!specifier || specifier.trim() !== specifier) {
      throw new Error(`${pluginName}: nativeModules specifier must be a non-empty trimmed string, got ${JSON.stringify(specifier)}`);
    }
    if (spec === true) {
      result.set(specifier, { specifier, exports: [] });
      continue;
    }
    if (Array.isArray(spec)) {
      const seen = new Set<string>();
      const exports: string[] = [];
      for (const name of spec) {
        validateExportName(pluginName, specifier, name);
        if (!seen.has(name)) {
          seen.add(name);
          exports.push(name);
        }
      }
      result.set(specifier, { specifier, exports });
      continue;
    }
    if (!spec || typeof spec !== 'object') {
      throw new Error(
        `${pluginName}: invalid nativeModules entry for ${JSON.stringify(specifier)} (expected true, string[], or { exports?, devShim?, devShimPath? })`,
      );
    }
    if (spec.devShim !== undefined && spec.devShimPath !== undefined) {
      throw new Error(
        `${pluginName}: nativeModules[${JSON.stringify(specifier)}] cannot specify both devShim and devShimPath`,
      );
    }
    if (spec.devShimPath !== undefined && (typeof spec.devShimPath !== 'string' || spec.devShimPath.trim() === '')) {
      throw new Error(
        `${pluginName}: nativeModules[${JSON.stringify(specifier)}].devShimPath must be a non-empty path string`,
      );
    }
    if (spec.devShim !== undefined && typeof spec.devShim !== 'string') {
      throw new Error(
        `${pluginName}: nativeModules[${JSON.stringify(specifier)}].devShim must be a string`,
      );
    }
    const exports: string[] = [];
    const seen = new Set<string>();
    for (const name of spec.exports ?? []) {
      validateExportName(pluginName, specifier, name);
      if (!seen.has(name)) {
        seen.add(name);
        exports.push(name);
      }
    }
    result.set(specifier, {
      specifier,
      exports,
      devShim: spec.devShim,
      devShimPath: spec.devShimPath,
      description: spec.description,
    });
  }
  return result;
}

export function normalizePolyfills(
  pluginName: string,
  raw?: Record<string, PolyfillSpec>,
): Map<string, NormalizedPolyfill> {
  const result = new Map<string, NormalizedPolyfill>();
  if (!raw) return result;

  for (const [specifier, spec] of Object.entries(raw)) {
    if (!specifier || specifier.trim() !== specifier) {
      throw new Error(`${pluginName}: polyfills specifier must be a non-empty trimmed string, got ${JSON.stringify(specifier)}`);
    }
    if (typeof spec === 'string') {
      if (spec.trim() === '') {
        throw new Error(`${pluginName}: polyfills[${JSON.stringify(specifier)}] path must be a non-empty string`);
      }
      result.set(specifier, { path: spec });
      continue;
    }
    if (!spec || typeof spec !== 'object') {
      throw new Error(
        `${pluginName}: polyfills[${JSON.stringify(specifier)}] must be a module path string or { path } / { source }`,
      );
    }
    const hasPath = spec.path !== undefined;
    const hasSource = spec.source !== undefined;
    if (hasPath === hasSource) {
      throw new Error(
        `${pluginName}: polyfills[${JSON.stringify(specifier)}] must set exactly one of "path" or "source"`,
      );
    }
    if (hasPath && (typeof spec.path !== 'string' || spec.path.trim() === '')) {
      throw new Error(`${pluginName}: polyfills[${JSON.stringify(specifier)}].path must be a non-empty string`);
    }
    if (hasSource && typeof spec.source !== 'string') {
      throw new Error(`${pluginName}: polyfills[${JSON.stringify(specifier)}].source must be a string`);
    }
    result.set(specifier, hasPath ? { path: spec.path } : { source: spec.source });
  }
  return result;
}

export function validateClientStubs(
  pluginName: string,
  clientStubs?: Record<string, ClientStubEntry>,
): void {
  if (!clientStubs) return;
  for (const [specifier, entry] of Object.entries(clientStubs)) {
    if (typeof entry === 'string') continue;
    if (!entry || typeof entry !== 'object') {
      throw new Error(
        `${pluginName}: clientStubs[${JSON.stringify(specifier)}] must be an ESM source string or { exports?, reason? }`,
      );
    }
    for (const name of entry.exports ?? []) {
      validateExportName(pluginName, specifier, name);
    }
  }
}

/**
 * Generate ES2020-compatible ESM source for a fail-fast stub module that throws an
 * explicit `PBSSR_CLIENT_STUB_CALLED` error if accessed, called, or constructed at runtime.
 */
export function createFailFastStubSource(specifier: string, options: ClientStubOptions = {}): string {
  const exportsList: string[] = [];
  const seen = new Set<string>();
  for (const name of options.exports ?? []) {
    validateExportName('pbssr', specifier, name);
    if (!seen.has(name)) {
      seen.add(name);
      exportsList.push(name);
    }
  }
  const extraReason = options.reason?.trim() ? ` ${options.reason.trim()}` : '';
  const reasonSuffix = JSON.stringify(
    '. Guard browser-only code with `typeof window !== "undefined"` or move it to client effects; if runtime execution is required in Goja, provide a compatible polyfill instead of a stub.' +
      extraReason,
  );
  const specLiteral = JSON.stringify(specifier);

  const lines = [
    `const __SPEC = ${specLiteral};`,
    `const __SUFFIX = ${reasonSuffix};`,
    'function __pbssrStubThrow(member) {',
    '  const label = member ? __SPEC + "." + member : __SPEC;',
    '  const err = new Error("pbssr: client-only stub \\"" + label + "\\" cannot be called during SSR" + __SUFFIX);',
    `  err.code = ${JSON.stringify(PBSSR_CLIENT_STUB_CALLED)};`,
    '  throw err;',
    '}',
  ];

  if (exportsList.length > 0) {
    lines.push(
      'function __pbssrStubFn(member) {',
      '  const fn = function() { __pbssrStubThrow(member); };',
      '  return new Proxy(fn, {',
      '    get(_target, prop) {',
      '      if (prop === "__esModule" || prop === "then" || prop === "prototype" || typeof prop === "symbol") return undefined;',
      '      __pbssrStubThrow(member + "." + String(prop));',
      '    },',
      '    apply() { __pbssrStubThrow(member); },',
      '    construct() { __pbssrStubThrow(member); },',
      '  });',
      '}',
    );
    for (const name of exportsList) {
      lines.push(`export const ${name} = __pbssrStubFn(${JSON.stringify(name)});`);
    }
  }

  lines.push(
    'const __defaultExport = new Proxy({}, {',
    '  get(_target, prop) {',
    '    if (prop === "__esModule" || prop === "then" || typeof prop === "symbol") return undefined;',
    '    __pbssrStubThrow(String(prop));',
    '  },',
    '});',
    'export default __defaultExport;',
  );

  return lines.join('\n');
}

function findCustomStub(specifier: string, clientStubs: Record<string, ClientStubEntry>): ClientStubEntry | undefined {
  if (Object.prototype.hasOwnProperty.call(clientStubs, specifier)) {
    return clientStubs[specifier];
  }
  for (const [key, entry] of Object.entries(clientStubs)) {
    if (specifier.startsWith(`${key}/`)) {
      return entry;
    }
  }
  return undefined;
}

export function isServerOnlyModuleFile(value: string): boolean {
  const clean = value.split('?', 1)[0] ?? value;
  const base = clean.split(/[\\/]/).pop() ?? clean;
  return /\.server(?:\.[^\\/]+)?$/i.test(base);
}

export function isClientOnlyModuleFile(value: string): boolean {
  const clean = value.split('?', 1)[0] ?? value;
  const base = clean.split(/[\\/]/).pop() ?? clean;
  return /\.client(?:\.[^\\/]+)?$/i.test(base);
}

function nodeBuiltinFixes(cleanId: string, bareId: string): string[] {
  const fixes: string[] = [];
  if (bareId === 'stream') {
    fixes.push(
      'For unused node:stream barrel imports, spread nodeStreamStubs() from "@nedpals/pbssr/vite" into ssr.clientStubs. If Node streams execute at runtime, alias "node:stream" to "readable-stream" via ssr.polyfills.',
    );
  } else if (NODEJS_POLYFILL_MODULES.has(bareId)) {
    fixes.push(`Use "pbssr/nodejs" instead of "${cleanId}" for buffer, util, or url support.`);
  } else if (FILE_OS_BUILTINS.has(bareId)) {
    fixes.push(
      'Move file system, path, OS, or subprocess work to your Go backend and pass results through the render context or an in-process fetch() route.',
    );
  } else if (bareId === 'crypto') {
    fixes.push('Use Web Crypto (crypto.subtle) in the runtime or move Node cryptography work to your Go backend.');
  } else if (bareId === 'http' || bareId === 'https' || bareId === 'http2') {
    fixes.push('Use fetch() with explicit host grants instead of Node HTTP clients, or move network work to your Go backend.');
  }
  fixes.push(
    'Remove the Node dependency, provide a compatible implementation via ssr.polyfills, or stub unreachable imports with clientOnlyPackages/clientStubs.',
  );
  return fixes;
}

/**
 * Create a resolveId guard plugin that enforces import boundaries:
 * - `client`: rejects server/build-only entrypoints, `.server.*` files, and native modules in browser code.
 * - `ssr`: rejects unstubbed Node.js built-in modules, `.client.*` files, and undeclared `app:*` native imports in Goja bundles.
 *
 * The guard records static import relationships and formats every compatibility
 * error with a project-relative import chain, reason, and suggested fixes.
 */
export function createBoundaryGuardPlugin(
  mode: 'client' | 'ssr',
  options?: { nativeModules?: ReadonlySet<string>; root?: string | (() => string) },
): Plugin {
  const nativeSpecifiers = options?.nativeModules;
  const tracker = createImportChainTracker({ root: options?.root });
  return {
    name: `pbssr-boundary-guard-${mode}`,
    enforce: 'pre',
    resolveId(id, importer, opts) {
      if (id.startsWith('\0')) return null;
      const cleanId = id.split('?', 1)[0] ?? id;
      const fromSuffix = importer ? ` (imported from ${tracker.display(importer)})` : '';
      const chain = () => tracker.chainFor(tracker.displayTarget(cleanId, importer), importer);

      if (mode === 'client') {
        if (opts?.ssr) return null;
        if (isServerOnlyModuleFile(cleanId)) {
          throw createCompatibilityError({
            headline: `pbssr: cannot import server-only .server.* module "${cleanId}" in browser client code${fromSuffix}.`,
            chain: chain(),
            why: 'Server-only .server.* modules are excluded from the browser build and would leak server code or break bundling.',
            fixes: [
              'Move server logic out of the browser graph or keep it behind a server-only entry.',
              'Pass serializable data from the server entry instead of importing server modules from client code.',
            ],
          });
        }
        if (CLIENT_FORBIDDEN_MODULES.has(cleanId)) {
          throw createCompatibilityError({
            headline: `pbssr: cannot import server-only module "${cleanId}" in browser code${fromSuffix}.`,
            chain: chain(),
            why: 'This module only runs in the server or Goja runtime and is not available in the browser client graph.',
            fixes: [
              'Move server logic to src/entry-server.* or a server-only module.',
              'Pass serializable data to the client instead of importing server-only APIs.',
            ],
          });
        }
        if (cleanId.startsWith('app:') || (nativeSpecifiers && nativeSpecifiers.has(cleanId))) {
          throw createCompatibilityError({
            headline: `pbssr: cannot import native module "${cleanId}" in browser code${fromSuffix}.`,
            chain: chain(),
            why: 'Native modules are only available in the server/Goja runtime.',
            fixes: [
              'Keep native imports in server code and pass serializable data to the browser.',
              'Remove the native import from client-reachable modules.',
            ],
          });
        }
        tracker.recordCandidates(cleanId, undefined, importer);
        return null;
      }

      if (isClientOnlyModuleFile(cleanId)) {
        throw createCompatibilityError({
          headline: `pbssr: cannot import client-only .client.* module "${cleanId}" in a server/email/library graph${fromSuffix}.`,
          chain: chain(),
          why: 'Browser-only .client.* modules are not part of the server, email, or library graph and depend on browser globals that Goja does not provide.',
          fixes: [
            'Move browser-only code to a client entry or an effect; .client.* modules are only available to the browser build.',
            'If the import only supplies types or dead code, remove it, or stub the package with clientOnlyPackages/clientStubs and provide a server implementation via ssr.polyfills.',
          ],
        });
      }

      if (cleanId.startsWith('app:')) {
        throw createCompatibilityError({
          headline: `pbssr: undeclared native import "${cleanId}"${fromSuffix}.`,
          chain: chain(),
          why: 'app:* specifiers must be declared so PBSSR can bridge them to your Go host instead of trying to bundle them.',
          fixes: [
            `Declare "${cleanId}" in ssr.nativeModules (or nativeModules) and register it in nodejs.Options.NativeModules.`,
            `For dev.mode: 'node', add devShim or devShimPath to the "${cleanId}" nativeModules entry.`,
          ],
        });
      }

      if (cleanId.startsWith('node:') || NODE_BUILTINS.has(cleanId)) {
        const bareId = cleanId.startsWith('node:') ? cleanId.slice(5) : cleanId;
        throw createCompatibilityError({
          headline: `pbssr: Goja SSR runtime does not include Node.js built-in "${cleanId}"${fromSuffix}.`,
          chain: chain(),
          why: 'Goja does not include Node.js built-in modules. Production SSR bundles execute inside your Go process without a Node.js runtime.',
          fixes: nodeBuiltinFixes(cleanId, bareId),
        });
      }

      tracker.recordCandidates(cleanId, undefined, importer);
      return null;
    },
  };
}

/**
 * Static `.server.*` / `.client.*` import-boundary guard with transitive import
 * chains. It resolves imports through Vite so extensionless imports and
 * statically analyzable dynamic imports are checked before bundling. This is a
 * build-time static check, not a runtime sandbox for arbitrary JavaScript.
 */
export function createImportBoundaryGuardPlugin(options: {
  role: 'client' | 'ssr';
  root?: string | (() => string);
}): Plugin {
  const role = options.role;
  const tracker = createImportChainTracker({ root: options.root });
  const normalize = (id: string) => id.split('?', 1)[0] ?? id;
  const forbidden = (id: string) => (role === 'client' ? isServerOnlyModuleFile(id) : isClientOnlyModuleFile(id));

  const fail = (target: string | undefined, importer: string | undefined): never => {
    const label = target ? tracker.displayTarget(target, importer) : '<unknown>';
    const chain = tracker.chainFor(label, importer);
    const kind = role === 'client' ? 'server-only .server.* module' : 'client-only .client.* module';
    const graph = role === 'client' ? 'browser client graph' : 'server/email/library graph';
    const why = role === 'client'
      ? 'Server-only .server.* modules are excluded from the browser build and would leak server code or break bundling.'
      : 'Browser-only .client.* modules are not part of the server, email, or library graph and depend on browser globals that Goja does not provide.';
    const fixes = role === 'client'
      ? [
          'Move the server import out of client-reachable code or pass serializable data from the server entry.',
          'Keep server logic in src/entry-server.* or a server-only module.',
        ]
      : [
          'Move browser-only code into a client entry or an effect; .client.* modules are only allowed in browser builds.',
          'If the import only supplies types or dead code, remove it, or stub the package with clientOnlyPackages/clientStubs and provide a server implementation via ssr.polyfills.',
        ];
    throw createCompatibilityError({
      headline: `pbssr: import boundary violation: cannot import ${kind} "${label}" into the ${graph}. Import chain: ${chain.join(' -> ')}.`,
      chain,
      includeChainLine: false,
      why,
      fixes,
    });
  };

  return {
    name: `pbssr-import-boundary-${role}`,
    enforce: 'pre',
    async resolveId(id, importer, opts) {
      if (id.startsWith('\0')) return null;
      if (role === 'client' && opts?.ssr) return null;
      const cleanId = normalize(id);
      if (forbidden(cleanId)) {
        fail(cleanId, importer);
      }
      let resolvedId: string | undefined;
      const resolveHook = (this as { resolve?: (id: string, importer?: string, options?: { skipSelf?: boolean }) => Promise<{ id: string } | null> } | undefined)?.resolve;
      if (importer && typeof resolveHook === 'function') {
        try {
          const result = await resolveHook.call(this, id, importer, { skipSelf: true });
          resolvedId = result?.id;
        } catch {
          // Let Vite report unresolved imports through its normal pipeline.
        }
      }
      if (resolvedId && forbidden(resolvedId)) {
        fail(resolvedId, importer ?? cleanId);
      }
      tracker.recordCandidates(cleanId, resolvedId, importer);
      return null;
    },
    load(id, opts?: { ssr?: boolean }) {
      const envName = (this as { environment?: { name?: string } } | undefined)?.environment?.name;
      if (role === 'client' && (opts?.ssr || envName === 'ssr')) return null;
      if (forbidden(id)) {
        fail(id, tracker.importerFor(normalize(id)));
      }
      return null;
    },
  };
}

/**
 * Create a pre-resolve plugin that maps explicit compatible polyfills in the SSR/library build.
 */
export function createPolyfillPlugin(
  polyfills: ReadonlyMap<string, NormalizedPolyfill>,
  root: string | (() => string),
): Plugin {
  const resolveRoot = () => (typeof root === 'function' ? root() : root);
  return {
    name: 'pbssr-polyfill',
    enforce: 'pre',
    async resolveId(id, importer) {
      if (id.startsWith('\0')) return null;
      const cleanId = id.split('?', 1)[0] ?? id;
      const entry = polyfills.get(cleanId);
      if (!entry) return null;

      if (entry.source !== undefined) {
        return `${POLYFILL_PREFIX}${cleanId}`;
      }
      if (entry.path !== undefined) {
        if (entry.path.startsWith('.') || path.isAbsolute(entry.path)) {
          const absPath = path.resolve(resolveRoot(), entry.path);
          const resolved = await this.resolve(absPath, importer, { skipSelf: true });
          return resolved ?? absPath;
        }
        const resolved = await this.resolve(entry.path, importer, { skipSelf: true });
        if (resolved) return resolved;
        throw new Error(
          `pbssr: could not resolve polyfill target ${JSON.stringify(entry.path)} for specifier ${JSON.stringify(cleanId)}`,
        );
      }
      return null;
    },
    load(id) {
      if (!id.startsWith(POLYFILL_PREFIX)) return null;
      const specifier = id.slice(POLYFILL_PREFIX.length);
      return polyfills.get(specifier)?.source ?? null;
    },
  };
}

/**
 * Generate the virtual Goja CJS `require()` bridge module for a declared native module.
 */
export function createNativeModuleBridgeSource(mod: NormalizedNativeModule): string {
  const idLiteral = JSON.stringify(mod.specifier);
  const descNote = mod.description?.trim() ? ` (${mod.description.trim()})` : '';
  const exportLines = mod.exports.map(
    (name) =>
      `export const ${name} = __mod[${JSON.stringify(name)}];\n` +
      `if (typeof ${name} === 'undefined') {\n` +
      `  const err = new Error('pbssr: native module ' + ${idLiteral} + ' is missing required export ' + ${JSON.stringify(name)});\n` +
      `  err.code = ${JSON.stringify(PBSSR_NATIVE_MODULE_UNAVAILABLE)};\n` +
      `  throw err;\n` +
      `}`,
  );

  return [
    `const __hostRequire = typeof globalThis !== 'undefined' ? globalThis.require : undefined;`,
    `if (typeof __hostRequire !== 'function') {`,
    `  const err = new Error('pbssr: native module ' + ${idLiteral} + ${JSON.stringify(descNote)} + ' requires pbssr/nodejs with require() enabled');`,
    `  err.code = ${JSON.stringify(PBSSR_NATIVE_MODULE_UNAVAILABLE)};`,
    `  throw err;`,
    `}`,
    `let __mod;`,
    `try {`,
    `  __mod = __hostRequire(${idLiteral});`,
    `} catch (cause) {`,
    `  const detail = cause && typeof cause.message === 'string' ? cause.message : String(cause);`,
    `  const err = new Error('pbssr: native module ' + ${idLiteral} + ' is not registered on this runtime: ' + detail);`,
    `  err.code = ${JSON.stringify(PBSSR_NATIVE_MODULE_UNAVAILABLE)};`,
    `  throw err;`,
    `}`,
    `if (!__mod || (typeof __mod !== 'object' && typeof __mod !== 'function')) {`,
    `  const err = new Error('pbssr: native module ' + ${idLiteral} + ' returned an invalid exports object');`,
    `  err.code = ${JSON.stringify(PBSSR_NATIVE_MODULE_UNAVAILABLE)};`,
    `  throw err;`,
    `}`,
    ...exportLines,
    `export default __mod;`,
  ].join('\n');
}

/**
 * Generate a fail-fast module for fast Node dev mode when a native module has no dev shim.
 */
export function createNativeDevMissingSource(mod: NormalizedNativeModule): string {
  const idLiteral = JSON.stringify(mod.specifier);
  const descNote = mod.description?.trim() ? ` (${mod.description.trim()})` : '';
  const msg = JSON.stringify(
    `pbssr: native module "${mod.specifier}"${descNote} is not available in fast Node dev mode because no dev shim is configured. ` +
      `Configure ssr.nativeModules[${idLiteral}].devShim or devShimPath, or switch to pbssr({ dev: { mode: "native" } }) to run against real Goja.`,
  );
  const exportLines = mod.exports.map((name) => `export const ${name} = undefined;`);
  return [
    `const __err = new Error(${msg});`,
    `__err.code = ${JSON.stringify(PBSSR_NATIVE_MODULE_UNAVAILABLE)};`,
    `throw __err;`,
    ...exportLines,
    `export default undefined;`,
  ].join('\n');
}

/**
 * Create a pre-resolve plugin that bridges declared native Goja modules to
 * `globalThis.require(id)` during Goja builds, or wires explicit dev shims /
 * fail-fast diagnostics during fast Node dev mode.
 */
export function createNativeModuleBridgePlugin(
  nativeModules: ReadonlyMap<string, NormalizedNativeModule>,
  mode: 'goja' | 'node-dev',
  root: string | (() => string),
): Plugin {
  const resolveRoot = () => (typeof root === 'function' ? root() : root);
  return {
    name: `pbssr-native-bridge-${mode}`,
    enforce: 'pre',
    resolveId(id) {
      if (id.startsWith('\0')) return null;
      const cleanId = id.split('?', 1)[0] ?? id;
      const entry = nativeModules.get(cleanId);
      if (!entry) return null;

      if (mode === 'goja') {
        return `${NATIVE_BRIDGE_PREFIX}${cleanId}`;
      }
      if (entry.devShimPath !== undefined) {
        return path.resolve(resolveRoot(), entry.devShimPath);
      }
      if (entry.devShim !== undefined) {
        return `${NATIVE_DEV_SHIM_PREFIX}${cleanId}`;
      }
      return `${NATIVE_DEV_MISSING_PREFIX}${cleanId}`;
    },
    load(id) {
      if (mode === 'goja') {
        if (!id.startsWith(NATIVE_BRIDGE_PREFIX)) return null;
        const specifier = id.slice(NATIVE_BRIDGE_PREFIX.length);
        const entry = nativeModules.get(specifier);
        return entry ? createNativeModuleBridgeSource(entry) : null;
      }
      if (id.startsWith(NATIVE_DEV_SHIM_PREFIX)) {
        const specifier = id.slice(NATIVE_DEV_SHIM_PREFIX.length);
        return nativeModules.get(specifier)?.devShim ?? null;
      }
      if (id.startsWith(NATIVE_DEV_MISSING_PREFIX)) {
        const specifier = id.slice(NATIVE_DEV_MISSING_PREFIX.length);
        const entry = nativeModules.get(specifier);
        return entry ? createNativeDevMissingSource(entry) : null;
      }
      return null;
    },
  };
}

/**
 * Create a pre-resolve plugin that stubs client-only packages in the SSR build.
 * Unreachable stubs throw `PBSSR_CLIENT_STUB_CALLED` if actually accessed/called at runtime.
 */
export function createClientStubPlugin(
  patterns: Array<string | RegExp> = [],
  clientStubs: Record<string, ClientStubEntry> = {},
): Plugin {
  return {
    name: 'pbssr-client-stub',
    enforce: 'pre',
    resolveId(id) {
      if (id.startsWith('\0')) return null;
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
      const custom = findCustomStub(specifier, clientStubs);
      if (typeof custom === 'string') {
        return custom;
      }
      if (custom && typeof custom === 'object') {
        return createFailFastStubSource(specifier, custom);
      }
      return createFailFastStubSource(specifier);
    },
  };
}

function flattenPluginsSync(plugins: readonly PluginOption[]): Plugin[] {
  const flat: Plugin[] = [];
  for (const item of plugins) {
    if (!item) continue;
    if (Array.isArray(item)) {
      flat.push(...flattenPluginsSync(item));
    } else if (typeof item === 'object' && 'name' in item) {
      flat.push(item as Plugin);
    }
  }
  return flat;
}

/**
 * Asynchronously resolve and flatten a `PluginOption` tree returned by an `ssr.plugins()` factory.
 */
export async function resolvePluginOptions(input: PluginOption | PluginOption[]): Promise<Plugin[]> {
  const resolved = await input;
  if (!resolved) return [];
  if (Array.isArray(resolved)) {
    const flat: Plugin[] = [];
    for (const item of resolved) {
      flat.push(...(await resolvePluginOptions(item)));
    }
    return flat;
  }
  if (typeof resolved === 'object' && 'name' in resolved) {
    return [resolved as Plugin];
  }
  return [];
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
  return flattenPluginsSync(plugins).filter(
    (plugin) =>
      !/^(vite|native|builtin):/.test(plugin.name) &&
      !INTERNAL_VITE_PLUGINS.has(plugin.name) &&
      !matchesPattern(plugin.name, excludePlugins),
  );
}

/**
 * Resolve an entry file path from candidates if present on disk, or return undefined.
 */
export function tryResolveEntryFromCandidates(
  root: string,
  candidates: readonly string[],
  entry?: string,
): string | undefined {
  if (entry !== undefined) {
    const entryAbs = path.resolve(root, entry);
    return fs.existsSync(entryAbs) ? entryAbs : undefined;
  }

  for (const candidate of candidates) {
    const candidateAbs = path.resolve(root, candidate);
    if (fs.existsSync(candidateAbs)) {
      return candidateAbs;
    }
  }
  return undefined;
}

/**
 * Resolve the SSR entry file path if present on disk, or return undefined.
 */
export function tryResolveEntryPath(root: string, entry?: string): string | undefined {
  return tryResolveEntryFromCandidates(root, DEFAULT_ENTRY_CANDIDATES, entry);
}

/**
 * Resolve the SSR entry file path, probing default extensions if `entry` is omitted.
 */
export function resolveEntryPath(root: string, entry?: string): string {
  const resolved = tryResolveEntryPath(root, entry);
  if (resolved) return resolved;

  if (entry !== undefined) {
    throw new Error(
      `pbssr: server entry is missing: ${path.resolve(root, entry)}. Create it exporting a default fetch(request, context) handler, or update pbssr({ ssr: { entry: '...' } }) in your Vite config.`,
    );
  }

  const fallbackAbs = path.resolve(root, DEFAULT_ENTRY_CANDIDATES[0]);
  throw new Error(
    `pbssr: server entry is missing: ${fallbackAbs} (also checked ${DEFAULT_ENTRY_CANDIDATES.slice(1).join(', ')}). Create one exporting a default fetch(request, context) handler, or set pbssr({ ssr: { entry: '...' } }) in your Vite config.`,
  );
}

/**
 * Resolve the library entry file path, probing default index extensions if `entry` is omitted.
 */
export function resolveLibraryEntryPath(root: string, entry?: string): string {
  const resolved = tryResolveEntryFromCandidates(root, DEFAULT_LIBRARY_ENTRY_CANDIDATES, entry);
  if (resolved) return resolved;

  if (entry !== undefined) {
    throw new Error(
      `pbssr: library entry is missing: ${path.resolve(root, entry)}. Create it exporting your library functions, or update pbssr({ library: { entry: '...' } }) in your Vite config.`,
    );
  }

  const fallbackAbs = path.resolve(root, DEFAULT_LIBRARY_ENTRY_CANDIDATES[0]);
  throw new Error(
    `pbssr: library entry is missing: ${fallbackAbs} (also checked ${DEFAULT_LIBRARY_ENTRY_CANDIDATES.slice(1).join(', ')}). Create one exporting your library functions, or set pbssr({ library: { entry: '...' } }) in your Vite config.`,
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

/**
 * Build the ordered list of internal PBSSR support plugins for a Goja sub-build or library build.
 */
export function createGojaSupportPlugins(opts: {
  root: string | (() => string);
  polyfills?: ReadonlyMap<string, NormalizedPolyfill>;
  nativeModules?: ReadonlyMap<string, NormalizedNativeModule>;
  clientOnlyPackages?: Array<string | RegExp>;
  clientStubs?: Record<string, ClientStubEntry>;
  enforceBoundaries: boolean;
}): Plugin[] {
  const plugins: Plugin[] = [];
  if (opts.polyfills && opts.polyfills.size > 0) {
    plugins.push(createPolyfillPlugin(opts.polyfills, opts.root));
  }
  if (opts.nativeModules && opts.nativeModules.size > 0) {
    plugins.push(createNativeModuleBridgePlugin(opts.nativeModules, 'goja', opts.root));
  }
  plugins.push(createClientStubPlugin(opts.clientOnlyPackages ?? [], opts.clientStubs ?? {}));
  if (opts.enforceBoundaries) {
    plugins.push(
      createImportBoundaryGuardPlugin({ role: 'ssr', root: opts.root }),
      createBoundaryGuardPlugin('ssr', {
        nativeModules: opts.nativeModules ? new Set(opts.nativeModules.keys()) : undefined,
        root: opts.root,
      }),
    );
  }
  return plugins;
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
  clientStubs?: Record<string, ClientStubEntry>;
  polyfills?: ReadonlyMap<string, NormalizedPolyfill>;
  nativeModules?: ReadonlyMap<string, NormalizedNativeModule>;
  enforceBoundaries: boolean;
  plugins?: Plugin[];
  jsxAutomatic?: boolean;
  minify?: BuildOptions['minify'];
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
    minify: opts.minify !== undefined ? opts.minify : opts.resolvedConfig.build.minify,
    isRolldown,
  });

  const nodeEnv = opts.resolvedConfig.mode === 'development' ? 'development' : 'production';
  const jsxConfig = opts.jsxAutomatic
    ? isRolldown
      ? { oxc: { jsx: { runtime: 'automatic' as const, development: nodeEnv === 'development' } } }
      : { esbuild: { jsx: 'automatic' as const, jsxDev: nodeEnv === 'development' } }
    : opts.resolvedConfig.esbuild && typeof opts.resolvedConfig.esbuild === 'object'
      ? {
          esbuild: {
            ...opts.resolvedConfig.esbuild,
            ...(opts.resolvedConfig.esbuild.jsx === 'automatic' ? { jsxDev: nodeEnv === 'development' } : {}),
          },
        }
      : {};

  await vite.build({
    configFile: false,
    root: opts.resolvedConfig.root,
    mode: opts.resolvedConfig.mode,
    envDir: opts.resolvedConfig.envDir,
    envPrefix: opts.resolvedConfig.envPrefix,
    logLevel: opts.resolvedConfig.logLevel,
    customLogger: opts.resolvedConfig.customLogger,
    plugins: [
      ...createGojaSupportPlugins({
        root: opts.resolvedConfig.root,
        polyfills: opts.polyfills,
        nativeModules: opts.nativeModules,
        clientOnlyPackages: opts.clientOnlyPackages,
        clientStubs: opts.clientStubs,
        enforceBoundaries: opts.enforceBoundaries,
      }),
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

export { atomicWriteFile, createGojaStageDir, PBSSR_GENERATIONS_DIR, publishStagedGojaRevision };
export type { PublishStagedGojaRevisionOptions };

export interface PublishGojaBundleOptions extends BuildGojaBundleOptions {
  rootOutDirAbs: string;
  manifest?: {
    path: string;
    data: Record<string, unknown>;
  };
  prepareTemplate?: () => Promise<{ path: string; content: string } | undefined>;
}

/**
 * Build into an immutable generation directory and atomically publish the
 * complete validated revision. Failed builds never replace the current revision.
 */
export async function buildAndPublishGojaBundle(opts: PublishGojaBundleOptions): Promise<void> {
  const targetDir = path.dirname(opts.outAbs);
  const fileName = path.basename(opts.outAbs);
  const { stageDir, stagedOutAbs } = createGojaStageDir(targetDir, fileName);

  try {
    await buildGojaBundle({
      ...opts,
      outAbs: stagedOutAbs,
    });
    const template = await opts.prepareTemplate?.();
    publishStagedGojaRevision({
      rootOutDirAbs: opts.rootOutDirAbs,
      outAbs: opts.outAbs,
      stagedOutAbs,
      stageDir,
      sourcemap: opts.sourcemap,
      manifest: opts.manifest,
      template,
    });
  } finally {
    fs.rmSync(stageDir, { recursive: true, force: true });
  }
}
