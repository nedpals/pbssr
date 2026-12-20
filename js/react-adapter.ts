import fs from 'node:fs';
import path from 'node:path';
import type { PbSsrAdapter, PbSsrAdapterContext } from './vite-config.js';

export interface ReactAdapterOptions {
  /** Path to the React App component module (default export or named App). */
  app: string;
  /** Optional path to a server-only loader module (e.g. `./src/load.server.ts`). */
  load?: string;
  /** Optional root element selector/id (default `'#root'` or matching `mountReact` / `renderReactPage`). */
  rootId?: string;
  /** Optional bootstrap script id (matching `defineReactServer` / `mountReact`). */
  bootstrapId?: string;
  /** Optional streaming mode (`false` default). */
  stream?: boolean;
  /** Optional StrictMode toggle (default `true` matching `mountReact`). */
  strictMode?: boolean;
}

function validateNonEmptyString(label: string, value: unknown): string {
  if (typeof value !== 'string' || value.trim() === '' || value.includes('\0') || /[\r\n]/.test(value)) {
    throw new Error(`pbssr: reactAdapter ${label} must be a non-empty single-line string`);
  }
  return value.trim();
}

function normalizeRootId(raw: string | undefined): string | undefined {
  if (raw === undefined) return undefined;
  const trimmed = validateNonEmptyString('rootId', raw);
  const id = trimmed.startsWith('#') ? trimmed.slice(1) : trimmed;
  if (id === '') {
    throw new Error('pbssr: reactAdapter rootId must not be empty');
  }
  return id;
}

function resolveModuleSpecifier(root: string, spec: string): string {
  if (
    spec.startsWith('./') ||
    spec.startsWith('../') ||
    spec === '.' ||
    spec === '..' ||
    path.isAbsolute(spec)
  ) {
    return path.resolve(root, spec).split(path.sep).join('/');
  }
  const candidate = path.resolve(root, spec);
  for (const ext of ['', '.tsx', '.ts', '.jsx', '.js', '.mjs', '.cjs']) {
    if (fs.existsSync(`${candidate}${ext}`)) {
      return candidate.split(path.sep).join('/');
    }
  }
  return spec;
}

/**
 * Create a thin, replaceable React adapter for `pbssr({ ssr: { adapter: reactAdapter(...) } })`.
 *
 * Generates virtual server and client entries that compose only `defineReactServer`
 * (`@nedpals/pbssr/react-server`) and `mountReact` (`@nedpals/pbssr/react`) — with zero implicit
 * server data exposure and strict `.server.*` isolation from the browser bundle.
 */
