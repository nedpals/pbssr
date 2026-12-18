<script setup lang="ts">
  import type { ItemsPayload } from '../items-1000-shared';

  defineProps<{ payload: ItemsPayload }>();
</script>

<template>
  <main :data-total="payload.total" :data-generated-at="payload.generatedAt">
    <h1>Items ({{ payload.items.length }})</h1>
    <ul>
      <li v-for="item in payload.items" :key="item.id" :data-item-id="item.id">
        <article>
          <h2>{{ item.title }}</h2>
          <p>{{ item.summary }}</p>
          <dl>
            <dt>Category</dt>
            <dd>{{ item.category }}</dd>
            <dt>Price</dt>
            <dd>${{ item.price.toFixed(2) }}</dd>
            <dt>Rating</dt>
            <dd>{{ item.rating.toFixed(1) }}</dd>
            <dt>Stock</dt>
            <dd>{{ item.stock }}</dd>
          </dl>
        </article>
      </li>
    </ul>
  </main>
</template>
