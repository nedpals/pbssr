export interface DocumentOptions {
  rootId?: string;
  bootstrapId?: string;
  /** Optional CSP nonce applied to the serialized bootstrap `<script>` element. */
  nonce?: string;
  /** Vite's conventional SSR outlet. Empty-root div templates remain supported. */
  outlet?: string;
  /** Optional head marker (single or paired comment like `<!--NAME-->...<!--/NAME-->`). */
  headMarker?: string;
}

export type RenderMode = 'full' | 'head-only' | 'shell';

export interface BootstrapScriptOptions {
  id?: string;
  nonce?: string;
}

export interface DocumentPage<T> {
  html: string;
  headHtml?: string;
  bootstrap?: T;
  /**
   * Pre-serialized JSON for the bootstrap script. Mutually exclusive with
   * `bootstrap`; the caller must ensure it is valid JSON for the exact selected
   * public snapshot. Escaping only protects the script context.
   */
  rawBootstrap?: string;
  status?: number;
  headers?: HeadersInit;
  /** Optional per-request CSP nonce for the serialized bootstrap script. */
  nonce?: string;
}

export interface HeadOnlyDocumentPage {
  headHtml?: string;
  status?: number;
  headers?: HeadersInit;
}

export interface ShellDocumentPage {
  headHtml?: string;
  status?: number;
  headers?: HeadersInit;
}

export interface HtmlResponseOptions {
  status?: number;
  headers?: HeadersInit;
  /** Prepend `<!doctype html>` when missing. @default true */
  doctype?: boolean;
}

export type RenderDocumentModeInput<T = unknown> =
  | ({ mode: 'full' } & DocumentPage<T>)
  | ({ mode: 'head-only' } & HeadOnlyDocumentPage)
  | ({ mode: 'shell' } & ShellDocumentPage);

export interface StreamDocumentPage<T = unknown> {
  stream: ReadableStream<Uint8Array>;
  headHtml?: string;
  bootstrap?: T;
  /**
   * Pre-serialized JSON for the bootstrap script. Mutually exclusive with
   * `bootstrap`; the caller must ensure it is valid JSON for the exact selected
   * public snapshot. Escaping only protects the script context.
   */
  rawBootstrap?: string;
  status?: number;
  headers?: HeadersInit;
  /** Optional per-request CSP nonce for the serialized bootstrap script. */
  nonce?: string;
}

