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

export function escapeHtml(value: string): string {
  return value.replace(/[&<>"']/g, (character) => ({
    '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;',
  })[character]!);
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

/** Assemble an HTML document and its hydration state without rescanning inserted content. */
export function renderDocument<T>(
  template: string,
  page: DocumentPage<T>,
  options: DocumentOptions = {},
): Response {
  const rootId = escapeHtml(options.rootId ?? 'root');
  const emptyRoot = `<div id="${rootId}"></div>`;
  const outlet = options.outlet ?? '<!--ssr-outlet-->';
  const usingOutlet = options.outlet !== undefined || template.includes(outlet);
  const root = usingOutlet ? outlet : emptyRoot;
  if (!root || options.headMarker === root || template.split(root).length !== 2) {
    throw new Error('pbssr: document template requires exactly one root/outlet');
  }
  const bootstrap = page.bootstrap === undefined ? '' :
    `\n<script id="${escapeHtml(options.bootstrapId ?? '__PB_SSR_DATA__')}" type="application/json">${serializeBootstrap(page.bootstrap)}</script>`;
  const replacements: Replacement[] = [
    {
      index: template.indexOf(root),
      length: root.length,
      value: usingOutlet ? page.html : `<div id="${rootId}">${page.html}</div>${bootstrap}`,
    },
  ];
  const headReplacement = resolveHeadReplacement(template, page.headHtml ?? '', options.headMarker);
  if (headReplacement) {
    replacements.push(headReplacement);
  }
  if (usingOutlet && bootstrap) {
    const closingBody = template.toLowerCase().lastIndexOf('</body>');
    replacements.push({ index: closingBody < 0 ? template.length : closingBody, length: 0, value: bootstrap });
  }
  replacements.sort((a, b) => b.index - a.index);
  let html = template;
  for (const replacement of replacements) {
    html = html.slice(0, replacement.index) + replacement.value + html.slice(replacement.index + replacement.length);
  }
  const headers = new Headers(page.headers);
  if (!headers.has('content-type')) headers.set('content-type', 'text/html; charset=utf-8');
  return new Response(html, { status: page.status ?? 200, headers });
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

export type RequestHandler<Context = unknown> = (request: Request, context: Context) => Response | Promise<Response>;

/** Adapt page renderers while preserving framework-owned Responses without modification. */
export function createRequestHandler<Context = unknown, State = unknown>(
  render: (request: Request, context: Context) => Response | DocumentPage<State> | Promise<Response | DocumentPage<State>>,
  options: DocumentOptions = {},
): RequestHandler<Context> {
  return async (request, context) => {
    const result = await render(request, context);
    if (result instanceof Response) return result;
    const template = context && typeof context === 'object' && 'template' in context ? context.template : undefined;
    if (typeof template !== 'string') throw new TypeError('pbssr: page rendering requires context.template');
    return renderDocument(template, result, options);
  };
}
