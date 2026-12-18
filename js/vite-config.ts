import fs from 'node:fs';
import type { IncomingMessage } from 'node:http';
import path from 'node:path';
import type { Plugin, PluginOption } from 'vite';
import {
  type ClientStubEntry,
  type NativeModuleSpec,
  type NormalizedNativeModule,
  type NormalizedPolyfill,
  type PolyfillSpec,
  DEFAULT_CONDITIONS,
  DEFAULT_EXCLUDE_PLUGINS,
  normalizeNativeModules,
  normalizePolyfills,
  resolveEntryPath,
  tryResolveEntryFromCandidates,
  tryResolveEntryPath,
  validateClientStubs,
} from './vite-internal.js';
import { PBSSR_GENERATIONS_DIR } from './build-generation.js';

export type PbSsrTargetKind = 'ssr' | 'email' | 'library';

export const PBSSR_TARGET_KINDS: readonly PbSsrTargetKind[] = ['ssr', 'email', 'library'];

export const SSR_MANIFEST_PATH = 'server/ssr/pbssr-manifest.json';
export const EMAIL_MANIFEST_PATH = 'server/email/pbssr-manifest.json';
export const LIBRARY_MANIFEST_PATH = 'server/library/pbssr-manifest.json';

export const SSR_OUT_FILE = 'server/ssr/entry-server.cjs';
export const EMAIL_OUT_FILE = 'server/email/entry-email.cjs';
export const LIBRARY_OUT_FILE = 'server/library/entry-library.cjs';

export const DEFAULT_SSR_GLOBAL = '__PB_SSR__';
export const DEFAULT_EMAIL_GLOBAL = '__PB_EMAIL__';
export const DEFAULT_LIBRARY_GLOBAL = '__PB_LIBRARY__';

export const DEFAULT_EMAIL_ENTRY_CANDIDATES = [
  'src/entry-email.tsx',
  'src/entry-email.ts',
  'src/entry-email.jsx',
  'src/entry-email.js',
  'entry-email.tsx',
  'entry-email.ts',
  'entry-email.jsx',
  'entry-email.js',
] as const;

export const DEFAULT_LIBRARY_ENTRY_CANDIDATES = [
  'src/entry-library.tsx',
  'src/entry-library.ts',
  'src/entry-library.jsx',
  'src/entry-library.js',
] as const;

export const DEFAULT_EMAIL_STUBS: Record<string, string> = {
  prettier: 'export default {}; export async function format(s) { return s; }',
};

export type PbSsrDevMode = 'node' | 'native';

export const ADAPTER_SERVER_ENTRY_ID = 'virtual:pbssr/server-entry.ts';
export const ADAPTER_SERVER_VIRTUAL_ID = '\0pbssr:server-entry.ts';
export const ADAPTER_SERVER_DEV_URL = '/@pbssr/server-entry.ts';
export const ADAPTER_CLIENT_ENTRY_URL = '/@pbssr/client-entry.ts';
export const ADAPTER_CLIENT_VIRTUAL_ID = '\0pbssr:client-entry.ts';

export interface PbSsrAdapterContext {
  /** Absolute Vite project root directory. */
  root: string;
}

export interface PbSsrAdapter {
  /** Adapter identifier (for example `'react'`). */
  readonly name: string;
  /**
   * Generate the virtual server entry module source (ESM) exporting a Fetch
   * handler. Used only when no explicit `ssr.entry` or on-disk server entry exists.
   */
  serverEntry: (ctx: PbSsrAdapterContext) => string;
  /**
   * Optional virtual client entry module source (ESM) for browser hydration.
   * Used only when `ssr.clientEntry` is unset and `index.html` has no
   * `<script type="module" src="...">`.
   */
  clientEntry?: (ctx: PbSsrAdapterContext) => string;
}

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
  /** Published `server/ssr/pbssr-manifest.json` path. */
  manifestPath: string;
  /** Build error when `ok` is `false`. */
  error?: Error;
}

export interface PbSsrDevOptions {
  /**
   * Development SSR execution mode:
   * - `'node'` (default): fast Node SSR dev middleware via `server.ssrLoadModule`.
   * - `'native'`: production-equivalent Goja dev mode. Vite watches and rebuilds the
   *   Goja CJS bundle + private `.map` + `server/ssr/pbssr-manifest.json` using the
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
  /**
   * When true, fast Node dev SSR (`dev.mode: 'node'`) falls back to the SPA
   * shell on SSR failures and marks the response with `X-PBSSR-Runtime:
   * node-dev-fallback` and `X-PBSSR-Dev-Error: 1`. By default, failures send
   * Vite's error overlay event and return an HTTP 500 dev error page instead of
   * silently serving the SPA shell.
   * @default false
   */
  fallbackToSpa?: boolean;
}

