export interface DocumentOptions {
  rootId?: string;
  bootstrapId?: string;
  /** Vite's conventional SSR outlet. Empty-root div templates remain supported. */
  outlet?: string;
  /** Optional head marker (single or paired comment like `<!--NAME-->...<!--/NAME-->`). */
  headMarker?: string;
}

export interface DocumentPage<T> {
  html: string;
  headHtml?: string;
  bootstrap?: T;
  status?: number;
  headers?: HeadersInit;
}

export interface StreamDocumentPage<T = unknown> {
  stream: ReadableStream<Uint8Array>;
  headHtml?: string;
  bootstrap?: T;
  status?: number;
  headers?: HeadersInit;
}

export function escapeHtml(value: string): string {
  return value.replace(/[&<>"']/g, (character) => ({
    '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;',
  })[character]!);
}

function escapeDocumentId(value: string): string {
  // The HTML parser normalizes literal carriage returns before reading attributes.
  return escapeHtml(value).replace(/\r/g, '&#13;');
}

/** Serialize JSON that can be embedded in an application/json script safely. */
export function serializeBootstrap(value: unknown): string {
  const json = JSON.stringify(value);
  if (json === undefined) throw new TypeError('pbssr: bootstrap must be JSON-serializable');
  return json.replace(/[<>&\u2028\u2029]/g, (character) =>
    '\\u' + character.charCodeAt(0).toString(16).padStart(4, '0'));
}

interface Replacement {
  index: number;
  length: number;
  value: string;
}

function resolveCommentBlock(
  template: string,
  startMarker: string,
  endMarker: string,
  headHtml: string,
): Replacement {
  if (template.split(startMarker).length !== 2) {
    throw new Error('pbssr: document template requires exactly one head marker');
  }
  const startIndex = template.indexOf(startMarker);
  const endCount = template.split(endMarker).length - 1;
  if (endCount === 0) {
    return { index: startIndex, length: startMarker.length, value: headHtml };
  }
  if (endCount !== 1) {
    throw new Error('pbssr: document template requires exactly one closing head marker');
  }
  const endIndex = template.indexOf(endMarker);
  if (endIndex < startIndex + startMarker.length) {
    throw new Error('pbssr: closing head marker must appear after opening head marker');
  }
  return { index: startIndex, length: endIndex + endMarker.length - startIndex, value: headHtml };
}

function resolveHeadReplacement(
  template: string,
  headHtml: string,
  headMarker?: string,
): Replacement | undefined {
  if (headMarker !== undefined) {
    if (!headMarker) {
      throw new Error('pbssr: document template requires a non-empty head marker');
    }
    const commentMatch = /^<!--(\s*)(.+?)(\s*)-->$/.exec(headMarker);
    if (commentMatch) {
      const endMarker = `<!--${commentMatch[1]}/${commentMatch[2]}${commentMatch[3]}-->`;
      return resolveCommentBlock(template, headMarker, endMarker, headHtml);
    }
    if (template.split(headMarker).length !== 2) {
      throw new Error('pbssr: document template requires exactly one head marker');
    }
    return { index: template.indexOf(headMarker), length: headMarker.length, value: headHtml };
  }

  if (template.includes('<!--pbssr-head-->')) {
    return resolveCommentBlock(template, '<!--pbssr-head-->', '<!--/pbssr-head-->', headHtml);
  }

  if (!headHtml) return undefined;

  const closingHeads = [...template.matchAll(/<\/head>/gi)];
  if (closingHeads.length !== 1) {
    throw new Error('pbssr: document template requires exactly one </head> tag when injecting headHtml');
  }
  return { index: closingHeads[0]!.index!, length: 0, value: headHtml };
}

function applyReplacements(text: string, replacements: Replacement[]): string {
  const sorted = [...replacements].sort((a, b) => b.index - a.index);
  let result = text;
  for (const replacement of sorted) {
    result = result.slice(0, replacement.index) + replacement.value + result.slice(replacement.index + replacement.length);
  }
  return result;
}