const HTML_ESCAPE_TEST = /[&<>"']/;
const HTML_ESCAPE_RE = /[&<>"']/g;
const HTML_ESCAPE_MAP: Record<string, string> = {
  '&': '&amp;',
  '<': '&lt;',
  '>': '&gt;',
  '"': '&quot;',
  "'": '&#39;',
};

export function escapeHtml(value: string): string {
  if (!HTML_ESCAPE_TEST.test(value)) return value;
  return value.replace(HTML_ESCAPE_RE, (character) => HTML_ESCAPE_MAP[character]!);
}

function escapeDocumentId(value: string): string {
  // The HTML parser normalizes literal carriage returns before reading attributes.
  return escapeHtml(value).replace(/\r/g, '&#13;');
}

const BOOTSTRAP_ESCAPE_TEST = /[<>&\u2028\u2029]/;
const BOOTSTRAP_ESCAPE_RE = /[<>&\u2028\u2029]/g;
const BOOTSTRAP_ESCAPE_MAP: Record<string, string> = {
  '<': '\\u003c',
  '>': '\\u003e',
  '&': '\\u0026',
  '\u2028': '\\u2028',
  '\u2029': '\\u2029',
};

/** Escape raw JSON for safe embedding in an application/json script element. */
export function escapeRawBootstrapJson(rawJson: string): string {
  if (typeof rawJson !== 'string') {
    throw new TypeError('pbssr: escapeRawBootstrapJson requires a string');
  }
  if (!BOOTSTRAP_ESCAPE_TEST.test(rawJson)) return rawJson;
  return rawJson.replace(BOOTSTRAP_ESCAPE_RE, (character) => BOOTSTRAP_ESCAPE_MAP[character]!);
}

/** Serialize JSON that can be embedded in an application/json script safely. */
export function serializeBootstrap(value: unknown): string {
  const json = JSON.stringify(value);
  if (json === undefined) throw new TypeError('pbssr: bootstrap must be JSON-serializable');
  return escapeRawBootstrapJson(json);
}

function buildBootstrapScript(
  content: string,
  options: string | BootstrapScriptOptions = {},
): string {
  const opts = typeof options === 'string' ? { id: options } : options;
  const id = escapeDocumentId(opts.id ?? '__PB_SSR_DATA__');
  const nonceAttr = opts.nonce ? ` nonce="${escapeDocumentId(opts.nonce)}"` : '';
  return `<script id="${id}" type="application/json"${nonceAttr}>${content}</script>`;
}

/** Build an XSS-safe `application/json` bootstrap `<script>` element string. */
export function createBootstrapScript(
  value: unknown,
  options: string | BootstrapScriptOptions = {},
): string {
  return buildBootstrapScript(serializeBootstrap(value), options);
}

/**
 * Build an XSS-safe bootstrap `<script>` element from pre-serialized JSON.
 * The caller must ensure `rawJson` is valid JSON for the exact selected public
 * snapshot; escaping only protects the script context.
 */
export function createRawBootstrapScript(
  rawJson: string,
  options: string | BootstrapScriptOptions = {},
): string {
  return buildBootstrapScript(escapeRawBootstrapJson(rawJson), options);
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

function createPageBootstrapScript<T>(
  page: Pick<DocumentPage<T>, 'bootstrap' | 'rawBootstrap' | 'nonce'>,
  options: DocumentOptions,
): string {
  if (page.bootstrap !== undefined && page.rawBootstrap !== undefined) {
    throw new TypeError('pbssr: page cannot provide both bootstrap and rawBootstrap');
  }
  const scriptOptions = { id: options.bootstrapId, nonce: page.nonce ?? options.nonce };
  if (page.rawBootstrap !== undefined) {
    return `\n${createRawBootstrapScript(page.rawBootstrap, scriptOptions)}`;
  }
  if (page.bootstrap !== undefined) {
    return `\n${createBootstrapScript(page.bootstrap, scriptOptions)}`;
  }
  return '';
}

function splitDocumentTemplate<T>(
  template: string,
  page: Pick<DocumentPage<T>, 'headHtml' | 'bootstrap' | 'rawBootstrap' | 'nonce'>,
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
  const bootstrap = createPageBootstrapScript(page, options);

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

function assembleHeadAndEmptyBody(
  template: string,
  headHtml: string | undefined,
  options: DocumentOptions = {},
): string {
  if (typeof template !== 'string' || template.length === 0) {
    throw new TypeError('pbssr: document template must be a non-empty string');
  }

  const outlet = options.outlet ?? '<!--ssr-outlet-->';
  const usingOutlet = options.outlet !== undefined || template.includes(outlet);
  const replacements: Replacement[] = [];
  let rootRange: { start: number; end: number } | undefined;

  if (usingOutlet) {
    if (!outlet || options.headMarker === outlet || template.split(outlet).length !== 2) {
      throw new Error('pbssr: document template requires exactly one root/outlet');
    }
    const idx = template.indexOf(outlet);
    rootRange = { start: idx, end: idx + outlet.length };
    replacements.push({ index: idx, length: outlet.length, value: '' });
  } else if (options.rootId !== undefined) {
    const emptyRoot = `<div id="${escapeHtml(options.rootId)}"></div>`;
    if (options.headMarker === emptyRoot || template.split(emptyRoot).length !== 2) {
      throw new Error('pbssr: document template requires exactly one root/outlet');
    }
    const idx = template.indexOf(emptyRoot);
    rootRange = { start: idx, end: idx + emptyRoot.length };
  }

  if (headHtml !== undefined) {
    const headReplacement = resolveHeadReplacement(template, headHtml, options.headMarker);
    if (headReplacement) {
      if (
        rootRange &&
        headReplacement.index < rootRange.end &&
        headReplacement.index + headReplacement.length > rootRange.start
      ) {
        throw new Error('pbssr: head marker cannot overlap root/outlet');
      }
      replacements.push(headReplacement);
    }
  }

  return applyReplacements(template, replacements);
}

/**
 * Wrap a complete HTML document string in an HTML `Response`, ensuring a
 * `<!doctype html>` prefix (unless disabled) and default UTF-8 HTML content type.
 */
export function createHtmlResponse(
  html: string,
  options: HtmlResponseOptions = {},
): Response {
  const needsDoctype = options.doctype !== false && !/^\s*<!doctype\s+html\b/i.test(html);
  return new Response(needsDoctype ? `<!doctype html>${html}` : html, {
    status: options.status ?? 200,
    headers: buildDocumentHeaders(options.headers),
  });
}

/**
 * Render head/SEO metadata into `template` without rendering full body markup
 * or emitting any bootstrap payload. Route metadata and privacy policies remain
 * application-owned.
 */
export function renderHeadOnlyDocument(
  template: string,
  page: HeadOnlyDocumentPage = {},
  options: DocumentOptions = {},
): Response {
  const html = assembleHeadAndEmptyBody(template, page.headHtml, options);
  return new Response(html, {
    status: page.status ?? 200,
    headers: buildDocumentHeaders(page.headers),
  });
}

/**
 * Render a client/offline shell HTML document from `template`, preserving
 * template assets, branding, fallback head (unless `headHtml` is explicitly
 * provided), status, and headers without emitting body markup or bootstrap data.
 */
export function renderShellDocument(
  template: string,
  page: ShellDocumentPage = {},
  options: DocumentOptions = {},
): Response {
  const html = assembleHeadAndEmptyBody(template, page.headHtml, options);
  return new Response(html, {
    status: page.status ?? 200,
    headers: buildDocumentHeaders(page.headers),
  });
}

/**
 * Framework-neutral document renderer dispatching across `full`, `head-only`,
 * and `shell` render modes while keeping routing, metadata, and privacy policies
 * application-owned.
 */
export function renderDocumentMode<T = unknown>(
  template: string,
  input: RenderDocumentModeInput<T>,
  options: DocumentOptions = {},
): Response {
  switch (input.mode) {
    case 'full':
      return renderDocument(template, input, options);
    case 'head-only':
      return renderHeadOnlyDocument(
        template,
        { headHtml: input.headHtml, status: input.status, headers: input.headers },
        options,
      );
    case 'shell':
      return renderShellDocument(
        template,
        { headHtml: input.headHtml, status: input.status, headers: input.headers },
        options,
      );
    default: {
      const unknownMode = (input as { mode?: unknown }).mode;
      throw new TypeError(`pbssr: unsupported render mode ${JSON.stringify(unknownMode)}`);
    }
  }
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
  attributes?: Record<string, string>;
}

export interface TemplateLinkAsset {
  rel: 'stylesheet' | 'modulepreload';
  href: string;
  attributes?: Record<string, string>;
}

export type TemplateScriptAsset =
  | {
      src: string;
      type?: string;
      attributes?: Record<string, string>;
    }
  | {
      content: string;
      type?: string;
      attributes?: Record<string, string>;
    };

export interface TemplateAssets {
  /** External executable `<script src="...">` URLs (including Vite hashed entries and `/@vite/client`). */
  scripts: string[];
  /** `<link rel="stylesheet" href="...">` URLs from the template. */
  stylesheets: string[];
  /** `<link rel="modulepreload" href="...">` URLs from the template. */
  modulePreloads: string[];
  /** Executable inline `<script>` blocks (such as Vite dev's React Refresh preamble). */
  inlineScripts: TemplateInlineScript[];
  /** Ordered stylesheet and modulepreload links preserving template order and safe attributes. */
  headAssets: TemplateLinkAsset[];
  /** Ordered executable inline and external scripts preserving template order and safe attributes. */
  bodyAssets: TemplateScriptAsset[];
}

const ATTR_PAIR = /([a-zA-Z_:][-a-zA-Z0-9_:.]*)(?:\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'=<>`]+)))?/g;
// Consume comments and script bodies as units so their contents are not scanned for assets.
const TEMPLATE_ASSET_TAG = /<!--[\s\S]*?-->|<link\b((?:[^>"']|"[^"]*"|'[^']*')*?)\s*\/?>|<script\b((?:[^>"']|"[^"]*"|'[^']*')*)>([\s\S]*?)<\/script>/gi;
const EXECUTABLE_SCRIPT_TYPES = new Set(['', 'module', 'text/javascript', 'application/javascript']);
const SAFE_LINK_ATTRS = new Set([
  'as',
  'blocking',
  'crossorigin',
  'disabled',
  'fetchpriority',
  'hreflang',
  'integrity',
  'media',
  'nonce',
  'referrerpolicy',
  'title',
  'type',
]);
const SAFE_SCRIPT_ATTRS = new Set([
  'async',
  'blocking',
  'crossorigin',
  'defer',
  'fetchpriority',
  'integrity',
  'nomodule',
  'nonce',
  'referrerpolicy',
]);

function isSafeAssetUrl(url: string): boolean {
  const normalized = url.replace(/[\u0000-\u0020]+/g, '').toLowerCase();
  return !normalized.startsWith('javascript:') && !normalized.startsWith('vbscript:');
}

function pickSafeAttributes(
  attrs: Map<string, string>,
  allowed: Set<string>,
): Record<string, string> | undefined {
  let result: Record<string, string> | undefined;
  for (const [name, value] of attrs.entries()) {
    if (!allowed.has(name)) continue;
    if (!result) result = {};
    result[name] = value;
  }
  return result;
}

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
 * from `context.template` for full-document renderers (such as `DocumentHeadAssets` /
 * `DocumentBodyAssets` or `renderReactStream`).
 */
export function extractTemplateAssets(template: string): TemplateAssets {
  const scripts: string[] = [];
  const stylesheets: string[] = [];
  const modulePreloads: string[] = [];
  const inlineScripts: TemplateInlineScript[] = [];
  const headAssets: TemplateLinkAsset[] = [];
  const bodyAssets: TemplateScriptAsset[] = [];
  const seenScripts = new Set<string>();
  const seenStylesheets = new Set<string>();
  const seenPreloads = new Set<string>();

  for (const [, linkAttributes, scriptAttributes, content] of template.matchAll(TEMPLATE_ASSET_TAG)) {
    if (linkAttributes !== undefined) {
      const attrs = parseTagAttributes(linkAttributes);
      const href = attrs.get('href')?.trim();
      if (!href || !isSafeAssetUrl(href)) continue;
      const relTokens = (attrs.get('rel') ?? '').toLowerCase().split(/\s+/).filter(Boolean);
      const safeAttrs = pickSafeAttributes(attrs, SAFE_LINK_ATTRS);
      if (relTokens.includes('stylesheet') && !seenStylesheets.has(href)) {
        seenStylesheets.add(href);
        stylesheets.push(href);
        headAssets.push(safeAttrs ? { rel: 'stylesheet', href, attributes: safeAttrs } : { rel: 'stylesheet', href });
      } else if (relTokens.includes('modulepreload') && !seenPreloads.has(href)) {
        seenPreloads.add(href);
        modulePreloads.push(href);
        headAssets.push(safeAttrs ? { rel: 'modulepreload', href, attributes: safeAttrs } : { rel: 'modulepreload', href });
      }
      continue;
    }

    if (scriptAttributes === undefined) continue;
    const attrs = parseTagAttributes(scriptAttributes);
    const rawType = attrs.get('type')?.trim();
    const normalizedType = (rawType ?? '').toLowerCase().split(';', 1)[0]!.trim();
    if (!EXECUTABLE_SCRIPT_TYPES.has(normalizedType)) continue;
    const safeAttrs = pickSafeAttributes(attrs, SAFE_SCRIPT_ATTRS);

    const src = attrs.get('src')?.trim();
    if (src) {
      if (!isSafeAssetUrl(src)) continue;
      if (!seenScripts.has(src)) {
        seenScripts.add(src);
        scripts.push(src);
        const entry: TemplateScriptAsset = {
          src,
          ...(rawType ? { type: rawType } : {}),
          ...(safeAttrs ? { attributes: safeAttrs } : {}),
        };
        bodyAssets.push(entry);
      }
      continue;
    }
    if (content?.trim()) {
      const inlineEntry: TemplateInlineScript = {
        ...(rawType ? { type: rawType } : {}),
        content,
        ...(safeAttrs ? { attributes: safeAttrs } : {}),
      };
      inlineScripts.push(inlineEntry);
      bodyAssets.push(inlineEntry);
    }
  }

  return { scripts, stylesheets, modulePreloads, inlineScripts, headAssets, bodyAssets };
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