/**
 * Options shared by every PBSSR build target. `nativeModules`, `clientStubs`,
 * and `requires` are authority-bearing: a target override replaces the value
 * from `defaults` rather than merging with it.
 */
export interface PbSsrCommonTargetOptions {
  /** ECMAScript target for the compiled Goja bundle. @default 'es2020' */
  target?: string;
  /** Resolve conditions for the Goja bundle. @default ['worker', 'browser', 'module', 'import', 'default'] */
  conditions?: string[];
  /** Emit private external sourcemaps alongside the bundle. @default true */
  sourcemap?: boolean;
  /** Extra `define` replacements. */
  define?: Record<string, string>;
  /** Browser-only packages/specifiers stubbed with fail-fast modules. @default [] */
  clientOnlyPackages?: Array<string | RegExp>;
  /**
   * Explicit stubs for unreachable client-only modules. String values provide
   * custom ESM source; `{ exports?, reason? }` generates a fail-fast stub.
   * Replaces defaults rather than merging.
   */
  clientStubs?: Record<string, ClientStubEntry>;
  /** Explicit compatible polyfill modules mapped by specifier. */
  polyfills?: Record<string, PolyfillSpec>;
  /**
   * Explicit named native Goja modules bridged to per-runtime CommonJS
   * `globalThis.require(id)` in Goja builds. Replaces defaults rather than merging.
   */
  nativeModules?: Record<string, NativeModuleSpec> | string[];
  /** Optional explicit PBSSR runtime capability IDs recorded in the target manifest. Replaces defaults. */
  requires?: string[];
  /** Allow Goja sub-builds and boundary guards to run under Vitest. @default false */
  enableInTest?: boolean;
  /**
   * Enforce static import boundaries, including the `.server.*` / `.client.*`
   * filename convention guards, server-only/native client guards, and Node.js
   * built-in guards in Goja builds. @default true
   */
  enforceBoundaries?: boolean;
  /**
   * Optional factory returning fresh plugins exclusively for this target's
   * Goja sub-build (isolated from browser client plugins).
   */
  fresh?: () => PluginOption | PluginOption[];
}

export interface PbSsrTargetEntryOptions {
  /** Entry file path, relative to Vite root or absolute. */
  entry?: string;
  /** Stable output bundle path relative to Vite `build.outDir`. */
  outFile?: string;
  /** Global variable name exposed on `globalThis` by the IIFE bundle. */
  globalName?: string;
}

export type PbSsrSsrTargetOptions = PbSsrCommonTargetOptions &
  PbSsrTargetEntryOptions & {
    /**
     * Optional framework adapter supplying default virtual server/client entries
     * when explicit `entry` / `clientEntry` or on-disk entries are omitted.
     */
    adapter?: PbSsrAdapter;
    /**
     * Explicit browser client entry path (relative to Vite root or absolute).
     * Overrides the adapter's default client entry when `index.html` does not
     * already include a `<script type="module" src="...">` tag.
     */
    clientEntry?: string;
    /**
     * Factory returning fresh Vite/Rollup plugins exclusively for the Goja SSR build.
     * When omitted, non-excluded client plugins are inherited.
     */
    plugins?: () => PluginOption | PluginOption[];
    /** Plugin names from the client build to exclude when inheriting plugins. */
    excludePlugins?: Array<string | RegExp>;
    /** Development execution configuration for the SSR target. */
    dev?: PbSsrDevOptions;
  };

export type PbSsrEmailTargetOptions = PbSsrCommonTargetOptions &
  PbSsrTargetEntryOptions & {
    /** Dev preview base path during `vite dev`. Pass `false` to disable. @default '/__emails' */
    preview?: string | false;
    /** Custom module stubs merged on top of default prettier stubs. */
    stubs?: Record<string, string>;
  };

export type PbSsrLibraryTargetOptions = PbSsrCommonTargetOptions & PbSsrTargetEntryOptions;

export interface PbSsrPluginOptions {
  /**
   * Defaults shared across enabled targets. Authority-bearing `nativeModules`
   * and `clientStubs` maps are intentionally excluded so they must be declared
   * per target rather than silently propagated.
   */
  defaults?: Omit<PbSsrCommonTargetOptions, 'nativeModules' | 'clientStubs'>;
  /** SSR web target. Omit/`false` disables it when any target key is explicit. */
  ssr?: boolean | PbSsrSsrTargetOptions;
  /** Email target. Does not require `index.html` or a browser client build. */
  email?: boolean | PbSsrEmailTargetOptions;
  /** General-purpose library target. Does not require `index.html` or a browser client build. */
  library?: boolean | PbSsrLibraryTargetOptions;
  /** Development execution configuration (SSR and email preview). */
  dev?: PbSsrDevOptions;
  /** Allow Goja sub-builds/boundary guards to run under Vitest. @default false */
  enableInTest?: boolean;
}

