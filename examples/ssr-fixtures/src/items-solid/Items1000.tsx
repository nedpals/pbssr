import type { Component } from 'solid-js';
import type { Item, ItemsPayload } from '../items-1000-shared';

const ItemCard: Component<{ item: Item }> = (props) => (
  <li data-item-id={props.item.id}>
    <article>
      <h2>{props.item.title}</h2>
      <p>{props.item.summary}</p>
      <dl>
        <dt>Category</dt>
        <dd>{props.item.category}</dd>
        <dt>Price</dt>
        <dd>${props.item.price.toFixed(2)}</dd>
        <dt>Rating</dt>
        <dd>{props.item.rating.toFixed(1)}</dd>
        <dt>Stock</dt>
        <dd>{props.item.stock}</dd>
      </dl>
    </article>
  </li>
);

const Items1000: Component<{ payload: ItemsPayload }> = (props) => (
  <main data-total={props.payload.total} data-generated-at={props.payload.generatedAt}>
    <h1>Items ({props.payload.items.length})</h1>
    <ul>
      {props.payload.items.map((item) => (
        <ItemCard item={item} />
      ))}
    </ul>
  </main>
);

export default Items1000;