function splitDocumentTemplate<T>(
  template: string,
  page: Pick<DocumentPage<T>, 'headHtml' | 'bootstrap'>,
  options: DocumentOptions = {},
): { prefix: string; suffix: string } {
  const rootId = options.rootId ?? 'root';
  // Match the existing template spelling, then encode the ID when emitting the root.
  const emptyRoot = `<div id="${escapeHtml(rootId)}"></div>`;
  const outlet = options.outlet ?? '<!--ssr-outlet-->';
  const usingOutlet = options.outlet !== undefined || template.includes(outlet);
  const root = usingOutlet ? outlet : emptyRoot;
  if (!root || options.headMarker === root || template.split(root).length !== 2) {
    throw new Error('pbssr: document template requires exactly one root/outlet');
  }
  const bootstrap = page.bootstrap === undefined ? '' :
    `\n<script id="${escapeDocumentId(options.bootstrapId ?? '__PB_SSR_DATA__')}" type="application/json">${serializeBootstrap(page.bootstrap)}</script>`;

  const rootIndex = template.indexOf(root);
  const afterRootOffset = rootIndex + root.length;
  const beforeRoot = template.slice(0, rootIndex);
  const afterRoot = template.slice(afterRootOffset);

  const beforeReplacements: Replacement[] = [];
  const afterReplacements: Replacement[] = [];

  const headReplacement = resolveHeadReplacement(template, page.headHtml ?? '', options.headMarker);
  if (headReplacement) {
    if (headReplacement.index + headReplacement.length <= rootIndex) {
      beforeReplacements.push(headReplacement);
    } else if (headReplacement.index >= afterRootOffset) {
      afterReplacements.push({
        index: headReplacement.index - afterRootOffset,
        length: headReplacement.length,
        value: headReplacement.value,
      });
    } else {
      throw new Error('pbssr: head marker cannot overlap root/outlet');
    }
  }

  if (usingOutlet && bootstrap) {
    const closingBody = afterRoot.toLowerCase().lastIndexOf('</body>');
    afterReplacements.push({
      index: closingBody < 0 ? afterRoot.length : closingBody,
      length: 0,
      value: bootstrap,
    });
  }

  const resolvedBefore = applyReplacements(beforeRoot, beforeReplacements);
  const resolvedAfter = applyReplacements(afterRoot, afterReplacements);

  return usingOutlet
    ? { prefix: resolvedBefore, suffix: resolvedAfter }
    : { prefix: `${resolvedBefore}<div id="${escapeDocumentId(rootId)}">`, suffix: `</div>${bootstrap}${resolvedAfter}` };
}

function buildDocumentHeaders(initHeaders?: HeadersInit): Headers {
  const headers = new Headers(initHeaders);
  if (!headers.has('content-type')) headers.set('content-type', 'text/html; charset=utf-8');
  return headers;
}

/** Assemble an HTML document and its hydration state without rescanning inserted content. */
export function renderDocument<T>(
  template: string,
  page: DocumentPage<T>,
  options: DocumentOptions = {},
): Response {
  const { prefix, suffix } = splitDocumentTemplate(template, page, options);
  return new Response(prefix + page.html + suffix, {
    status: page.status ?? 200,
    headers: buildDocumentHeaders(page.headers),
  });
}

/** Stream an HTML body into a document template with optional head and bootstrap state. */
export function renderDocumentStream<T = unknown>(
  template: string,
  page: StreamDocumentPage<T>,
  options: DocumentOptions = {},
): Response {
  const { prefix, suffix } = splitDocumentTemplate(template, page, options);
  const encoder = new TextEncoder();
  const prefixBytes = encoder.encode(prefix);
  const suffixBytes = encoder.encode(suffix);
  const reader = page.stream.getReader();

  const body = new ReadableStream<Uint8Array>({
    start(controller) {
      if (prefixBytes.byteLength > 0) {
        controller.enqueue(prefixBytes);
      }
    },
    async pull(controller) {
      try {
        for (;;) {
          const { done, value } = await reader.read();
          if (done) {
            if (suffixBytes.byteLength > 0) {
              controller.enqueue(suffixBytes);
            }
            controller.close();
            return;
          }
          if (value && value.byteLength > 0) {
            controller.enqueue(value);
            return;
          }
        }
      } catch (err) {
        await reader.cancel(err).catch(() => {});
        throw err;
      }
    },
    cancel(reason) {
      return reader.cancel(reason);
    },
  });

  return new Response(body, {
    status: page.status ?? 200,
    headers: buildDocumentHeaders(page.headers),
  });
}