export interface ResolvedPbSsrTarget {
  kind: PbSsrTargetKind;
  pluginName: string;
  entryOption?: string;
  clientEntryOption?: string;
  adapter?: PbSsrAdapter;
  outFile: string;
  globalName: string;
  manifestPath: string;
  targetDir: string;
  generationsDir: string;
  target: string;
  conditions: string[];
  sourcemap: boolean;
  define?: Record<string, string>;
  clientOnlyPackages: Array<string | RegExp>;
  clientStubs: Record<string, ClientStubEntry>;
  polyfills: Map<string, NormalizedPolyfill>;
  nativeModules: Map<string, NormalizedNativeModule>;
  requires?: string[];
  enforceBoundaries: boolean;
  freshPluginsFactory?: () => PluginOption | PluginOption[];
  pluginsFactory?: () => PluginOption | PluginOption[];
  excludePlugins: Array<string | RegExp>;
  previewBase?: string;
  enableInTest: boolean;
  dev?: PbSsrDevOptions;
  // Raw target-specific options retained for layout validation.
  raw: Record<string, unknown>;
}

export interface ResolvedPbSsrConfig {
  targets: ResolvedPbSsrTarget[];
  byKind: Partial<Record<PbSsrTargetKind, ResolvedPbSsrTarget>>;
  dev: PbSsrDevOptions;
  enableInTest: boolean;
  defaults: Omit<PbSsrCommonTargetOptions, 'nativeModules' | 'clientStubs'>;
}

const CAPABILITY_ID_RE = /^[a-z][a-z0-9_-]*(?:\.[a-z][a-z0-9_-]*)+$/;
const JS_IDENTIFIER_RE = /^[A-Za-z_$][A-Za-z0-9_$]*$/;

function hasOwn(obj: object | undefined, key: string): boolean {
  return obj !== undefined && Object.prototype.hasOwnProperty.call(obj, key);
}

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

export function normalizePreviewBase(preview: string): string {
  const trimmed = preview.replace(/^\/+|\/+$/g, '');
  return trimmed ? `/${trimmed}` : '/__emails';
}

export function tryResolveEmailEntryPath(root: string, entry?: string): string | undefined {
  if (entry !== undefined) {
    const entryAbs = path.resolve(root, entry);
    return fs.existsSync(entryAbs) ? entryAbs : undefined;
  }
  return tryResolveEntryFromCandidates(root, DEFAULT_EMAIL_ENTRY_CANDIDATES);
}

export function resolveEmailEntryPath(root: string, entry?: string): string {
  const resolved = tryResolveEmailEntryPath(root, entry);
  if (resolved) return resolved;
  if (entry !== undefined) {
    throw new Error(
      `pbssr: email entry is missing: ${path.resolve(root, entry)}. Create it exporting defineEmails({ ... }), or update pbssr({ email: { entry: '...' } }) in your Vite config.`,
    );
  }
  const fallbackAbs = path.resolve(root, DEFAULT_EMAIL_ENTRY_CANDIDATES[0]);
  throw new Error(
    `pbssr: email entry is missing: ${fallbackAbs} (also checked ${DEFAULT_EMAIL_ENTRY_CANDIDATES.slice(1).join(', ')}). Create one exporting defineEmails({ ... }), or set pbssr({ email: { entry: '...' } }) in your Vite config.`,
  );
}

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

export function tryResolveSsrEntry(root: string, target: ResolvedPbSsrTarget): string | undefined {
  if (target.entryOption !== undefined) {
    return tryResolveEntryPath(root, target.entryOption);
  }
  return tryResolveEntryPath(root, undefined) ?? (target.adapter ? ADAPTER_SERVER_DEV_URL : undefined);
}