export function reactAdapter(options: ReactAdapterOptions): PbSsrAdapter {
  if (options === null || typeof options !== 'object' || Array.isArray(options)) {
    throw new Error('pbssr: reactAdapter(options) requires an options object');
  }

  const appSpec = validateNonEmptyString('app', options.app);
  const loadSpec = options.load !== undefined ? validateNonEmptyString('load', options.load) : undefined;
  const rootId = normalizeRootId(options.rootId);
  const bootstrapId = options.bootstrapId !== undefined ? validateNonEmptyString('bootstrapId', options.bootstrapId) : undefined;

  if (options.stream !== undefined && typeof options.stream !== 'boolean') {
    throw new Error('pbssr: reactAdapter stream must be a boolean');
  }
  const stream = options.stream ?? false;

  if (options.strictMode !== undefined && typeof options.strictMode !== 'boolean') {
    throw new Error('pbssr: reactAdapter strictMode must be a boolean');
  }
  const strictMode = options.strictMode ?? true;

  const wrapStrict = (expr: string): string =>
    strictMode ? `createElement(StrictMode, null, ${expr})` : expr;

  return {
    name: 'react',
    serverEntry({ root }: PbSsrAdapterContext): string {
      const resolvedApp = resolveModuleSpecifier(root, appSpec);
      const resolvedLoad = loadSpec !== undefined ? resolveModuleSpecifier(root, loadSpec) : undefined;
      const lines: string[] = [
        strictMode
          ? "import { createElement, StrictMode } from 'react';"
          : "import { createElement } from 'react';",
        "import { defineReactServer } from '@nedpals/pbssr/react-server';",
        `import * as AppModule from ${JSON.stringify(resolvedApp)};`,
      ];
      if (resolvedLoad !== undefined) {
        lines.push(`import * as LoadModule from ${JSON.stringify(resolvedLoad)};`);
      }
      lines.push(
        '',
        'const App = AppModule.default ?? AppModule.App;',
        "if (typeof App !== 'function') {",
        `  throw new Error(${JSON.stringify(`pbssr: reactAdapter expected a default or named "App" component export from ${appSpec}`)});`,
        '}',
      );
      if (resolvedLoad !== undefined) {
        lines.push(
          '',
          'const loadFn = LoadModule.default ?? LoadModule.load;',
          "if (typeof loadFn !== 'function') {",
          `  throw new Error(${JSON.stringify(`pbssr: reactAdapter expected a default or named "load" function export from ${loadSpec}`)});`,
          '}',
        );
      }

      lines.push('', 'export default defineReactServer({');
      if (resolvedLoad !== undefined) {
        lines.push('  load: (request, context) => loadFn(request, context),');
      }
      lines.push(
        '  render: (loaded) => {',
        '    const props = {};',
        "    if (loaded && typeof loaded === 'object') {",
        "      if ('data' in loaded && loaded.data !== undefined) props.data = loaded.data;",
        "      if ('bootstrap' in loaded && loaded.bootstrap !== undefined) props.bootstrap = loaded.bootstrap;",
        '    }',
        `    return ${wrapStrict('createElement(App, props)')};`,
        '  },',
      );
      if (resolvedLoad !== undefined) {
        lines.push(
          "  bootstrap: (loaded) => (loaded && typeof loaded === 'object' ? loaded.bootstrap : undefined),",
          '  response: (loaded) => {',
          "    if (!loaded || typeof loaded !== 'object') return {};",
          "    const meta = loaded.response && typeof loaded.response === 'object' ? { ...loaded.response } : {};",
          "    if (typeof loaded.head === 'string' && meta.headHtml === undefined) {",
          '      meta.headHtml = loaded.head;',
          '    }',
          '    return meta;',
          '  },',
        );
      }
      if (stream) {
        lines.push('  stream: true,');
      }
      if (rootId !== undefined) {
        lines.push(`  rootId: ${JSON.stringify(rootId)},`);
      }
      if (bootstrapId !== undefined) {
        lines.push(`  bootstrapId: ${JSON.stringify(bootstrapId)},`);
      }
      lines.push('});', '');

      return lines.join('\n');
    },
    clientEntry({ root }: PbSsrAdapterContext): string {
      const resolvedApp = resolveModuleSpecifier(root, appSpec);
      const mountOpts: string[] = [];
      if (rootId !== undefined) mountOpts.push(`rootId: ${JSON.stringify(rootId)}`);
      if (bootstrapId !== undefined) mountOpts.push(`bootstrapId: ${JSON.stringify(bootstrapId)}`);
      const mountOptsLiteral = mountOpts.length > 0 ? `, { ${mountOpts.join(', ')} }` : '';

      return [
        strictMode
          ? "import { createElement, StrictMode } from 'react';"
          : "import { createElement } from 'react';",
        "import { mountReact } from '@nedpals/pbssr/react';",
        `import * as AppModule from ${JSON.stringify(resolvedApp)};`,
        '',
        'const App = AppModule.default ?? AppModule.App;',
        "if (typeof App !== 'function') {",
        `  throw new Error(${JSON.stringify(`pbssr: reactAdapter expected a default or named "App" component export from ${appSpec}`)});`,
        '}',
        '',
        'mountReact(',
        '  (bootstrap) => {',
        '    const props = bootstrap !== undefined ? { bootstrap } : {};',
        `    return ${wrapStrict('createElement(App, props)')};`,
        '  }' + mountOptsLiteral + ',',
        ');',
        '',
      ].join('\n');
    },
  };
}
