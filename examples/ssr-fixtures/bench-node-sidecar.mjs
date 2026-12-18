import http from 'node:http';
import React from 'react';
import { renderToString as renderReactToString } from 'react-dom/server';
import { h } from 'preact';
import renderPreactToString from 'preact-render-to-string';

function escapeHTML(value) {
  return String(value)
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;')
    .replace(/'/g, '&#39;');
}

function escapeScriptJSON(value) {
  return JSON.stringify(value)
    .replace(/</g, '\\u003c')
    .replace(/>/g, '\\u003e')
    .replace(/&/g, '\\u0026')
    .replace(/\u2028/g, '\\u2028')
    .replace(/\u2029/g, '\\u2029');
}

function parseItemsLimit(raw, count) {
  if (!raw) return count;
  const parsed = Number.parseInt(raw, 10);
  if (!Number.isFinite(parsed) || parsed <= 0) return count;
  return Math.min(parsed, count);
}

function paginateItemsPayload(payload, limit) {
  if (limit >= payload.items.length) return payload;
  return { ...payload, items: payload.items.slice(0, limit) };
}

function ReactItemCard({ item }) {
  return React.createElement(
    'li',
    { 'data-item-id': item.id },
    React.createElement(
      'article',
      null,
      React.createElement('h2', null, item.title),
      React.createElement('p', null, item.summary),
      React.createElement(
        'dl',
        null,
        React.createElement('dt', null, 'Category'),
        React.createElement('dd', null, item.category),
        React.createElement('dt', null, 'Price'),
        React.createElement('dd', null, '$', item.price.toFixed(2)),
        React.createElement('dt', null, 'Rating'),
        React.createElement('dd', null, item.rating.toFixed(1)),
        React.createElement('dt', null, 'Stock'),
        React.createElement('dd', null, item.stock)
      )
    )
  );
}

function ReactItemsPage({ payload }) {
  return React.createElement(
    'main',
    { 'data-total': payload.total, 'data-generated-at': payload.generatedAt },
    React.createElement('h1', null, 'Items (', payload.items.length, ')'),
    React.createElement(
      'ul',
      null,
      payload.items.map((item) => React.createElement(ReactItemCard, { key: item.id, item }))
    )
  );
}

function PreactItemCard({ item }) {
  return h(
    'li',
    { 'data-item-id': item.id },
    h(
      'article',
      null,
      h('h2', null, item.title),
      h('p', null, item.summary),
      h(
        'dl',
        null,
        h('dt', null, 'Category'),
        h('dd', null, item.category),
        h('dt', null, 'Price'),
        h('dd', null, '$', item.price.toFixed(2)),
        h('dt', null, 'Rating'),
        h('dd', null, item.rating.toFixed(1)),
        h('dt', null, 'Stock'),
        h('dd', null, item.stock)
      )
    )
  );
}

function PreactItemsPage({ payload }) {
  return h(
    'main',
    { 'data-total': payload.total, 'data-generated-at': payload.generatedAt },
    h('h1', null, 'Items (', payload.items.length, ')'),
    h(
      'ul',
      null,
      payload.items.map((item) => h(PreactItemCard, { key: item.id, item }))
    )
  );
}

function renderPlainItems(payload) {
  const cards = payload.items
    .map(
      (item) =>
        `<li data-item-id="${item.id}"><article><h2>${escapeHTML(item.title)}</h2><p>${escapeHTML(item.summary)}</p><dl><dt>Category</dt><dd>${escapeHTML(item.category)}</dd><dt>Price</dt><dd>$${item.price.toFixed(2)}</dd><dt>Rating</dt><dd>${item.rating.toFixed(1)}</dd><dt>Stock</dt><dd>${item.stock}</dd></dl></article></li>`
    )
    .join('');
  return `<main data-total="${payload.total}" data-generated-at="${escapeHTML(payload.generatedAt)}"><h1>Items (${payload.items.length})</h1><ul>${cards}</ul></main>`;
}

const renderers = {
  react: (payload) => renderReactToString(React.createElement(ReactItemsPage, { payload })),
  preact: (payload) => renderPreactToString(h(PreactItemsPage, { payload })),
  plain: renderPlainItems,
};

function renderDocument(pagePayload, appHTML) {
  const bootstrap = escapeScriptJSON(pagePayload);
  return `<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8" />
  <title>${escapeHTML(`Items (${pagePayload.items.length})`)}</title>
</head>
<body>
  <div id="root">${appHTML}</div>
  <script id="__PB_SSR_DATA__" type="application/json">${bootstrap}</script>
</body>
</html>`;
}

async function handleRender(requestURL, apiBase) {
  const url = new URL(requestURL, 'http://127.0.0.1');
  if (url.pathname !== '/render') {
    return { status: 404, body: 'not found' };
  }
  const name = url.searchParams.get('renderer') ?? 'react';
  const renderMarkup = renderers[name];
  if (!renderMarkup) {
    return { status: 400, body: 'unknown renderer' };
  }
  const apiURL = new URL('/api/items', apiBase);
  apiURL.search = url.search;
  const upstream = await fetch(apiURL);
  if (!upstream.ok) {
    return { status: 502, body: `Upstream /api/items error: ${upstream.status}` };
  }
  const text = await upstream.text();
  const payload = JSON.parse(text);
  const limit = parseItemsLimit(url.searchParams.get('limit'), payload.items.length);
  const pagePayload = paginateItemsPayload(payload, limit);
  const appHTML = renderMarkup(pagePayload);
  return { status: 200, body: renderDocument(pagePayload, appHTML) };
}

function parseArgs(argv) {
  const args = {};
  for (let i = 0; i < argv.length; i += 1) {
    const key = argv[i];
    if (key.startsWith('--')) {
      args[key.slice(2)] = argv[i + 1];
      i += 1;
    }
  }
  return args;
}

const args = parseArgs(process.argv.slice(2));
const apiBase = args['api-url'];
const port = Number.parseInt(args.port ?? '0', 10);
const host = args.host ?? '127.0.0.1';
if (!apiBase) {
  console.error('missing --api-url');
  process.exit(2);
}

const server = http.createServer(async (req, res) => {
  try {
    const result = await handleRender(req.url ?? '/', apiBase);
    res.writeHead(result.status, {
      'content-type': result.status === 200 ? 'text/html; charset=utf-8' : 'text/plain; charset=utf-8',
      'content-length': Buffer.byteLength(result.body),
    });
    res.end(result.body);
  } catch (err) {
    const message = err && err.stack ? err.stack : String(err);
    res.writeHead(500, { 'content-type': 'text/plain; charset=utf-8' });
    res.end(message);
  }
});

server.listen(port, host, () => {
  const address = server.address();
  process.stdout.write(`READY http://${host}:${address.port}\n`);
});

function shutdown() {
  server.close();
  process.exit(0);
}
process.on('SIGTERM', shutdown);
process.on('SIGINT', shutdown);
