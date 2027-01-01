import fs from 'node:fs';
import { unified } from 'unified';
import remarkParse from 'remark-parse';
import remarkGfm from 'remark-gfm';
import remarkRehype from 'remark-rehype';
import rehypeSlug from 'rehype-slug';
import rehypeHighlight from 'rehype-highlight';

const processor = unified()
  .use(remarkParse)
  .use(remarkGfm)
  // allowDangerousHtml stays false: raw authored HTML is never parsed or executed.
  .use(remarkRehype)
  .use(rehypeSlug)
  .use(rehypeHighlight, { detect: false, plainText: ['text', 'txt'] });

const CALLOUT_PREFIX = /^(Note|Tip):\s+/i;

function textContent(node) {
  if (!node) return '';
  if (node.type === 'text') return node.value ?? '';
  if (Array.isArray(node.children)) {
    return node.children.map(textContent).join('');
  }
  return '';
}

function parseFenceTitle(meta) {
  if (typeof meta !== 'string') return undefined;
  const match = /\btitle="([^"]+)"/.exec(meta) ?? /\btitle='([^']+)'/.exec(meta);
  return match ? match[1] : undefined;
}

function extractLanguage(classNames) {
  if (!Array.isArray(classNames)) return 'text';
  for (const name of classNames) {
    if (typeof name === 'string' && name.startsWith('language-')) {
      return name.slice('language-'.length).toLowerCase() || 'text';
    }
  }
  return 'text';
}

function extractCallout(node) {
  const firstP = node.children?.find((child) => child.type === 'element' && child.tagName === 'p');
  const firstText = firstP?.children?.[0];
  if (!firstText || firstText.type !== 'text') return undefined;
  const match = CALLOUT_PREFIX.exec(firstText.value);
  if (!match) return undefined;
  firstText.value = firstText.value.slice(match[0].length);
  return match[1].toLowerCase();
}

function sanitizeProps(raw) {
  if (!raw || typeof raw !== 'object') return undefined;
  const out = {};
  for (const [key, value] of Object.entries(raw)) {
    if (value == null || value === false) continue;
    if (key === 'className') {
      const cls = Array.isArray(value) ? value.join(' ').trim() : String(value).trim();
      if (cls) out.className = cls;
    } else if (
      key === 'id' ||
      key === 'href' ||
      key === 'title' ||
      key === 'colSpan' ||
      key === 'rowSpan' ||
      key === 'align' ||
      key === 'start'
    ) {
      out[key] = value;
    }
  }
  return Object.keys(out).length > 0 ? out : undefined;
}

function toDocNodes(nodes, headings) {
  if (!Array.isArray(nodes)) return [];
  const result = [];

  for (const node of nodes) {
    if (node.type === 'text') {
      if (node.value !== '') {
        result.push({ type: 'text', value: node.value });
      }
      continue;
    }
    if (node.type !== 'element') continue;

    const tag = node.tagName;
    const meta = {};

    if (tag === 'h1' || tag === 'h2' || tag === 'h3') {
      const level = Number(tag[1]);
      const id = typeof node.properties?.id === 'string' ? node.properties.id : '';
      const text = textContent(node).trim();
      if (id && text) {
        headings.push({ level, id, text });
        meta.headingText = text;
      }
    } else if (tag === 'blockquote') {
      const callout = extractCallout(node);
      if (callout) meta.callout = callout;
    } else if (tag === 'pre') {
      const code = node.children?.find((child) => child.type === 'element' && child.tagName === 'code');
      if (code) {
        meta.lang = extractLanguage(code.properties?.className);
        const title = parseFenceTitle(code.data?.meta);
        if (title) meta.title = title;
        meta.rawCode = textContent(code).replace(/\n$/, '');
      }
    }

    const children = toDocNodes(node.children, headings);
    const props = sanitizeProps(node.properties);
    const entry = { type: 'element', tag };
    if (props) entry.props = props;
    if (children.length > 0) entry.children = children;
    if (Object.keys(meta).length > 0) entry.meta = meta;
    result.push(entry);
  }

  return result;
}

export async function compileMarkdown(source) {
  const mdast = processor.parse(source);
  const hast = await processor.run(mdast);
  const headings = [];
  const children = toDocNodes(hast.children, headings);
  return { headings, children };
}

const DOC_QUERY_SUFFIX = '?doc';

/** Vite plugin that compiles *.md?doc files at build time in Node for client and Goja SSR bundles. */
export function docsMarkdownPlugin() {
  return {
    name: 'docs-markdown',
    enforce: 'pre',
    async load(id) {
      if (!id.endsWith(`.md${DOC_QUERY_SUFFIX}`)) return null;
      const filePath = id.slice(0, -DOC_QUERY_SUFFIX.length);
      this.addWatchFile(filePath);
      const source = await fs.promises.readFile(filePath, 'utf8');
      const compiled = await compileMarkdown(source);
      return `export default ${JSON.stringify(compiled)};`;
    },
  };
}
