import React from 'react';
import { renderToString } from 'react-dom/server';
import { handleItemsRequest, type Item, type ItemsPayload } from './items-1000-shared';

export interface InitialState {
  locale?: string;
  path?: string;
}

function createStore(initial: InitialState) {
  const state: Record<string, string> = {
    locale: initial.locale || 'en',
    path: initial.path || '/',
  };
  return {
    get(key: string): string {
      return state[key];
    },
    set(key: string, value: string): void {
      state[key] = value;
    },
  };
}

function createRouter(store: ReturnType<typeof createStore>) {
  return {
    locate(): string {
      return store.get('path') + ':' + store.get('locale');
    },
    setPath(path: string): void {
      store.set('path', path);
    },
  };
}

function createQueryClient() {
  const cache = new Map<string, string>();
  return {
    set(key: string, value: string): void {
      cache.set(key, value);
    },
    get(key: string): string | undefined {
      return cache.get(key);
    },
  };
}

function createApp(initial: InitialState) {
  const store = createStore(initial);
  const router = createRouter(store);
  const query = createQueryClient();
  return { store, router, query };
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

function ItemsPage({ payload, app }: { payload: ItemsPayload; app: ReturnType<typeof createApp> }) {
  return (
    <main data-total={payload.total} data-generated-at={payload.generatedAt} data-route={app.router.locate()}>
      <h1>Items ({payload.items.length})</h1>
      <p data-query={app.query.get('items') ?? ''}>{app.store.get('locale')}</p>
      <ul>
        {payload.items.map((item) => (
          <ItemCard key={item.id} item={item} />
        ))}
      </ul>
    </main>
  );
}

export default {
  async fetch(request: Request, context: { initial?: InitialState } = {}): Promise<Response> {
    const initial = context.initial || {};
    const app = createApp(initial);
    return handleItemsRequest(request, (payload) => {
      app.router.setPath(new URL(request.url).pathname);
      app.query.set('items', String(payload.items.length));
      return renderToString(<ItemsPage payload={payload} app={app} />);
    });
  },
};
