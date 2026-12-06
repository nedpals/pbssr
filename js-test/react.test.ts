// @vitest-environment jsdom
import { act, createElement, StrictMode, Suspense, use, useEffect, useId, useState } from 'react';
import { renderToString } from 'react-dom/server';
import type { Root } from 'react-dom/client';
import { afterEach, expect, it, vi } from 'vitest';
import { mountReact } from '../js/react.js';
import { createRequestHandler, renderDocument } from '../js/server.js';

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true });
let mounted: Root | undefined;
afterEach(async () => { await act(async () => mounted?.unmount()); mounted = undefined; document.body.innerHTML = ''; document.head.innerHTML = ''; });

it('hydrates server markup, restores state first, and supports interactive updates', async () => {
  let seed = 2;
  function Counter() {
    const [count, setCount] = useState(seed);
    return createElement('button', { onClick: () => setCount(count + 1) }, String(count));
  }
  const tree = createElement(StrictMode, null, createElement(Counter));
  const response = renderDocument('<html><head><!--pbssr-head--></head><body><div id="root"></div></body></html>', {
    html: renderToString(tree), bootstrap: { count: 2 },
  });
  const parsed = new DOMParser().parseFromString(await response.text(), 'text/html');
  document.body.innerHTML = parsed.body.innerHTML;
  const original = document.querySelector('button');
  seed = 0;
  const errors = vi.fn();
  const committed = vi.fn(({ hydrated }) => {
    expect(hydrated).toBe(true);
    expect(document.querySelector('button')?.textContent).toBe('2');
  });
  await act(async () => {
    mounted = await mountReact(tree, {
      parse: (raw) => JSON.parse(raw) as { count: number },
      prepare: async (state) => { seed = state!.count; },
      onMounted: committed, reactOptions: { onRecoverableError: errors },
    });
  });
  expect(document.querySelector('button')).toBe(original);
  expect(errors).not.toHaveBeenCalled();
  expect(committed).toHaveBeenCalledOnce();
  await act(async () => document.querySelector('button')!.click());
  expect(document.querySelector('button')?.textContent).toBe('3');
});

it('renders a client-only shell after preparation and reports the committed mode', async () => {
  document.body.innerHTML = '<div id="root"></div>';
  const committed = vi.fn();
  let prepared = false;
  function App() { return createElement('p', null, prepared ? 'ready' : 'too soon'); }
  await act(async () => {
    mounted = await mountReact(createElement(App), {
      parse: JSON.parse, prepare: async (data) => { expect(data).toBeUndefined(); prepared = true; }, onMounted: committed,
    });
  });
  expect(document.querySelector('p')?.textContent).toBe('ready');
  expect(committed).toHaveBeenCalledWith({ hydrated: false });
});

it('preserves root StrictMode effect replay and useId hydration identity', async () => {
  let setups = 0;
  function App() {
    const id = useId();
    useEffect(() => { setups++; }, []);
    return createElement('label', { htmlFor: id }, createElement('input', { id }));
  }
  const tree = createElement(StrictMode, null, createElement(App));
  document.body.innerHTML = '<div id="root">' + renderToString(tree) + '</div><script id="__PB_SSR_DATA__" type="application/json">{}</script>';
  const id = document.querySelector('input')!.id;
  const errors = vi.fn();
  await act(async () => { mounted = await mountReact(tree, { parse: JSON.parse, reactOptions: { onRecoverableError: errors } }); });
  expect(document.querySelector('input')!.id).toBe(id);
  expect(errors).not.toHaveBeenCalled();
  // Check a fresh client root as well as hydration.
  await act(async () => { mounted?.unmount(); mounted = undefined; });
  setups = 0;
  document.body.innerHTML = '<div id="root"></div>';
  const committed = vi.fn();
  await act(async () => { mounted = await mountReact(tree, { parse: JSON.parse, onMounted: committed }); });
  expect(setups).toBe(2);
  expect(committed).toHaveBeenCalledOnce();
});