const LEADING_HEAD_TAG = /^\s*(?:<(title)\b((?:[^>"']|"[^"]*"|'[^']*')*)>([\s\S]*?)<\/title>|<(meta|link)\b((?:[^>"']|"[^"]*"|'[^']*')*?)\s*\/?>)/i;

/** Move leading renderer-hoisted title/meta/link tags outside the hydration root. */
export function extractHoistedHeadTags(rawHtml: string, markerAttribute = 'data-pbssr-head'): { headHtml: string; bodyHtml: string } {
  if (!/^data-[a-z][a-z0-9-]*$/.test(markerAttribute)) throw new TypeError('pbssr: invalid head marker attribute');
  const tags: string[] = [];
  let rest = rawHtml;
  for (;;) {
    const match = LEADING_HEAD_TAG.exec(rest);
    if (!match) break;
    const attributes = (match[1] ? match[2] : match[5]) ?? '';
    const marker = new RegExp(`\\b${markerAttribute}\\b`, 'i').test(attributes) ? '' : ` ${markerAttribute}`;
    tags.push(match[1]
      ? `<title${marker}${attributes}>${match[3] ?? ''}</title>`
      : `<${match[4]!.toLowerCase()}${marker}${attributes}>`);
    rest = rest.slice(match[0].length);
  }
  return { headHtml: tags.join('\n'), bodyHtml: rest };
}

export interface TemplateInlineScript {
  type?: string;
  content: string;
}

export interface TemplateAssets {
  /** External executable `<script src="...">` URLs (including Vite hashed entries and `/@vite/client`). */
  scripts: string[];
  /** `<link rel="stylesheet" href="...">` URLs from the template. */
  stylesheets: string[];
  /** `<link rel="modulepreload" href="...">` URLs from the template. */
  modulePreloads: string[];
  /** Executable inline `<script>` blocks (such as Vite dev's React Refresh preamble). */
  inlineScripts: TemplateInlineScript[];
}

const HTML_COMMENT = /<!--[\s\S]*?-->/g;
const ATTR_PAIR = /([a-zA-Z_:][-a-zA-Z0-9_:.]*)(?:\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'=<>`]+)))?/g;
const LINK_TAG = /<link\b((?:[^>"']|"[^"]*"|'[^']*')*?)\s*\/?>/gi;
const SCRIPT_TAG = /<script\b((?:[^>"']|"[^"]*"|'[^']*')*)>([\s\S]*?)<\/script>/gi;
const EXECUTABLE_SCRIPT_TYPES = new Set(['', 'module', 'text/javascript', 'application/javascript']);

function decodeHtmlAttr(value: string): string {
  return value
    .replace(/&amp;/g, '&')
    .replace(/&quot;/g, '"')
    .replace(/&#39;|&apos;/g, "'")
    .replace(/&lt;/g, '<')
    .replace(/&gt;/g, '>');
}

function parseTagAttributes(rawAttrs: string): Map<string, string> {
  const attrs = new Map<string, string>();
  ATTR_PAIR.lastIndex = 0;
  for (let match = ATTR_PAIR.exec(rawAttrs); match !== null; match = ATTR_PAIR.exec(rawAttrs)) {
    const name = match[1]!.toLowerCase();
    const rawValue = match[2] ?? match[3] ?? match[4] ?? '';
    attrs.set(name, decodeHtmlAttr(rawValue));
  }
  return attrs;
}

/**
 * Extract Vite-built client script, stylesheet, modulepreload, and inline script assets
 * from `context.template` for full-document renderers (such as TanStack Router or `renderReactStream`).
 */
export function extractTemplateAssets(template: string): TemplateAssets {
  const cleaned = template.replace(HTML_COMMENT, '');
  const scripts: string[] = [];
  const stylesheets: string[] = [];
  const modulePreloads: string[] = [];
  const inlineScripts: TemplateInlineScript[] = [];
  const seenScripts = new Set<string>();
  const seenStylesheets = new Set<string>();
  const seenPreloads = new Set<string>();

  LINK_TAG.lastIndex = 0;
  for (let match = LINK_TAG.exec(cleaned); match !== null; match = LINK_TAG.exec(cleaned)) {
    const attrs = parseTagAttributes(match[1] ?? '');
    const href = attrs.get('href')?.trim();
    if (!href) continue;
    const relTokens = (attrs.get('rel') ?? '').toLowerCase().split(/\s+/).filter(Boolean);
    if (relTokens.includes('stylesheet') && !seenStylesheets.has(href)) {
      seenStylesheets.add(href);
      stylesheets.push(href);
    } else if (relTokens.includes('modulepreload') && !seenPreloads.has(href)) {
      seenPreloads.add(href);
      modulePreloads.push(href);
    }
  }

  SCRIPT_TAG.lastIndex = 0;
  for (let match = SCRIPT_TAG.exec(cleaned); match !== null; match = SCRIPT_TAG.exec(cleaned)) {
    const attrs = parseTagAttributes(match[1] ?? '');
    const rawType = attrs.get('type')?.trim();
    const normalizedType = (rawType ?? '').toLowerCase().split(';', 1)[0]!.trim();
    if (!EXECUTABLE_SCRIPT_TYPES.has(normalizedType)) continue;

    const src = attrs.get('src')?.trim();
    if (src) {
      if (!seenScripts.has(src)) {
        seenScripts.add(src);
        scripts.push(src);
      }
      continue;
    }
    const content = (match[2] ?? '').trim();
    if (content) {
      inlineScripts.push(rawType ? { type: rawType, content } : { content });
    }
  }

  return { scripts, stylesheets, modulePreloads, inlineScripts };
}

export type RequestHandler<Context = unknown> = (request: Request, context: Context) => Response | Promise<Response>;

function isStreamDocumentPage<T>(
  page: DocumentPage<T> | StreamDocumentPage<T>,
): page is StreamDocumentPage<T> {
  return 'stream' in page && page.stream instanceof ReadableStream;
}

/** Adapt page renderers while preserving framework-owned Responses without modification. */
export function createRequestHandler<Context = unknown, State = unknown>(
  render: (
    request: Request,
    context: Context,
  ) => Response | DocumentPage<State> | StreamDocumentPage<State> | Promise<Response | DocumentPage<State> | StreamDocumentPage<State>>,
  options: DocumentOptions = {},
): RequestHandler<Context> {
  return async (request, context) => {
    const result = await render(request, context);
    if (result instanceof Response) return result;
    const template = context && typeof context === 'object' && 'template' in context ? context.template : undefined;
    if (typeof template !== 'string') throw new TypeError('pbssr: page rendering requires context.template');
    if (isStreamDocumentPage(result)) {
      return renderDocumentStream(template, result, options);
    }
    return renderDocument(template, result, options);
  };
}
