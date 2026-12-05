import { createSSRApp, h } from 'vue';
import { renderToString } from '@vue/server-renderer';

export default {
  async fetch(request: Request): Promise<Response> {
    const url = new URL(request.url);
    const response = await fetch('/api/message');
    const { message } = await response.json() as { message: string };
    // Create the Vue application for each request; never retain its state in a pooled VM.
    const app = createSSRApp({
      render: () => h('main', { 'data-path': url.pathname }, [
        h('h1', 'Vue inside Goja'),
        h('p', message),
      ]),
    });
    return new Response('<!doctype html>' + await renderToString(app), {
      headers: { 'content-type': 'text/html; charset=utf-8' },
    });
  },
};