it('hydrates stateless server markup without a PBSSR bootstrap element', async () => {
  const app = createElement('button', null, 'stateless');
  document.body.innerHTML = '<div id="root">' + renderToString(app) + '</div>';
  const original = document.querySelector('button');
  await act(async () => { mounted = await mountReact(app); });
  expect(document.querySelector('button')).toBe(original);
});

it('lets React construct head tags and keeps them outside the hydration body', async () => {
  const { renderReactPage } = await import('../js/react-server.js');
  const page = renderReactPage(createElement(StrictMode, null,
    createElement('title', null, 'Framework title'),
    createElement('meta', { name: 'description', content: 'Framework description' }),
    createElement('main', null, 'body'),
  ));
  expect(page.headHtml).toContain('<title data-pbssr-head>Framework title</title>');
  expect(page.headHtml).toContain('Framework description');
  expect(page.html).toBe('<main>body</main>');
});

it('omits the Commit wrapper fiber when onMounted is not provided', async () => {
  function App() {
    return createElement('p', null, 'direct');
  }
  const app = createElement(App);
  document.body.innerHTML = '<div id="root"></div>';
  await act(async () => { mounted = await mountReact(app); });
  const rootFiber = (mounted as unknown as { _internalRoot?: { current?: { child?: { type?: unknown } } } })._internalRoot?.current;
  expect(rootFiber?.child?.type).toBe(App);

  await act(async () => { mounted?.unmount(); mounted = undefined; });
  document.body.innerHTML = '<div id="root"></div>';
  const onMounted = vi.fn();
  await act(async () => { mounted = await mountReact(app, { onMounted }); });
  const wrappedFiber = (mounted as unknown as { _internalRoot?: { current?: { child?: { type?: { name?: string } } } } })._internalRoot?.current;
  expect(wrappedFiber?.child?.type?.name).toBe('Commit');
  expect(onMounted).toHaveBeenCalledWith({ hydrated: false });
});

it('streams a React tree to a Response with renderReactStream', async () => {
  const { renderReactStream } = await import('../js/react-server.js');
  function IdBox() {
    const id = useId();
    return createElement('div', { id }, 'streamed');
  }
  const res = await renderReactStream(createElement(IdBox), {
    status: 201,
    headers: { 'x-custom': 'ok' },
    allReady: true,
    identifierPrefix: 'pb-',
  });
  expect(res.status).toBe(201);
  expect(res.headers.get('content-type')).toBe('text/html; charset=utf-8');
  expect(res.headers.get('x-custom')).toBe('ok');
  const html = await res.text();
  expect(html).toContain('id="_pb-');
  expect(html).toContain('streamed');
});

it('streams React Suspense into Vite index.html via renderReactPageStream and createRequestHandler', async () => {
  const { renderReactPageStream } = await import('../js/react-server.js');
  let resolveData!: (value: string) => void;
  const dataPromise = new Promise<string>((resolve) => { resolveData = resolve; });

  function AsyncGreeting() {
    const greeting = use(dataPromise);
    return createElement('p', null, greeting);
  }

  function App() {
    return createElement(
      Suspense,
      { fallback: createElement('p', null, 'loading...') },
      createElement(AsyncGreeting),
    );
  }

  const handler = createRequestHandler(async () => ({
    ...(await renderReactPageStream(createElement(App), {
      status: 200,
      headers: { 'x-react-stream': '1' },
    })),
    bootstrap: { ready: true },
  }));

  const responsePromise = handler(new Request('https://example.test/'), {
    template: '<!doctype html><html><head></head><body><div id="root"></div></body></html>',
  });

  // Resolve async data so the Suspense boundary completes and streams out.
  resolveData('hello from suspense');
  const response = await responsePromise;
  expect(response.status).toBe(200);
  expect(response.headers.get('x-react-stream')).toBe('1');
  const html = await response.text();
  expect(html).toContain('<!doctype html><html><head></head><body><div id="root">');
  expect(html).toContain('hello from suspense');
  expect(html).toContain('<script id="__PB_SSR_DATA__" type="application/json">{"ready":true}</script>');
  expect(html.endsWith('</body></html>')).toBe(true);
});
