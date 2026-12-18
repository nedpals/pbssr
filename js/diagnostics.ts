import fs from 'node:fs';
import path from 'node:path';

export interface ImportChainTrackerOptions {
  root?: string | (() => string);
}

export interface ImportChainTracker {
  record(key: string | undefined, importer: string | undefined): void;
  recordCandidates(rawId: string, resolvedId: string | undefined, importer: string | undefined): void;
  chainFor(target: string, importer?: string): string[];
  importerFor(key: string): string | undefined;
  display(value: string): string;
  displayTarget(target: string, importer?: string): string;
}

export interface CompatibilityErrorInput {
  /** Headline describing what failed. The `pbssr:` prefix is added when missing. */
  headline: string;
  /** Ordered import chain from entry to offending module. */
  chain?: readonly string[];
  /** Include a separate `Import chain:` line. Defaults to true. */
  includeChainLine?: boolean;
  /** Why this module or API cannot run in the target graph. */
  why: string;
  /** Concrete, actionable fixes tailored to the failure. */
  fixes: readonly string[];
  /** Optional machine-readable error code. */
  code?: string;
}

export interface PbSsrDiagnosticError extends Error {
  code?: string;
  hints: string[];
  importChain: string[];
}

const normalizeId = (id: string): string => id.split('?', 1)[0] ?? id;

const FILE_EXTENSIONS = ['.ts', '.tsx', '.js', '.jsx', '.mjs', '.cjs', '.json'] as const;
const INDEX_FILES = ['index.ts', 'index.tsx', 'index.js', 'index.jsx'] as const;

/**
 * Track static import relationships so compatibility errors can show a
 * project-relative chain from the entry module to the offending import.
 */
export function createImportChainTracker(options: ImportChainTrackerOptions = {}): ImportChainTracker {
  const importerOf = new Map<string, string>();

  const resolveRoot = (): string | undefined => {
    const value = typeof options.root === 'function' ? options.root() : options.root;
    return value ? path.resolve(value) : undefined;
  };

  const display = (value: string): string => {
    const clean = normalizeId(value);
    if (clean.startsWith('\0')) return clean.slice(1);
    const root = resolveRoot();
    if (root && path.isAbsolute(clean)) {
      const rel = path.relative(root, clean);
      if (rel === '') return '.';
      if (!rel.startsWith('..') && !path.isAbsolute(rel)) {
        return rel.split(path.sep).join('/');
      }
      try {
        const realRel = path.relative(fs.realpathSync(root), fs.realpathSync(clean));
        if (realRel === '') return '.';
        if (!realRel.startsWith('..') && !path.isAbsolute(realRel)) {
          return realRel.split(path.sep).join('/');
        }
      } catch {
        // Keep the original path when the file or root cannot be canonicalized.
      }
    }
    return clean.split(path.sep).join('/');
  };

  const record = (key: string | undefined, importer: string | undefined): void => {
    if (!key || !importer) return;
    const cleanKey = normalizeId(key);
    const cleanImporter = normalizeId(importer);
    if (!cleanKey || cleanKey.startsWith('\0') || cleanImporter.startsWith('\0')) return;
    if (!importerOf.has(cleanKey)) importerOf.set(cleanKey, cleanImporter);
  };

  const recordCandidates = (rawId: string, resolvedId: string | undefined, importer: string | undefined): void => {
    record(resolvedId, importer);
    record(rawId, importer);
    if (!importer) return;
    if (!rawId.startsWith('.') && !path.isAbsolute(rawId)) return;
    const base = path.resolve(path.dirname(normalizeId(importer)), rawId);
    record(base, importer);
    for (const extension of FILE_EXTENSIONS) {
      record(`${base}${extension}`, importer);
    }
    for (const indexFile of INDEX_FILES) {
      record(path.join(base, indexFile), importer);
    }
  };

  const chainFor = (target: string, importer?: string): string[] => {
    const chain: string[] = [];
    const seen = new Set<string>();
    let current = importer ? normalizeId(importer) : undefined;
    while (current && !seen.has(current)) {
      seen.add(current);
      chain.push(current);
      current = importerOf.get(current);
    }
    chain.reverse();
    chain.push(normalizeId(target));
    return chain.map(display);
  };

  const displayTarget = (target: string, importer?: string): string => {
    const clean = normalizeId(target);
    if (!importer || (!clean.startsWith('.') && !path.isAbsolute(clean))) return display(clean);
    const resolved = path.isAbsolute(clean) ? clean : path.resolve(path.dirname(normalizeId(importer)), clean);
    for (const candidate of [resolved, ...FILE_EXTENSIONS.map((extension) => `${resolved}${extension}`)]) {
      if (fs.existsSync(candidate)) return display(candidate);
    }
    return display(resolved);
  };

  return {
    record,
    recordCandidates,
    chainFor,
    importerFor: (key: string) => importerOf.get(normalizeId(key)),
    display,
    displayTarget,
  };
}

export function formatCompatibilityDiagnostic(input: CompatibilityErrorInput): string {
  const headline = input.headline.startsWith('pbssr:') ? input.headline : `pbssr: ${input.headline}`;
  const lines = [headline];
  if (input.includeChainLine !== false && input.chain && input.chain.length > 0) {
    lines.push(`Import chain: ${input.chain.join(' -> ')}`);
  }
  lines.push(`Why: ${input.why}`);
  if (input.fixes.length > 0) {
    lines.push('Suggested fixes:');
    for (const fix of input.fixes) {
      lines.push(`- ${fix}`);
    }
  }
  return lines.join('\n');
}

export function createCompatibilityError(input: CompatibilityErrorInput): PbSsrDiagnosticError {
  const error = new Error(formatCompatibilityDiagnostic(input)) as PbSsrDiagnosticError;
  if (input.code) error.code = input.code;
  error.hints = [...input.fixes];
  error.importChain = [...(input.chain ?? [])];
  return error;
}
