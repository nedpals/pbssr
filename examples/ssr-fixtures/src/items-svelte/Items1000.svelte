<script lang="ts">
  import type { ItemsPayload } from '../items-1000-shared';

  let { payload }: { payload: ItemsPayload } = $props();
</script>

<main data-total={payload.total} data-generated-at={payload.generatedAt}>
  <h1>Items ({payload.items.length})</h1>
  <ul>
    {#each payload.items as item (item.id)}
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
    {/each}
  </ul>
</main>