export function createAdapterVirtualPlugin(
  target: ResolvedPbSsrTarget,
  getRoot: () => string,
): Plugin | undefined {
  const adapter = target.adapter;
  if (!adapter) return undefined;
  return {
    name: 'pbssr-adapter-virtual',
    enforce: 'pre',
    resolveId(id) {
      const cleanId = (id.split('?', 1)[0] ?? id).split(path.sep).join('/');
      if (
        cleanId === ADAPTER_SERVER_ENTRY_ID ||
        cleanId === ADAPTER_SERVER_VIRTUAL_ID ||
        cleanId === ADAPTER_SERVER_DEV_URL ||
        cleanId.endsWith(`/${ADAPTER_SERVER_ENTRY_ID}`) ||
        cleanId.endsWith(ADAPTER_SERVER_DEV_URL)
      ) {
        return ADAPTER_SERVER_VIRTUAL_ID;
      }
      if (
        cleanId === ADAPTER_CLIENT_ENTRY_URL ||
        cleanId === ADAPTER_CLIENT_VIRTUAL_ID ||
        cleanId.endsWith(ADAPTER_CLIENT_ENTRY_URL)
      ) {
        return ADAPTER_CLIENT_VIRTUAL_ID;
      }
      return null;
    },
    load(id) {
      if (id === ADAPTER_SERVER_VIRTUAL_ID) {
        return adapter.serverEntry({ root: getRoot() });
      }
      if (id === ADAPTER_CLIENT_VIRTUAL_ID) {
        return adapter.clientEntry ? adapter.clientEntry({ root: getRoot() }) : null;
      }
      return null;
    },
  };
}

export function resolveTargetEntryPath(root: string, target: ResolvedPbSsrTarget): string {
  switch (target.kind) {
    case 'ssr': {
      if (target.entryOption !== undefined) {
        return resolveEntryPath(root, target.entryOption);
      }
      return tryResolveEntryPath(root, undefined) ?? (target.adapter ? ADAPTER_SERVER_ENTRY_ID : resolveEntryPath(root, undefined));
    }
    case 'email':
      return resolveEmailEntryPath(root, target.entryOption);
    case 'library':
      return resolveLibraryEntryPath(root, target.entryOption);
  }
}

export function manifestPathForKind(kind: PbSsrTargetKind): string {
  switch (kind) {
    case 'ssr':
      return SSR_MANIFEST_PATH;
    case 'email':
      return EMAIL_MANIFEST_PATH;
    case 'library':
      return LIBRARY_MANIFEST_PATH;
  }
}

export function defaultOutFileForKind(kind: PbSsrTargetKind): string {
  switch (kind) {
    case 'ssr':
      return SSR_OUT_FILE;
    case 'email':
      return EMAIL_OUT_FILE;
    case 'library':
      return LIBRARY_OUT_FILE;
  }
}

export function defaultGlobalForKind(kind: PbSsrTargetKind): string {
  switch (kind) {
    case 'ssr':
      return DEFAULT_SSR_GLOBAL;
    case 'email':
      return DEFAULT_EMAIL_GLOBAL;
    case 'library':
      return DEFAULT_LIBRARY_GLOBAL;
  }
}

function validatePortableRelativePath(label: string, value: unknown): string {
  if (typeof value !== 'string' || value.trim() === '' || value !== value.trim()) {
    throw new Error(`pbssr: ${label} must be a non-empty relative path, got ${JSON.stringify(value)}`);
  }
  if (value.includes('\\') || value.includes('\0') || path.posix.isAbsolute(value) || /^[A-Za-z]:/.test(value)) {
    throw new Error(`pbssr: ${label} must be a portable relative path without traversal, got ${JSON.stringify(value)}`);
  }
  const segments = value.split('/');
  if (segments.some((segment) => segment === '' || segment === '.' || segment === '..')) {
    throw new Error(`pbssr: ${label} must not contain empty, ".", or ".." segments, got ${JSON.stringify(value)}`);
  }
  return value;
}

function validateDefaultsObject(defaults: PbSsrPluginOptions['defaults']): void {
  if (defaults === undefined) return;
  if (defaults === null || typeof defaults !== 'object' || Array.isArray(defaults)) {
    throw new Error('pbssr: defaults must be an object');
  }
  for (const forbidden of ['nativeModules', 'clientStubs'] as const) {
    if (hasOwn(defaults, forbidden)) {
      throw new Error(
        `pbssr: defaults.${forbidden} is not allowed because ${forbidden} is authority-bearing and must be declared per target`,
      );
    }
  }
}

const REMOVED_TOP_LEVEL_OPTIONS = new Set([
  'entry',
  'outFile',
  'globalName',
  'target',
  'conditions',
  'sourcemap',
  'define',
  'clientOnlyPackages',
  'clientStubs',
  'polyfills',
  'nativeModules',
  'requires',
  'enforceBoundaries',
  'fresh',
]);

