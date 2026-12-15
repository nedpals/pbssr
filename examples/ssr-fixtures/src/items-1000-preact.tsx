import { h } from 'preact';
import renderToString from 'preact-render-to-string';
import { handleItemsRequest, type Item, type ItemsPayload } from './items-1000-shared';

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

export default {
  async fetch(request: Request): Promise<Response> {
    return handleItemsRequest(request, (payload) => renderToString(<ItemsPage payload={payload} />));
  },
};
