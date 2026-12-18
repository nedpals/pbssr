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

export type ItemsMarkupRenderer = (payload: ItemsPayload) => string | Promise<string>;

export interface ItemsRequestOptions {
  escapeText?: (value: string) => string;
  serializeBootstrap?: (payload: ItemsPayload, rawText: string, paginated: boolean) => string;
}

export function escapeHTML(value: string): string {
  return value
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;')
    .replace(/'/g, '&#39;');
}

export function escapeScriptJSON(value: unknown): string {
  return JSON.stringify(value)
    .replace(/</g, '\\u003c')
    .replace(/>/g, '\\u003e')
    .replace(/&/g, '\\u0026')
    .replace(/\u2028/g, '\\u2028')
    .replace(/\u2029/g, '\\u2029');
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
  options: ItemsRequestOptions = {}
): Promise<Response> {
  const url = new URL(request.url);
  const stage = parseStage(url);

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

  const payload = JSON.parse(text) as ItemsPayload;
  const tParse = performance.now();

  if (stage === 'parse') {
    return stageResponse(String(payload.items.length), {
      fetch: tFetch - t0,
      text: tText - tFetch,
      parse: tParse - tText,
      total: tParse - t0,
    });
  }

  const limit = parseItemsLimit(url.searchParams.get('limit'), payload.items.length);
  const pagePayload = paginateItemsPayload(payload, limit);
  const renderedMarkup = renderMarkup(pagePayload);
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

  const paginated = limit < payload.items.length;
  const escapeText = options.escapeText ?? escapeHTML;
  const bootstrap = options.serializeBootstrap
    ? options.serializeBootstrap(pagePayload, text, paginated)
    : escapeScriptJSON(pagePayload);
  const html = `<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8" />
  <title>${escapeText(`Items (${pagePayload.items.length})`)}</title>
</head>
<body>
  <div id="root">${appHTML}</div>
  <script id="__PB_SSR_DATA__" type="application/json">${bootstrap}</script>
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