function validateTopLevelOptions(options: PbSsrPluginOptions): void {
  const allowed = new Set(['defaults', 'ssr', 'email', 'library', 'dev', 'enableInTest']);
  for (const key of Object.keys(options)) {
    if (allowed.has(key)) continue;
    if (REMOVED_TOP_LEVEL_OPTIONS.has(key)) {
      throw new Error(
        `pbssr: top-level option ${JSON.stringify(key)} was removed; configure it under the target (for example pbssr({ ssr: { ${key}: ... } })) or in defaults where allowed`,
      );
    }
    throw new Error(
      `pbssr: unknown top-level option ${JSON.stringify(key)} (supported: defaults, ssr, email, library, dev, enableInTest)`,
    );
  }
}

function enabledTargetKinds(options: PbSsrPluginOptions): PbSsrTargetKind[] {
  const explicit = options.ssr !== undefined || options.email !== undefined || options.library !== undefined;
  if (!explicit) return ['ssr'];
  const kinds: PbSsrTargetKind[] = [];
  if (options.ssr !== undefined && options.ssr !== false) kinds.push('ssr');
  if (options.email !== undefined && options.email !== false) kinds.push('email');
  if (options.library !== undefined && options.library !== false) kinds.push('library');
  if (kinds.length === 0) {
    throw new Error('pbssr: at least one build target must be enabled (ssr, email, or library)');
  }
  return kinds;
}

function rawTargetObject(kind: PbSsrTargetKind, value: unknown): Record<string, unknown> {
  if (value === true || value === undefined) return {};
  if (value === false) return {};
  if (value === null || typeof value !== 'object' || Array.isArray(value)) {
    throw new Error(`pbssr: ${kind} target options must be true or an options object`);
  }
  return value as Record<string, unknown>;
}

