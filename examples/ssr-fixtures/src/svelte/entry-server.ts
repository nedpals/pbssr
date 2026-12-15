import { render } from 'svelte/server';
import { createRequestHandler } from '../../../../js/server.js';
import App from './App.svelte';
import AsyncApp from './AsyncApp.svelte';

export interface SvelteProps {
  label: string;
  initialCount: number;
  requestUrl: string;
}

function propsFor(request: Request): SvelteProps {
  const url = new URL(request.url);
  const rawCount = Number(url.searchParams.get('count') ?? '3');
  return {
    label: url.searchParams.get('label') ?? 'Svelte',
    initialCount: Number.isFinite(rawCount) ? rawCount : 3,
    requestUrl: url.pathname + url.search,
  };
}

const SVELTE_NONCE = 'pbssr-svelte-nonce';

export default createRequestHandler(async (request) => {
  const url = new URL(request.url);
  const props = propsFor(request);
  const rendered = url.pathname === '/async'
    ? await render(AsyncApp, { props })
    : render(App, { props });
  return {
    html: rendered.body,
    headHtml: rendered.head,
    bootstrap: props,
  };
}, { nonce: SVELTE_NONCE });
