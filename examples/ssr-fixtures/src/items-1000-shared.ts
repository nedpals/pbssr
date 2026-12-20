import {
  createBootstrapScript,
  createRawBootstrapScript,
  escapeHtml,
  escapeRawBootstrapJson,
  serializeBootstrap,
} from '../../../js/server.js';

export interface Item {
  id: number;
  title: string;
  category: string;
  price: number;
  rating: number;
  stock: number;
  summary: string;
}

export interface ItemsPayload {
  generatedAt: string;
  total: number;
  items: Item[];
}

export type Stage = 'fetch' | 'text' | 'parse' | 'render' | 'full';

export type BootstrapMode = 'legacy' | 'escape' | 'raw' | 'combined';

export type ItemsMarkupRenderer = (
  payload: ItemsPayload,
  escapeText: (value: string) => string,
) => string | Promise<string>;

export interface ItemsSnapshot {
  payload: ItemsPayload;
  /** Exact raw JSON for `payload` when selected unchanged; omitted otherwise. */
  rawJson?: string;
}

export interface ItemsRequestOptions {
  escapeText?: (value: string) => string;
  bootstrapScript?: (input: ItemsSnapshot) => string;
}

function escapeLegacyHtml(value: string): string {
  return value
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;')
    .replace(/'/g, '&#39;');
}

function escapeLegacyRawJson(rawJson: string): string {
  return rawJson
    .replace(/</g, '\\u003c')
    .replace(/>/g, '\\u003e')
    .replace(/&/g, '\\u0026')
    .replace(/\u2028/g, '\\u2028')
    .replace(/\u2029/g, '\\u2029');
}

function serializeLegacyBootstrapJson(value: unknown): string {
  const json = JSON.stringify(value);
  if (json === undefined) {
    throw new TypeError('pbssr fixture: bootstrap must be JSON-serializable');
  }
  return escapeLegacyRawJson(json);
}

function bootstrapScriptFromJson(escapedJson: string): string {
  return `<script id="__PB_SSR_DATA__" type="application/json">${escapedJson}</script>`;
}

export function parseBootstrapMode(raw: string | null): BootstrapMode {
  if (raw === 'legacy' || raw === 'escape' || raw === 'raw' || raw === 'combined') {
    return raw;
  }
  return 'combined';
}

/** Escaped JSON content for the fixture's script element; shared with streaming React. */
export function serializeItemsBootstrap(input: ItemsSnapshot, mode: BootstrapMode): string {
  if (mode === 'legacy') {
    return serializeLegacyBootstrapJson(input.payload);
  }
  if (mode === 'escape') {
    return serializeBootstrap(input.payload);
  }
  if (mode === 'raw') {
    return input.rawJson !== undefined
      ? escapeLegacyRawJson(input.rawJson)
      : serializeLegacyBootstrapJson(input.payload);
  }
  return input.rawJson !== undefined
    ? escapeRawBootstrapJson(input.rawJson)
    : serializeBootstrap(input.payload);
}

function renderItemsBootstrapScript(input: ItemsSnapshot, mode: BootstrapMode): string {
  if (mode === 'combined' && input.rawJson !== undefined) {
    return createRawBootstrapScript(input.rawJson);
  }
  if (mode === 'escape' || mode === 'combined') {
    return createBootstrapScript(input.payload);
  }
  return bootstrapScriptFromJson(serializeItemsBootstrap(input, mode));
}

function itemsRequestOptionsForMode(mode: BootstrapMode): ItemsRequestOptions {
  return {
    escapeText: mode === 'legacy' || mode === 'raw' ? escapeLegacyHtml : escapeHtml,
    bootstrapScript: (input) => renderItemsBootstrapScript(input, mode),
  };
}

const PAYLOAD_KEYS = ['generatedAt', 'total', 'items'] as const;
const ITEM_KEYS = ['id', 'title', 'category', 'price', 'rating', 'stock', 'summary'] as const;

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value);
}

function hasExactKeys(value: Record<string, unknown>, keys: readonly string[]): boolean {
  return Object.keys(value).length === keys.length &&
    keys.every((key) => Object.prototype.hasOwnProperty.call(value, key));
}

function isExactItem(value: Record<string, unknown>): boolean {
  return (
    hasExactKeys(value, ITEM_KEYS) &&
    Number.isSafeInteger(value.id) &&
    typeof value.title === 'string' &&
    typeof value.category === 'string' &&
    typeof value.price === 'number' &&
    Number.isFinite(value.price) &&
    typeof value.rating === 'number' &&
    Number.isFinite(value.rating) &&
    Number.isSafeInteger(value.stock) &&
    typeof value.summary === 'string'
  );
}

function selectPublicItem(value: unknown): Item {
  if (!isRecord(value)) {
    throw new TypeError('pbssr fixture: /api/items entries must be objects');
  }
  return {
    id: value.id as number,
    title: value.title as string,
    category: value.category as string,
    price: value.price as number,
    rating: value.rating as number,
    stock: value.stock as number,
    summary: value.summary as string,
  };
}

/**
 * Explicitly select the public snapshot. The fixture API emits compact JSON
 * without duplicate keys, so raw text is reusable only while the parsed shape
 * is exact and pagination has not produced a derived snapshot.
 */