export function resolvePbSsrConfig(options: PbSsrPluginOptions = {}): ResolvedPbSsrConfig {
  if (options === null || typeof options !== 'object' || Array.isArray(options)) {
    throw new Error('pbssr: options must be an object');
  }
  validateTopLevelOptions(options);
  validateDefaultsObject(options.defaults);
  const kinds = enabledTargetKinds(options);
  const defaults = (options.defaults ?? {}) as Omit<PbSsrCommonTargetOptions, 'nativeModules' | 'clientStubs'>;

  const devOption = options.dev ?? (options.ssr && typeof options.ssr === 'object' ? options.ssr.dev : undefined) ?? {};
  const devMode: PbSsrDevMode = devOption.mode ?? 'node';
  if (devMode !== 'node' && devMode !== 'native') {
    throw new Error(`pbssr: invalid dev.mode ${JSON.stringify(devMode)} (expected "node" or "native")`);
  }
  const devDebounceMs = devOption.debounceMs ?? 50;
  if (!Number.isFinite(devDebounceMs) || devDebounceMs < 0) {
    throw new Error(`pbssr: dev.debounceMs must be a non-negative number, got ${JSON.stringify(devDebounceMs)}`);
  }
  if (devOption.fallbackToSpa !== undefined && typeof devOption.fallbackToSpa !== 'boolean') {
    throw new Error(`pbssr: dev.fallbackToSpa must be a boolean, got ${JSON.stringify(devOption.fallbackToSpa)}`);
  }
  const explicitTestEnable = options.enableInTest;

  const targets: ResolvedPbSsrTarget[] = [];
  for (const kind of kinds) {
    const rawValue = kind === 'ssr' ? options.ssr : kind === 'email' ? options.email : options.library;
    const raw = rawTargetObject(kind, rawValue);
    const pluginName = 'pbssr';

    if (kind === 'library' && hasOwn(raw, 'global')) {
      throw new Error('pbssr: library target does not accept the removed "global" alias; use globalName');
    }

    const rawTarget = raw as PbSsrCommonTargetOptions & PbSsrTargetEntryOptions & {
      adapter?: PbSsrAdapter;
      clientEntry?: string;
      stubs?: Record<string, string>;
      preview?: string | false;
      plugins?: () => PluginOption | PluginOption[];
      excludePlugins?: Array<string | RegExp>;
    };

    const pick = <K extends keyof PbSsrCommonTargetOptions>(key: K): PbSsrCommonTargetOptions[K] => {
      if (rawTarget[key] !== undefined) return rawTarget[key];
      if ((defaults as Record<string, unknown>)[key as string] !== undefined) {
        return (defaults as Record<string, unknown>)[key as string] as PbSsrCommonTargetOptions[K];
      }
      return undefined;
    };

    // Authority-bearing values always replace: target > defaults requires -> none.
    // `defaults` may not carry nativeModules/clientStubs (validated above), and
    // `requires` is replaced rather than concatenated.
    const clientStubsRaw = hasOwn(rawTarget, 'clientStubs') ? rawTarget.clientStubs : undefined;
    const nativeModulesRaw = hasOwn(rawTarget, 'nativeModules') ? rawTarget.nativeModules : undefined;
    const normalizedNativeModulesRaw: Record<string, NativeModuleSpec> | undefined = Array.isArray(nativeModulesRaw)
      ? Object.fromEntries(nativeModulesRaw.map((specifier) => [specifier, true as const]))
      : nativeModulesRaw;
    const requiresRaw = hasOwn(rawTarget, 'requires')
      ? rawTarget.requires
      : hasOwn(defaults, 'requires')
        ? defaults.requires
        : undefined;

    const requires = validateRequires(pluginName, requiresRaw);

    let clientStubs: Record<string, ClientStubEntry> = { ...(clientStubsRaw ?? {}) };
    if (kind === 'email') {
      clientStubs = {
        ...DEFAULT_EMAIL_STUBS,
        ...(rawTarget.stubs ?? {}),
        ...clientStubs,
      };
    }
    validateClientStubs(pluginName, clientStubs);

    const entryOption = typeof rawTarget.entry === 'string' ? rawTarget.entry : undefined;
    if (hasOwn(rawTarget, 'entry') && typeof rawTarget.entry !== 'string') {
      throw new Error(`pbssr: ${kind}.entry must be a string`);
    }
    if (typeof rawTarget.entry === 'string' && rawTarget.entry.trim() === '') {
      throw new Error(`pbssr: ${kind}.entry must be a non-empty string`);
    }

    let clientEntryOption: string | undefined;
    if (hasOwn(rawTarget, 'clientEntry') && rawTarget.clientEntry !== undefined) {
      if (kind !== 'ssr') {
        throw new Error(`pbssr: ${kind}.clientEntry is only supported on the ssr target`);
      }
      if (typeof rawTarget.clientEntry !== 'string' || rawTarget.clientEntry.trim() === '') {
        throw new Error('pbssr: ssr.clientEntry must be a non-empty string');
      }
      clientEntryOption = rawTarget.clientEntry;
    }

    let adapter: PbSsrAdapter | undefined;
    if (hasOwn(rawTarget, 'adapter') && rawTarget.adapter !== undefined) {
      if (kind !== 'ssr') {
        throw new Error(`pbssr: ${kind}.adapter is only supported on the ssr target`);
      }
      const candidate = rawTarget.adapter as unknown;
      if (
        !candidate ||
        typeof candidate !== 'object' ||
        Array.isArray(candidate) ||
        typeof (candidate as PbSsrAdapter).name !== 'string' ||
        (candidate as PbSsrAdapter).name.trim() === '' ||
        typeof (candidate as PbSsrAdapter).serverEntry !== 'function' ||
        ((candidate as PbSsrAdapter).clientEntry !== undefined && typeof (candidate as PbSsrAdapter).clientEntry !== 'function')
      ) {
        throw new Error('pbssr: ssr.adapter must be an object with non-empty name, serverEntry(), and optional clientEntry()');
      }
      adapter = candidate as PbSsrAdapter;
    }

    const outFileRaw = rawTarget.outFile ?? defaultOutFileForKind(kind);
    const outFile = validatePortableRelativePath(`${kind}.outFile`, outFileRaw);
    const globalName = rawTarget.globalName ?? defaultGlobalForKind(kind);
    if (typeof globalName !== 'string' || !JS_IDENTIFIER_RE.test(globalName)) {
      throw new Error(`pbssr: globalName must be a valid JavaScript identifier, got ${JSON.stringify(globalName)}`);
    }
    if (rawTarget.globalName !== undefined && typeof rawTarget.globalName !== 'string') {
      throw new Error(`pbssr: ${kind}.globalName must be a string`);
    }

    const mergedDefine = {
      ...(defaults.define ?? {}),
      ...(rawTarget.define ?? {}),
    };
    const mergedPolyfillsRaw: Record<string, PolyfillSpec> = {
      ...(defaults.polyfills ?? {}),
      ...(rawTarget.polyfills ?? {}),
    };
    const polyfills = normalizePolyfills(pluginName, mergedPolyfillsRaw);
    const nativeModules = normalizeNativeModules(pluginName, normalizedNativeModulesRaw);

    const targetString = pick('target') ?? 'es2020';
    if (typeof targetString !== 'string' || targetString.trim() === '') {
      throw new Error(`pbssr: invalid target ${JSON.stringify(targetString)}`);
    }
    const conditions = pick('conditions') ?? DEFAULT_CONDITIONS;
    if (!Array.isArray(conditions) || conditions.some((c) => typeof c !== 'string' || c.length === 0)) {
      throw new Error('pbssr: conditions must be an array of non-empty strings');
    }
    const sourcemap = pick('sourcemap') ?? true;
    if (typeof sourcemap !== 'boolean') {
      throw new Error('pbssr: sourcemap must be a boolean');
    }
    const enforceBoundaries = pick('enforceBoundaries') ?? true;
    if (typeof enforceBoundaries !== 'boolean') {
      throw new Error('pbssr: enforceBoundaries must be a boolean');
    }
    const clientOnlyPackages = pick('clientOnlyPackages') ?? [];
    if (!Array.isArray(clientOnlyPackages) || clientOnlyPackages.some((p) => typeof p !== 'string' && !(p instanceof RegExp))) {
      throw new Error('pbssr: clientOnlyPackages must be an array of strings or RegExp');
    }

    const freshPluginsFactory = rawTarget.fresh ?? (defaults.fresh !== undefined ? defaults.fresh : undefined);
    if (freshPluginsFactory !== undefined && typeof freshPluginsFactory !== 'function') {
      throw new Error(`pbssr: ${kind}.fresh must be a function returning plugins`);
    }
    const pluginsFactory = kind === 'ssr' ? rawTarget.plugins : undefined;
    if (pluginsFactory !== undefined && typeof pluginsFactory !== 'function') {
      throw new Error('pbssr: ssr.plugins must be a function returning plugins');
    }
    const excludePlugins = rawTarget.excludePlugins ?? DEFAULT_EXCLUDE_PLUGINS;
    if (!Array.isArray(excludePlugins) || excludePlugins.some((p) => typeof p !== 'string' && !(p instanceof RegExp))) {
      throw new Error('pbssr: excludePlugins must be an array of strings or RegExp');
    }

    let previewBase: string | undefined;
    if (kind === 'email') {
      const preview = rawTarget.preview;
      if (preview !== undefined && preview !== false && typeof preview !== 'string') {
        throw new Error('pbssr: email.preview must be a string or false');
      }
      previewBase = preview === false ? '' : normalizePreviewBase(typeof preview === 'string' ? preview : '/__emails');
    }

    const manifestPath = manifestPathForKind(kind);
    const targetDir = path.posix.dirname(outFile);
    const generationsDir = path.posix.join(targetDir, PBSSR_GENERATIONS_DIR);

    targets.push({
      kind,
      pluginName,
      entryOption,
      clientEntryOption,
      adapter,
      outFile,
      globalName,
      manifestPath,
      targetDir,
      generationsDir,
      target: targetString,
      conditions: [...conditions],
      sourcemap,
      define: Object.keys(mergedDefine).length > 0 ? mergedDefine : undefined,
      clientOnlyPackages: [...clientOnlyPackages],
      clientStubs,
      polyfills,
      nativeModules,
      requires: requires && requires.length > 0 ? requires : undefined,
      enforceBoundaries,
      freshPluginsFactory,
      pluginsFactory,
      excludePlugins: [...excludePlugins],
      previewBase,
      enableInTest: rawTarget.enableInTest ?? explicitTestEnable ?? false,
      dev: options.dev ?? (rawTarget as { dev?: PbSsrDevOptions }).dev,
      raw,
    });
  }

  validateTargetUniqueness(targets);
  const byKind: Partial<Record<PbSsrTargetKind, ResolvedPbSsrTarget>> = {};
  for (const target of targets) byKind[target.kind] = target;

  return {
    targets,
    byKind,
    dev: devOption,
    enableInTest: explicitTestEnable ?? targets.some((target) => target.enableInTest),
    defaults,
  };
}

