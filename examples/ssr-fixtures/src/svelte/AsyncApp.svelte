<script lang="ts">
  import { untrack } from 'svelte';

  let {
    label = 'Svelte',
    initialCount = 0,
    requestUrl = '/',
  }: { label?: string; initialCount?: number; requestUrl?: string } = $props();

  let count = $state(untrack(() => initialCount));
  let echo = $state('');
  const asyncMessage = await Promise.resolve(`async data for ${untrack(() => label)}`);
</script>

<svelte:head>
  <title>{label} async inside Goja</title>
</svelte:head>

<main data-framework="svelte" data-request-url={requestUrl} data-async="true">
  <h1>{label} async inside Goja</h1>
  <p id="ssr-content" data-initial-count={initialCount}>SSR content from {label}</p>
  <p id="async-content">{asyncMessage}</p>
  <button type="button" id="counter" onclick={() => (count += 1)}>
    Count: {count}
  </button>
  <label for="echo-input">Echo input</label>
  <input id="echo-input" bind:value={echo} />
  <p id="echo-output">Echo: {echo}</p>
</main>

<style>
  main[data-framework='svelte'] {
    color: rgb(12, 34, 56);
  }
  #counter {
    background-color: rgb(200, 100, 50);
  }
</style>