export function selectItemsPublicSnapshot(parsed: unknown, rawText: string): ItemsSnapshot {
  if (!isRecord(parsed) || !Array.isArray(parsed.items)) {
    throw new TypeError('pbssr fixture: /api/items must return an object with items');
  }
  let exactPublicShape =
    hasExactKeys(parsed, PAYLOAD_KEYS) &&
    typeof parsed.generatedAt === 'string' &&
    Number.isSafeInteger(parsed.total);
  const items = parsed.items.map((entry) => {
    if (!isRecord(entry)) {
      throw new TypeError('pbssr fixture: /api/items entries must be objects');
    }
    if (!isExactItem(entry)) {
      exactPublicShape = false;
    }
    return selectPublicItem(entry);
  });
  return {
    payload: {
      generatedAt: parsed.generatedAt as string,
      total: parsed.total as number,
      items,
    },
    rawJson: exactPublicShape ? rawText : undefined,
  };
}

/** Keep raw JSON while the rendered page is still the selected snapshot. */
export function rawJsonForPageSnapshot(
  selected: ItemsSnapshot,
  pagePayload: ItemsPayload,
): string | undefined {
  return pagePayload === selected.payload ? selected.rawJson : undefined;
}

export function parseItemsLimit(raw: string | null, count: number): number {
  if (!raw) {
    return count;
  }
  const parsed = Number.parseInt(raw, 10);
  if (!Number.isFinite(parsed) || parsed <= 0) {
    return count;
  }
  return Math.min(parsed, count);
}

export function paginateItemsPayload(payload: ItemsPayload, limit: number): ItemsPayload {
  if (limit >= payload.items.length) {
    return payload;
  }
  return {
    ...payload,
    items: payload.items.slice(0, limit),
  };
}

function serverTiming(timings: Record<string, number>): string {
  return Object.entries(timings)
    .map(([name, ms]) => `${name};dur=${ms.toFixed(3)}`)
    .join(', ');
}

function stageResponse(body: string, timings: Record<string, number>): Response {
  return new Response(body, {
    status: 200,
    headers: {
      'content-type': 'text/html; charset=utf-8',
      'server-timing': serverTiming(timings),
    },
  });
}

function parseStage(url: URL): Stage {
  const requested = url.searchParams.get('stage') ?? 'full';
  if (requested === 'fetch' || requested === 'text' || requested === 'parse' || requested === 'render') {
    return requested;
  }
  return 'full';
}

export async function handleItemsRequest(
  request: Request,
  renderMarkup: ItemsMarkupRenderer,
  options?: ItemsRequestOptions
): Promise<Response> {
  const url = new URL(request.url);
  const stage = parseStage(url);
  const resolved = options ?? itemsRequestOptionsForMode(
    parseBootstrapMode(url.searchParams.get('bootstrap'))
  );

  const t0 = performance.now();
  const res = await fetch(`/api/items${url.search}`);
  if (!res.ok) {
    return new Response(`Upstream /api/items error: ${res.status}`, { status: 502 });
  }
  const tFetch = performance.now();

  if (stage === 'fetch') {
    return stageResponse('ok', { fetch: tFetch - t0, total: tFetch - t0 });
  }

  const text = await res.text();
  const tText = performance.now();

  if (stage === 'text') {
    return stageResponse(String(text.length), {
      fetch: tFetch - t0,
      text: tText - tFetch,
      total: tText - t0,
    });
  }

  const parsed = JSON.parse(text) as unknown;
  const selected = selectItemsPublicSnapshot(parsed, text);
  const tParse = performance.now();

  if (stage === 'parse') {
    return stageResponse(String(selected.payload.items.length), {
      fetch: tFetch - t0,
      text: tText - tFetch,
      parse: tParse - tText,
      total: tParse - t0,
    });
  }

  const limit = parseItemsLimit(url.searchParams.get('limit'), selected.payload.items.length);
  const pagePayload = paginateItemsPayload(selected.payload, limit);
  const rawJson = rawJsonForPageSnapshot(selected, pagePayload);
  const escapeText = resolved.escapeText ?? escapeLegacyHtml;
  const renderedMarkup = renderMarkup(pagePayload, escapeText);
  const appHTML = typeof renderedMarkup === 'string' ? renderedMarkup : await renderedMarkup;
  const tRender = performance.now();

  if (stage === 'render') {
    return stageResponse(appHTML, {
      fetch: tFetch - t0,
      text: tText - tFetch,
      parse: tParse - tText,
      render: tRender - tParse,
      total: tRender - t0,
    });
  }

  const bootstrapScript = resolved.bootstrapScript
    ? resolved.bootstrapScript({ payload: pagePayload, rawJson })
    : bootstrapScriptFromJson(serializeLegacyBootstrapJson(pagePayload));
  const html = `<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8" />
  <title>${escapeText(`Items (${pagePayload.items.length})`)}</title>
</head>
<body>
  <div id="root">${appHTML}</div>
  ${bootstrapScript}
</body>
</html>`;
  const tSerialize = performance.now();

  return stageResponse(html, {
    fetch: tFetch - t0,
    text: tText - tFetch,
    parse: tParse - tText,
    render: tRender - tParse,
    serialize: tSerialize - tRender,
    total: tSerialize - t0,
  });
}