function validateTargetUniqueness(targets: readonly ResolvedPbSsrTarget[]): void {
  const globals = new Map<string, PbSsrTargetKind>();
  const privatePaths = new Map<string, string>();
  const generationDirs = new Map<string, PbSsrTargetKind>();
  const manifests = new Map<string, PbSsrTargetKind>();

  const claim = (map: Map<string, string>, value: string, owner: string, label: string) => {
    const existing = map.get(value);
    if (existing !== undefined) {
      throw new Error(`pbssr: ${label} collision: ${JSON.stringify(value)} is used by both ${existing} and ${owner}`);
    }
    map.set(value, owner);
  };

  for (const target of targets) {
    const priorGlobal = globals.get(target.globalName);
    if (priorGlobal !== undefined) {
      throw new Error(
        `pbssr: duplicate globalName ${JSON.stringify(target.globalName)} across ${priorGlobal} and ${target.kind} targets; each target must expose a unique global`,
      );
    }
    globals.set(target.globalName, target.kind);

    const priorManifest = manifests.get(target.manifestPath);
    if (priorManifest !== undefined) {
      throw new Error(
        `pbssr: manifest path collision: ${JSON.stringify(target.manifestPath)} is used by both ${priorManifest} and ${target.kind}`,
      );
    }
    manifests.set(target.manifestPath, target.kind);
    claim(privatePaths, target.manifestPath, target.kind, 'output path');

    claim(privatePaths, target.outFile, target.kind, 'output path');
    claim(privatePaths, `${target.outFile}.map`, target.kind, 'source map path');

    const priorGen = generationDirs.get(target.generationsDir);
    if (priorGen !== undefined) {
      throw new Error(
        `pbssr: generation directory collision: ${JSON.stringify(target.generationsDir)} is used by both ${priorGen} and ${target.kind}`,
      );
    }
    generationDirs.set(target.generationsDir, target.kind);
    claim(privatePaths, target.generationsDir, target.kind, 'output path');

    if (target.manifestPath === target.outFile || target.manifestPath === `${target.outFile}.map`) {
      throw new Error(`pbssr: ${target.kind}.outFile must not collide with its manifest ${JSON.stringify(target.manifestPath)}`);
    }
  }
}

