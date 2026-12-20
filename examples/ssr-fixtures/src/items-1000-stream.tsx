import React, { Suspense, use } from 'react';
import { renderToReadableStream } from 'react-dom/server';
import {
  paginateItemsPayload,
  parseBootstrapMode,
  parseItemsLimit,
  rawJsonForPageSnapshot,
  selectItemsPublicSnapshot,
  serializeItemsBootstrap,
  type BootstrapMode,
  type Item,
  type ItemsSnapshot,
} from './items-1000-shared';

async function loadItems(search: string): Promise<ItemsSnapshot> {
  const res = await fetch(`/api/items${search}`);
  if (!res.ok) {
    throw new Error(`Upstream /api/items error: ${res.status}`);
  }
  const text = await res.text();
  const parsed = JSON.parse(text) as unknown;
  return selectItemsPublicSnapshot(parsed, text);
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

function ItemsContent({
  itemsPromise,
  limitParam,
  bootstrapMode,
}: {
  itemsPromise: Promise<ItemsSnapshot>;
  limitParam: string | null;
  bootstrapMode: BootstrapMode;
}) {
  const selected = use(itemsPromise);
  const payload = selected.payload;
  const limit = parseItemsLimit(limitParam, payload.items.length);
  const pagePayload = paginateItemsPayload(payload, limit);
  const rawJson = rawJsonForPageSnapshot(selected, pagePayload);
  const bootstrap = serializeItemsBootstrap({ payload: pagePayload, rawJson }, bootstrapMode);
  return (
    <>
      <main data-total={pagePayload.total} data-generated-at={pagePayload.generatedAt}>
        <h1>Items ({pagePayload.items.length})</h1>
        <ul>
          {pagePayload.items.map((item) => (
            <ItemCard key={item.id} item={item} />
          ))}
        </ul>
      </main>
      <script
        id="__PB_SSR_DATA__"
        type="application/json"
        dangerouslySetInnerHTML={{ __html: bootstrap }}
      />
    </>
  );
}

function ItemsDocument({
  itemsPromise,
  limitParam,
  bootstrapMode,
}: {
  itemsPromise: Promise<ItemsSnapshot>;
  limitParam: string | null;
  bootstrapMode: BootstrapMode;
}) {
  return (
    <html lang="en">
      <head>
        <meta charSet="utf-8" />
        <title>Items</title>
      </head>
      <body>
        <div id="root">
          <Suspense
            fallback={
              <main>
                <h1>Items</h1>
                <p>Loading items...</p>
              </main>
            }
          >
            <ItemsContent
              itemsPromise={itemsPromise}
              limitParam={limitParam}
              bootstrapMode={bootstrapMode}
            />
          </Suspense>
        </div>
      </body>
    </html>
  );
}

export default {
  async fetch(request: Request): Promise<Response> {
    const url = new URL(request.url);
    const limitParam = url.searchParams.get('limit');
    const bootstrapMode = parseBootstrapMode(url.searchParams.get('bootstrap'));
    const itemsPromise = loadItems(url.search);
    const stream = await renderToReadableStream(
      <ItemsDocument
        itemsPromise={itemsPromise}
        limitParam={limitParam}
        bootstrapMode={bootstrapMode}
      />,
      {
        onError(error) {
          console.error('items-1000-stream SSR error:', error);
        },
      }
    );
    return new Response(stream, {
      status: 200,
      headers: {
        'content-type': 'text/html; charset=utf-8',
      },
    });
  },
};
