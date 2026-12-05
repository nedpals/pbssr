export interface DocumentOptions {
  rootId?: string;
  bootstrapId?: string;
  /** Defaults to <!--pbssr-head-->. The template must contain this once. */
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

/** Assemble an HTML document and its hydration state without rescanning inserted content. */
export function renderDocument<T>(
  template: string,
  page: DocumentPage<T>,
  options: DocumentOptions = {},
): Response {
  const rootId = escapeHtml(options.rootId ?? 'root');
  const root = `<div id="${rootId}"></div>`;
  const head = options.headMarker ?? '<!--pbssr-head-->';
  if (!head || head === root || template.split(root).length !== 2 || template.split(head).length !== 2) {
    throw new Error('pbssr: document template requires exactly one root and head marker');
  }
  const bootstrap = page.bootstrap === undefined ? '' :
    `\n<script id="${escapeHtml(options.bootstrapId ?? '__PB_SSR_DATA__')}" type="application/json">${serializeBootstrap(page.bootstrap)}</script>`;
  const replacements = [
    { index: template.indexOf(root), marker: root, value: `<div id="${rootId}">${page.html}</div>${bootstrap}` },
    { index: template.indexOf(head), marker: head, value: page.headHtml ?? '' },
  ].sort((a, b) => b.index - a.index);
  let html = template;
  for (const replacement of replacements) {
    html = html.slice(0, replacement.index) + replacement.value + html.slice(replacement.index + replacement.marker.length);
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