function posixWithin(child: string, parent: string): boolean {
  return child === parent || child.startsWith(`${parent}/`);
}

export interface ValidatedTargetLayout {
  rootOutDir: string;
  rootOutDirAbs: string;
  clientDirRelative: string;
  targets: ResolvedPbSsrTarget[];
}

/**
 * Validate target paths against the Vite root/outDir before any build starts.
 * Rejects traversal, clientDir overlaps, and cross-target collisions.
 */
export function validateTargetLayout(
  resolved: ResolvedPbSsrConfig,
  root: string,
  rootOutDir: string,
): ValidatedTargetLayout {
  const rootOutDirAbs = path.resolve(root, rootOutDir);
  const clientDirRelative = 'client';

  for (const target of resolved.targets) {
    const outAbs = path.resolve(rootOutDirAbs, target.outFile);
    const rel = path.relative(rootOutDirAbs, outAbs).split(path.sep).join('/');
    if (rel !== target.outFile) {
      throw new Error(
        `pbssr: ${target.kind}.outFile ${JSON.stringify(target.outFile)} resolves outside the build output directory`,
      );
    }
    const outMap = `${target.outFile}.map`;
    const genDir = target.generationsDir;
    const privatePaths = [
      ['outFile', target.outFile],
      ['source map', outMap],
      ['manifest', target.manifestPath],
      ['generation directory', genDir],
    ] as const;
    for (const [label, value] of privatePaths) {
      if (posixWithin(value, clientDirRelative) || posixWithin(clientDirRelative, value)) {
        if (label === 'outFile' || label === 'source map') {
          throw new Error(
            `pbssr: ${target.kind} server output "${value}" must not be emitted inside clientDir "${clientDirRelative}"`,
          );
        }
        throw new Error(
          `pbssr: ${target.kind} ${label} "${value}" must not overlap clientDir "${clientDirRelative}"`,
        );
      }
    }
    if (target.outFile.split('/')[0] !== 'server') {
      throw new Error(
        `pbssr: ${target.kind}.outFile must live under the private "server/" output directory, got ${JSON.stringify(target.outFile)}`,
      );
    }
    const firstManifestSegment = target.manifestPath.split('/')[0]?.toLowerCase();
    if (firstManifestSegment === clientDirRelative) {
      throw new Error(`pbssr: manifest path "${target.manifestPath}" overlaps clientDir "${clientDirRelative}"`);
    }
  }

  const firstClientSegment = clientDirRelative.split('/')[0]?.toLowerCase();
  if (firstClientSegment === 'server') {
    throw new Error(`pbssr: clientDir "${clientDirRelative}" overlaps private server directory`);
  }

  return {
    rootOutDir,
    rootOutDirAbs,
    clientDirRelative,
    targets: resolved.targets,
  };
}

export function buildTargetManifestData(
  target: ResolvedPbSsrTarget,
  clientDirRelative = 'client',
): Record<string, unknown> {
  // Preserve key order matching the documented schema: version, kind,
  // clientDir?, entry, global, template?, requires?.
  const ordered: Record<string, unknown> = {
    version: 2,
    kind: target.kind,
  };
  if (target.kind === 'ssr') {
    ordered.clientDir = clientDirRelative;
  }
  ordered.entry = target.outFile;
  ordered.global = target.globalName;
  if (target.kind === 'ssr') {
    ordered.template = path.posix.join(clientDirRelative, 'index.html');
  }
  if (target.requires && target.requires.length > 0) {
    ordered.requires = target.requires;
  }
  return ordered;
}
