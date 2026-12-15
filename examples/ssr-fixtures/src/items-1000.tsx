import React from 'react';
import { renderToString } from 'react-dom/server';

interface Item {
  id: number;
  title: string;
  category: string;
  price: number;
  rating: number;
  stock: number;
  summary: string;
}

interface ItemsPayload {
  generatedAt: string;
  total: number;
  items: Item[];
}

function escapeHTML(value: string): string {
  return value
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;')
    .replace(/'/g, '&#39;');
}

function escapeScriptJSON(value: unknown): string {
  return JSON.stringify(value)
    .replace(/</g, '\\u003c')
    .replace(/>/g, '\\u003e')
    .replace(/&/g, '\\u0026')
    .replace(/\u2028/g, '\\u2028')
    .replace(/\u2029/g, '\\u2029');
}

function ItemCard({ item }: { item: Item }) {
  return (
    <li data-item-id={item.id}>
      <article>
        <h2>{item.title}</h2>
        <p>{item.summary}</p>
        <dl>
          <dt>Category</dt>
          <dd>{item.category}</dd>
          <dt>Price</dt>
          <dd>${item.price.toFixed(2)}</dd>
          <dt>Rating</dt>
          <dd>{item.rating.toFixed(1)}</dd>
          <dt>Stock</dt>
          <dd>{item.stock}</dd>
        </dl>
      </article>
    </li>
  );
}

function ItemsPage({ payload }: { payload: ItemsPayload }) {
  return (
    <main data-total={payload.total} data-generated-at={payload.generatedAt}>
      <h1>Items ({payload.items.length})</h1>
      <ul>
        {payload.items.map((item) => (
          <ItemCard key={item.id} item={item} />
        ))}
      </ul>
    </main>
  );
}

type Stage = 'fetch' | 'text' | 'parse' | 'render' | 'full';

function duration(ms: number): string {
  return ms.toFixed(3);
}

function serverTiming(timings: Record<string, number>): string {
  return Object.entries(timings)
    .map(([name, ms]) => `${name};dur=${duration(ms)}`)
    .join(', ');
}

function response(body: string, timings: Record<string, number>): Response {
  return new Response(body, {
    status: 200,
    headers: {
      'content-type': 'text/html; charset=utf-8',
      'server-timing': serverTiming(timings),
    },
  });
}

export default {
  async fetch(request: Request, _ctx?: unknown): Promise<Response> {
    const url = new URL(request.url);
    const requestedStage = url.searchParams.get('stage') ?? 'full';
    const stage: Stage =
      requestedStage === 'fetch' ||
      requestedStage === 'text' ||
      requestedStage === 'parse' ||
      requestedStage === 'render'
        ? requestedStage
        : 'full';

    const t0 = performance.now();
    const res = await fetch(`/api/items${url.search}`);
    if (!res.ok) {
      return new Response(`Upstream /api/items error: ${res.status}`, { status: 502 });
    }
    const tFetch = performance.now();

    if (stage === 'fetch') {
      return response('ok', { fetch: tFetch - t0, total: tFetch - t0 });
    }

    const text = await res.text();
    const tText = performance.now();

    if (stage === 'text') {
      return response(String(text.length), {
        fetch: tFetch - t0,
        text: tText - tFetch,
        total: tText - t0,
      });
    }

    const payload = JSON.parse(text) as ItemsPayload;
    const tParse = performance.now();

    if (stage === 'parse') {
      return response(String(payload.items.length), {
        fetch: tFetch - t0,
        text: tText - tFetch,
        parse: tParse - tText,
        total: tParse - t0,
      });
    }

    const appHTML = renderToString(<ItemsPage payload={payload} />);
    const tRender = performance.now();

    if (stage === 'render') {
      return response(appHTML, {
        fetch: tFetch - t0,
        text: tText - tFetch,
        parse: tParse - tText,
        render: tRender - tParse,
        total: tRender - t0,
      });
    }

    const bootstrap = escapeScriptJSON(payload);
    const html = `<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8" />
  <title>${escapeHTML(`Items (${payload.items.length})`)}</title>
</head>
<body>
  <div id="root">${appHTML}</div>
  <script id="__PB_SSR_DATA__" type="application/json">${bootstrap}</script>
</body>
</html>`;
    const tSerialize = performance.now();

    return response(html, {
      fetch: tFetch - t0,
      text: tText - tFetch,
      parse: tParse - tText,
      render: tRender - tParse,
      serialize: tSerialize - tRender,
      total: tSerialize - t0,
    });
  },
};
