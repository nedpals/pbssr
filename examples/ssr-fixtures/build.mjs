import { build } from 'esbuild';
import { createHash } from 'node:crypto';
import { mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';
import path from 'node:path';
import ts from 'typescript';
import { build as viteBuild } from 'vite';
import { svelte } from '@sveltejs/vite-plugin-svelte';
import solid from 'vite-plugin-solid';
import { parse as parseVueSfc, compileScript as compileVueScript } from 'vue/compiler-sfc';

mkdirSync(new URL('./dist', import.meta.url), { recursive: true });

const fixtureRoot = fileURLToPath(new URL('.', import.meta.url));
const manifestFor = (clientDir, entry, template) => JSON.stringify({
  version: 2,
  kind: 'ssr',
  clientDir,
  entry,
  global: '__PB_SSR__',
  template,
}, null, 2) + '\n';

const svelteGojaServerPlugin = {
  name: 'pbssr-svelte-goja-server',
  enforce: 'pre',
  transform(code, id) {
    if (!id.includes('/node_modules/svelte/src/internal/server/') || !code.includes('import(')) return null;
    return {
      code: code
        .replace(
          /import\(\s*['"]node:async_hooks['"]\s*\)/g,
          'Promise.resolve({ AsyncLocalStorage: globalThis.AsyncLocalStorage })',
        )
        .replace(
          /const obfuscated_import = \(module_name\) => import\(\/\* @vite-ignore \*\/ module_name\);/,
          'const obfuscated_import = (module_name) => Promise.resolve({ webcrypto: globalThis.crypto });',
        ),
      map: null,
    };
  },
};

async function buildSvelteFixture() {
  const root = path.join(fixtureRoot, 'src/svelte');
  await viteBuild({
    configFile: false,
    root,
    mode: 'production',
    logLevel: 'warn',
    plugins: [svelte({ compilerOptions: { experimental: { async: true } } })],
    build: {
      outDir: path.join(fixtureRoot, 'dist/svelte/client'),
      emptyOutDir: true,
      copyPublicDir: false,
      target: 'es2020',
      minify: false,
    },
  });
  await viteBuild({
    configFile: false,
    root,
    mode: 'production',
    logLevel: 'warn',
    plugins: [svelteGojaServerPlugin, svelte({ compilerOptions: { experimental: { async: true } } })],
    build: {
      ssr: path.join(root, 'entry-server.ts'),
      outDir: path.join(fixtureRoot, 'dist/svelte/server/ssr'),
      emptyOutDir: true,
      copyPublicDir: false,
      target: 'es2020',
      minify: false,
      sourcemap: false,
      rollupOptions: {
        output: {
          format: 'iife',
          name: '__PB_SSR__',
          inlineDynamicImports: true,
          entryFileNames: 'entry-server.cjs',
          footer: "if (typeof globalThis !== 'undefined' && typeof __PB_SSR__ !== 'undefined') { globalThis.__PB_SSR__ = __PB_SSR__; }",
        },
      },
    },
    ssr: {
      noExternal: true,
      target: 'node',
      resolve: { conditions: ['node', 'import', 'default'] },
    },
  });
  mkdirSync(path.join(fixtureRoot, 'dist/svelte/server/ssr'), { recursive: true });
  writeFileSync(
    path.join(fixtureRoot, 'dist/svelte/server/ssr/pbssr-manifest.json'),
    manifestFor('client', 'server/ssr/entry-server.cjs', 'client/index.html'),
  );
}

async function buildSolidFixture() {
  const root = path.join(fixtureRoot, 'src/solid');
  await viteBuild({
    configFile: false,
    root,
    mode: 'production',
    logLevel: 'warn',
    plugins: [solid({ ssr: true })],
    build: {
      outDir: path.join(fixtureRoot, 'dist/solid/client'),
      emptyOutDir: true,
      copyPublicDir: false,
      target: 'es2020',
      minify: false,
    },
  });
  await viteBuild({
    configFile: false,
    root,
    mode: 'production',
    logLevel: 'warn',
    plugins: [solid({ ssr: true })],
    build: {
      ssr: path.join(root, 'entry-server.tsx'),
      outDir: path.join(fixtureRoot, 'dist/solid/server/ssr'),
      emptyOutDir: true,
      copyPublicDir: false,
      target: 'es2020',
      minify: false,
      sourcemap: false,
      rollupOptions: {
        output: {
          format: 'iife',
          name: '__PB_SSR__',
          inlineDynamicImports: true,
          entryFileNames: 'entry-server.cjs',
          footer: "if (typeof globalThis !== 'undefined' && typeof __PB_SSR__ !== 'undefined') { globalThis.__PB_SSR__ = __PB_SSR__; }",
        },
      },
    },
    ssr: {
      noExternal: true,
      target: 'node',
      resolve: { conditions: ['node', 'import', 'default'] },
    },
  });
  mkdirSync(path.join(fixtureRoot, 'dist/solid/server/ssr'), { recursive: true });
  writeFileSync(
    path.join(fixtureRoot, 'dist/solid/server/ssr/pbssr-manifest.json'),
    manifestFor('client', 'server/ssr/entry-server.cjs', 'client/index.html'),
  );
}

const SKIP_PRECOMPILE_TAGS = new Set(['svg', 'math', 'textarea', 'select', 'option']);
const VOID_ELEMENTS = new Set(['area', 'base', 'br', 'col', 'embed', 'hr', 'img', 'input', 'link', 'meta', 'param', 'source', 'track', 'wbr']);

function escapeTemplateText(text) {
  return text.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;');
}

function cleanJsxText(raw) {
  const lines = raw.split(/\r\n|\n|\r/);
  let out = '';
  for (let i = 0; i < lines.length; i++) {
    let line = lines[i].replace(/\t/g, ' ');
    const first = i === 0;
    const last = i === lines.length - 1;
    if (!first) line = line.replace(/^ +/, '');
    if (!last) line = line.replace(/ +$/, '');
    if (line.length === 0) continue;
    out += last ? line : `${line} `;
  }
  return out;
}

// Minimal build-time JSX-to-jsxTemplate transform for the precompiled Preact
// fixture. @pracht/preact-ssr-precompile requires Vite 8's parseSync (and peers
// vite ^8) while this fixture uses Vite 6, so this transform covers the
// intrinsic elements used by the fixture and leaves component tags for esbuild's
// regular automatic Preact JSX runtime.
function transformPreactPrecompile(source, filename) {
  const sourceFile = ts.createSourceFile(filename, source, ts.ScriptTarget.Latest, true, ts.ScriptKind.TSX);
  const replacements = [];
  const templates = [];
  let templateCount = 0;
  let usedAttr = false;
  let usedEscape = false;

  const getTagName = (tagName) => (ts.isIdentifier(tagName) ? tagName.text : null);
  const isIntrinsicTag = (tag) =>
    tag !== null && /^[a-z]/.test(tag) && !SKIP_PRECOMPILE_TAGS.has(tag);

  const addString = (strings, value) => {
    strings[strings.length - 1] += value;
  };
  const addDynamic = (strings, dynamics, expression) => {
    strings.push('');
    dynamics.push(expression);
  };

  const serializeExpression = (expression) => {
    if (ts.isJsxElement(expression)) {
      const tag = getTagName(expression.openingElement.tagName);
      if (isIntrinsicTag(tag)) {
        return serializeElement(expression);
      }
    }
    return expression.getText(sourceFile);
  };

  const serializeChildren = (children, strings, dynamics) => {
    for (const child of children) {
      if (ts.isJsxText(child)) {
        const text = cleanJsxText(child.text);
        if (text) addString(strings, escapeTemplateText(text));
        continue;
      }
      if (ts.isJsxExpression(child)) {
        if (!child.expression) continue;
        usedEscape = true;
        addDynamic(strings, dynamics, `_jsxEscape(${serializeExpression(child.expression)})`);
        continue;
      }
      if (ts.isJsxElement(child)) {
        const tag = getTagName(child.openingElement.tagName);
        if (isIntrinsicTag(tag)) {
          serializeElementInto(child, strings, dynamics);
        } else {
          usedEscape = true;
          addDynamic(strings, dynamics, `_jsxEscape(${child.getText(sourceFile)})`);
        }
        continue;
      }
      if (ts.isJsxFragment(child)) {
        serializeChildren(child.children, strings, dynamics);
      }
    }
  };

  function serializeElementInto(node, strings, dynamics) {
    const opening = node.openingElement;
    const tag = getTagName(opening.tagName);
    addString(strings, `<${tag}`);
    for (const attribute of opening.attributes.properties) {
      if (!ts.isJsxAttribute(attribute)) {
        throw new Error(`precompile transform: spread attributes are unsupported in ${filename}`);
      }
      const name = attribute.name.getText(sourceFile);
      if (!attribute.initializer) {
        addString(strings, ` ${name}`);
        continue;
      }
      if (ts.isStringLiteral(attribute.initializer)) {
        addString(strings, ` ${name}="${escapeTemplateText(attribute.initializer.text).replace(/"/g, '&quot;')}"`);
        continue;
      }
      if (ts.isJsxExpression(attribute.initializer) && attribute.initializer.expression) {
        usedAttr = true;
        const expression = serializeExpression(attribute.initializer.expression);
        addDynamic(
          strings,
          dynamics,
          `((attr) => attr ? " " + attr : "")(${'_jsxAttr'}(${JSON.stringify(name)}, ${expression}))`,
        );
      }
    }
    if (VOID_ELEMENTS.has(tag)) {
      addString(strings, '/>');
      return;
    }
    addString(strings, '>');
    serializeChildren(node.children, strings, dynamics);
    addString(strings, `</${tag}>`);
  }

  function serializeElement(node) {
    const strings = [''];
    const dynamics = [];
    serializeElementInto(node, strings, dynamics);
    const name = `__pb_tpl_${++templateCount}`;
    templates.push({ name, strings });
    return dynamics.length === 0
      ? `_jsxTemplate(${name})`
      : `_jsxTemplate(${name}, ${dynamics.join(', ')})`;
  }

  const visit = (node) => {
    if (ts.isJsxElement(node)) {
      const tag = getTagName(node.openingElement.tagName);
      if (isIntrinsicTag(tag)) {
        replacements.push({
          start: node.getStart(sourceFile),
          end: node.getEnd(),
          code: serializeElement(node),
        });
        return;
      }
    }
    ts.forEachChild(node, visit);
  };
  visit(sourceFile);

  if (replacements.length === 0) {
    return null;
  }

  let code = source;
  for (const replacement of [...replacements].sort((a, b) => b.start - a.start)) {
    code = code.slice(0, replacement.start) + replacement.code + code.slice(replacement.end);
  }

  let lastImportEnd = 0;
  for (const statement of sourceFile.statements) {
    if (ts.isImportDeclaration(statement)) {
      lastImportEnd = statement.getEnd();
    }
  }

  const helpers = ['jsxTemplate as _jsxTemplate'];
  if (usedAttr) helpers.push('jsxAttr as _jsxAttr');
  if (usedEscape) helpers.push('jsxEscape as _jsxEscape');
  const prelude = [
    `import { ${helpers.join(', ')} } from 'preact/jsx-runtime';`,
    ...templates.map((template) => `const ${template.name} = [${template.strings.map((value) => JSON.stringify(value)).join(', ')}];`),
  ].join('\n');

  return `${code.slice(0, lastImportEnd)}\n${prelude}\n${code.slice(lastImportEnd)}`;
}

const preactPrecompilePlugin = {
  name: 'pbssr-preact-precompile',
  setup(buildApi) {
    buildApi.onLoad({ filter: /items-1000-preact-precompiled\.tsx$/ }, (args) => {
      const source = readFileSync(args.path, 'utf8');
      const transformed = transformPreactPrecompile(source, args.path);
      if (transformed === null) {
        throw new Error(`precompile transform found no intrinsic JSX in ${args.path}`);
      }
      return { contents: transformed, loader: 'tsx' };
    });
  },
};

const vueSfcPlugin = {
  name: 'pbssr-vue-sfc',
  setup(buildApi) {
    buildApi.onLoad({ filter: /\.vue$/ }, (args) => {
      const source = readFileSync(args.path, 'utf8');
      const { descriptor, errors } = parseVueSfc(source, { filename: args.path });
      if (errors.length > 0) {
        throw new Error(`Vue SFC parse failed for ${args.path}: ${errors.join('; ')}`);
      }
      const id = createHash('sha256').update(args.path).digest('hex').slice(0, 8);
      const compiled = compileVueScript(descriptor, {
        id,
        inlineTemplate: true,
        templateOptions: { ssr: true },
      });
      return { contents: compiled.content, loader: 'ts' };
    });
  },
};

async function buildSvelteItemsFixture() {
  const root = path.join(fixtureRoot, 'src/items-svelte');
  await viteBuild({
    configFile: false,
    root,
    mode: 'production',
    logLevel: 'warn',
    plugins: [svelteGojaServerPlugin, svelte({ compilerOptions: { experimental: { async: true } } })],
    build: {
      ssr: path.join(root, 'entry-server.ts'),
      outDir: path.join(fixtureRoot, 'dist/items-svelte/server/ssr'),
      emptyOutDir: true,
      copyPublicDir: false,
      target: 'es2020',
      minify: false,
      sourcemap: false,
      rollupOptions: {
        output: {
          format: 'iife',
          name: '__PB_SSR__',
          inlineDynamicImports: true,
          entryFileNames: 'entry-server.cjs',
          footer: "if (typeof globalThis !== 'undefined' && typeof __PB_SSR__ !== 'undefined') { globalThis.__PB_SSR__ = __PB_SSR__; }",
        },
      },
    },
    ssr: {
      noExternal: true,
      target: 'node',
      resolve: { conditions: ['node', 'import', 'default'] },
    },
  });
}

async function buildSolidItemsFixture() {
  const root = path.join(fixtureRoot, 'src/items-solid');
  await viteBuild({
    configFile: false,
    root,
    mode: 'production',
    logLevel: 'warn',
    plugins: [solid({ ssr: true })],
    build: {
      ssr: path.join(root, 'entry-server.tsx'),
      outDir: path.join(fixtureRoot, 'dist/items-solid/server/ssr'),
      emptyOutDir: true,
      copyPublicDir: false,
      target: 'es2020',
      minify: false,
      sourcemap: false,
      rollupOptions: {
        output: {
          format: 'iife',
          name: '__PB_SSR__',
          inlineDynamicImports: true,
          entryFileNames: 'entry-server.cjs',
          footer: "if (typeof globalThis !== 'undefined' && typeof __PB_SSR__ !== 'undefined') { globalThis.__PB_SSR__ = __PB_SSR__; }",
        },
      },
    },
    ssr: {
      noExternal: true,
      target: 'node',
      resolve: { conditions: ['node', 'import', 'default'] },
    },
  });
}

const nodeStreamStubPath = fileURLToPath(new URL('../../js/node-stream-stub.ts', import.meta.url));
const nodeStreamStubPlugin = {
  name: 'pbssr-node-stream-stub',
  setup(buildApi) {
    buildApi.onResolve({ filter: /^(?:node:)?stream$/ }, () => ({
      path: nodeStreamStubPath,
    }));
  },
};

const sharedConfig = {
  bundle: true,
  format: 'iife',
  globalName: '__PB_SSR__',
  target: 'es2020',
  platform: 'browser',
  nodePaths: [path.join(fixtureRoot, 'node_modules')],
  conditions: ['worker', 'browser', 'module', 'import', 'default'],
  define: {
    'process.env.NODE_ENV': '"production"',
    __VUE_OPTIONS_API__: 'true',
    __VUE_PROD_DEVTOOLS__: 'false',
    __VUE_PROD_HYDRATION_MISMATCH_DETAILS__: 'false',
  },
  footer: {
    js: "if (typeof globalThis !== 'undefined' && typeof __PB_SSR__ !== 'undefined') { globalThis.__PB_SSR__ = __PB_SSR__; }",
  },
  logLevel: 'info',
};

const entries = [
  { entryPoints: ['src/vue-app.ts'], outfile: 'dist/vue-app.cjs' },
  {
    entryPoints: ['src/react-string.tsx'],
    outfile: 'dist/react-string.cjs',
    jsx: 'automatic',
  },
  {
    entryPoints: ['src/react-stream.tsx'],
    outfile: 'dist/react-stream.cjs',
    jsx: 'automatic',
  },
  {
    entryPoints: ['src/react-prod.tsx'],
    outfile: 'dist/react-prod.cjs',
    jsx: 'automatic',
  },
  {
    entryPoints: ['src/preact-app.tsx'],
    outfile: 'dist/preact-app.cjs',
    jsx: 'automatic',
    jsxImportSource: 'preact',
  },
  {
    entryPoints: ['src/web-platform.ts'],
    outfile: 'dist/web-platform.cjs',
  },
  {
    entryPoints: ['src/react-document-modes.tsx'],
    outfile: 'dist/react-document-modes.cjs',
    jsx: 'automatic',
    plugins: [nodeStreamStubPlugin],
  },
  {
    entryPoints: ['src/items-1000.tsx'],
    outfile: 'dist/items-1000.cjs',
    jsx: 'automatic',
  },
  {
    entryPoints: ['src/items-1000-app.tsx'],
    outfile: 'dist/items-1000-app.cjs',
    jsx: 'automatic',
  },
  {
    entryPoints: ['src/items-1000-preact.tsx'],
    outfile: 'dist/items-1000-preact.cjs',
    jsx: 'automatic',
    jsxImportSource: 'preact',
  },
  {
    entryPoints: ['src/items-1000-preact-precompiled.tsx'],
    outfile: 'dist/items-1000-preact-precompiled.cjs',
    jsx: 'automatic',
    jsxImportSource: 'preact',
    plugins: [preactPrecompilePlugin],
  },
  {
    entryPoints: ['src/items-1000-plain.ts'],
    outfile: 'dist/items-1000-plain.cjs',
  },
  {
    entryPoints: ['src/items-1000-plain-fast.ts'],
    outfile: 'dist/items-1000-plain-fast.cjs',
  },
  {
    entryPoints: ['src/bootstrap-hydrate.ts'],
    outfile: 'dist/bootstrap-hydrate.cjs',
  },
  {
    entryPoints: ['src/items-vue/entry-server.ts'],
    outfile: 'dist/items-1000-vue.cjs',
    plugins: [vueSfcPlugin],
  },
  {
    entryPoints: ['src/items-1000-stream.tsx'],
    outfile: 'dist/items-1000-stream.cjs',
    jsx: 'automatic',
  },
];

await Promise.all(
  entries.map((entry) =>
    build({
      ...sharedConfig,
      ...entry,
    })
  )
);

await Promise.all([buildSvelteFixture(), buildSolidFixture(), buildSvelteItemsFixture(), buildSolidItemsFixture()]);
