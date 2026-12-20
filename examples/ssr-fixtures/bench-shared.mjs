import { readFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';
import path from 'node:path';

export const fixturesDir = fileURLToPath(new URL('.', import.meta.url));

export const bundlePaths = {
  react: 'dist/items-1000.cjs',
  preact: 'dist/items-1000-preact.cjs',
  'preact-precompiled': 'dist/items-1000-preact-precompiled.cjs',
  'vue-sfc': 'dist/items-1000-vue.cjs',
  svelte: 'dist/items-svelte/server/ssr/entry-server.cjs',
  solid: 'dist/items-solid/server/ssr/entry-server.cjs',
  plain: 'dist/items-1000-plain.cjs',
  'plain-fast': 'dist/items-1000-plain-fast.cjs',
  stream: 'dist/items-1000-stream.cjs',
};

export const bufferedVariants = [
  'react',
  'preact',
  'preact-precompiled',
  'vue-sfc',
  'svelte',
  'solid',
  'plain',
  'plain-fast',
];

// Keep in sync with internal/matched/matched.go.
export const bootstrapModeVariants = [
  'react',
  'preact',
  'preact-precompiled',
  'vue-sfc',
  'svelte',
  'solid',
  'plain',
];

export const bootstrapModes = ['legacy', 'escape', 'raw', 'combined'];

// Keep page cases and query construction in sync with internal/matched/matched.go.
export const pageCases = [
  { name: 'genuine-20', items: 20, rendered: 20, total: 20 },
  { name: 'genuine-100', items: 100, rendered: 100, total: 100 },
  { name: 'genuine-1000', items: 1000, rendered: 1000, total: 1000 },
  { name: 'limit-20', items: 1000, limit: 20, rendered: 20, total: 1000 },
  { name: 'limit-100', items: 1000, limit: 100, rendered: 100, total: 1000 },
];

export function parseArgs(argv) {
  const args = {};
  for (let i = 0; i < argv.length; i += 1) {
    const token = argv[i];
    if (!token.startsWith('--')) continue;
    const key = token.slice(2);
    const next = argv[i + 1];
    if (next !== undefined && !next.startsWith('--')) {
      args[key] = next;
      i += 1;
    } else {
      args[key] = true;
    }
  }
  return args;
}

export function selectVariantNames(raw, allowed) {
  const names =
    !raw || String(raw) === 'all'
      ? [...allowed]
      : String(raw)
          .split(',')
          .map((name) => name.trim())
          .filter(Boolean);
  for (const name of names) {
    if (!(name in bundlePaths) || !allowed.includes(name)) {
      throw new Error(`unknown or unavailable variant ${name}`);
    }
  }
  if (names.length === 0) throw new Error('no variants selected');
  return names;
}

export function selectPageCases(raw) {
  if (!raw || raw === 'all') return pageCases.map((page) => ({ ...page }));
  const byName = new Map(pageCases.map((page) => [page.name, page]));
  const selected = String(raw)
    .split(',')
    .map((name) => name.trim())
    .filter(Boolean)
    .map((name) => {
      const page = byName.get(name);
      if (!page) throw new Error(`unknown page case ${name}`);
      return { ...page };
    });
  if (selected.length === 0) throw new Error('no page cases selected');
  return selected;
}

export function selectCharsets(raw) {
  if (!raw) return ['ascii'];
  const charsets = String(raw)
    .split(',')
    .map((name) => name.trim())
    .filter(Boolean)
    .map((name) => {
      if (name === 'ascii' || name === 'escape') return name;
      throw new Error(`unknown charset ${name}`);
    });
  if (charsets.length === 0) throw new Error('no charsets selected');
  return charsets;
}

export function selectBootstrapModes(raw) {
  if (!raw || raw === 'all') return [...bootstrapModes];
  const modes = String(raw)
    .split(',')
    .map((name) => name.trim())
    .filter(Boolean);
  if (modes.length === 0) throw new Error('no bootstrap modes selected');
  const seen = new Set();
  const unique = [];
  for (const mode of modes) {
    if (!bootstrapModes.includes(mode)) throw new Error(`unknown bootstrap mode ${mode}`);
    if (!seen.has(mode)) {
      seen.add(mode);
      unique.push(mode);
    }
  }
  return unique;
}

export function pageQuery(variant, page, charset, bootstrapMode = '') {
  const params = new URLSearchParams();
  params.set('renderer', variant);
  params.set('items', String(page.items));
  if (page.limit) params.set('limit', String(page.limit));
  if (charset === 'escape') params.set('charset', 'escape');
  if (bootstrapMode) params.set('bootstrap', bootstrapMode);
  return params.toString();
}

// Node executes the exact IIFE bundle built for PBSSR. The bundle's footer
// assigns globalThis.__PB_SSR__, so load it behind a function wrapper to keep
// each module's local __PB_SSR__ value isolated, then remove the global.
export function loadSharedBundle(file) {
  const source = readFileSync(file, 'utf8');
  let mod;
  try {
    mod = new Function(`${source}\n;return __PB_SSR__;`)();
  } finally {
    delete globalThis.__PB_SSR__;
  }
  const entry = mod && mod.default ? mod.default : mod;
  if (!entry || typeof entry.fetch !== 'function') {
    throw new Error(`bundle ${file} does not export a fetch entry`);
  }
  return entry;
}

export function bundleFile(name) {
  return path.resolve(fixturesDir, bundlePaths[name]);
}
