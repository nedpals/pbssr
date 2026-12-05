// @vitest-environment jsdom
import { afterEach, describe, expect, it, vi } from 'vitest';
import { createRequestHandler, renderDocument, serializeBootstrap, extractHoistedHeadTags } from '../js/server.js';
import { mountDocument } from '../js/client.js';
import { normalizeQueryTimestamps } from '../js/query.js';

afterEach(() => { document.head.innerHTML = ''; document.body.innerHTML = ''; });

describe('document and bootstrap contract', () => {
  it('round-trips hostile JSON without inserting executable markup or rescanning content', async () => {
    const state = { message: '</script><img src=x onerror=alert(1)>\u2028&', literal: '$&<!--pbssr-head-->' };
    const response = renderDocument('<html><head><!--pbssr-head--></head><body><div id="root"></div></body></html>', {
      html: '<p>$&<!--pbssr-head--></p>', headHtml: '<title>Test</title>', bootstrap: state,
    });
    const parsed = new DOMParser().parseFromString(await response.text(), 'text/html');
    expect(parsed.querySelector('img')).toBeNull();
    expect(parsed.querySelector('#root')?.innerHTML).toBe('<p>$&amp;<!--pbssr-head--></p>');
    expect(JSON.parse(parsed.getElementById('__PB_SSR_DATA__')!.textContent!)).toEqual(state);
    expect(() => serializeBootstrap(undefined)).toThrow();
  });

  it('rejects missing or duplicate template markers', () => {
    for (const template of ['<div id="root"></div>', '<!--pbssr-head-->', '<!--pbssr-head--><div id="root"></div><div id="root"></div>']) {
      expect(() => renderDocument(template, { html: 'body' })).toThrow(/exactly one/);
    }
  });

  it('extracts hoisted tags and marks them for browser handoff', () => {
    const result = extractHoistedHeadTags('<title>A &amp; B</title><meta content="a>b"/><main>body</main>');
    expect(result.headHtml).toBe('<title data-pbssr-head>A &amp; B</title>\n<meta data-pbssr-head content="a>b">');
    expect(result.bodyHtml).toBe('<main>body</main>');
    expect(extractHoistedHeadTags(result.headHtml + result.bodyHtml)).toEqual(result);
  });

  it('prepares state before hydration and preserves head tags until preparation succeeds', async () => {
    document.head.innerHTML = '<title data-pbssr-head>server</title>';
    document.body.innerHTML = '<div id="root"><p>server</p></div><script id="__PB_SSR_DATA__" type="application/json">{"value":2}</script>';
    const order: string[] = [];
    const result = await mountDocument({
      parse: (raw) => JSON.parse(raw) as { value: number },
      prepare: async (state) => { expect(state?.value).toBe(2); expect(document.title).toBe('server'); order.push('prepare'); },
      hydrate: (root, state) => { expect(root.textContent).toBe('server'); expect(state.value).toBe(2); expect(document.title).toBe(''); order.push('hydrate'); return 'root'; },
      render: () => { throw new Error('unexpected client render'); },
    });
    expect(result).toBe('root');
    expect(order).toEqual(['prepare', 'hydrate']);
  });

  it.each(['', 'invalid json', 'null'])('falls back when markup or validated bootstrap is missing: %s', async (raw) => {
    document.body.innerHTML = '<div id="root"><p>old</p></div><script id="__PB_SSR_DATA__" type="application/json"></script>';
    document.getElementById('__PB_SSR_DATA__')!.textContent = raw;
    const render = vi.fn(() => 'client');
    expect(await mountDocument({ parse: (text) => JSON.parse(text) ?? undefined, render, hydrate: () => 'hydrated' })).toBe('client');
    expect(render).toHaveBeenCalledOnce();
  });

  it('does not mount or remove server head when state preparation fails', async () => {
    document.head.innerHTML = '<title data-pbssr-head>server</title>';
    document.body.innerHTML = '<div id="root"></div>';
    const render = vi.fn();
    await expect(mountDocument({ parse: JSON.parse, prepare: async () => { throw new Error('loader failed'); }, hydrate: render, render })).rejects.toThrow('loader failed');
    expect(render).not.toHaveBeenCalled();
    expect(document.title).toBe('server');
  });

  it('rebases query freshness without mutating data or losing query fields', () => {
    const state = { queries: [{ key: 'test', state: { dataUpdatedAt: 100, data: 'unchanged' } }] };
    expect(normalizeQueryTimestamps(state, 200, 1000)).toEqual({ queries: [{ key: 'test', state: { dataUpdatedAt: 900, data: 'unchanged' } }] });
    expect(state.queries[0]!.state.dataUpdatedAt).toBe(100);
  });
});

it('keeps explicit hydration and rendering modes observable', async () => {
  document.body.innerHTML = '<div id="root"></div>';
  await expect(mountDocument({ mode: 'hydrate', hydrate: () => 'hydrate', render: () => 'render' })).rejects.toThrow('explicit hydration');
  document.getElementById('root')!.innerHTML = '<p>server</p>';
  expect(await mountDocument({ mode: 'render', hydrate: () => 'hydrate', render: () => 'render' })).toBe('render');
});

it('supports the Vite SSR outlet without putting bootstrap inside the hydration root', async () => {
  const handler = createRequestHandler(() => ({ html: '<p>rendered</p>', bootstrap: { value: 1 } }));
  const response = await handler(new Request('https://example.test'), { template: '<html><head><!--pbssr-head--></head><body><main id="app"><!--ssr-outlet--></main></body></html>' });
  const parsed = new DOMParser().parseFromString(await response.text(), 'text/html');
  expect(parsed.getElementById('app')!.innerHTML).toBe('<p>rendered</p>');
  expect(parsed.getElementById('app')!.querySelector('script')).toBeNull();
  expect(parsed.getElementById('__PB_SSR_DATA__')!.parentElement).toBe(parsed.body);
});

it('preserves a framework-owned Response and its streaming body by identity', async () => {
  const response = new Response(new ReadableStream({ start(controller) { controller.enqueue(new TextEncoder().encode('framework')); controller.close(); } }), { status: 302, headers: { location: '/next' } });
  const handler = createRequestHandler(() => response);
  expect(await handler(new Request('https://example.test'), undefined)).toBe(response);
  expect(response.status).toBe(302);
  expect(await response.text()).toBe('framework');
});
