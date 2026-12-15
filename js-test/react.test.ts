// @vitest-environment jsdom
import { act, createElement, StrictMode, Suspense, use, useEffect, useId, useState } from 'react';
import { renderToString } from 'react-dom/server';
import { hydrateRoot, type Root } from 'react-dom/client';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { DocumentBodyAssets, DocumentHeadAssets, mountReact } from '../js/react.js';
import {
  DocumentBodyAssets as ServerDocumentBodyAssets,
  DocumentHeadAssets as ServerDocumentHeadAssets,
} from '../js/react-server.js';
import { createRequestHandler, extractTemplateAssets, renderDocument, type TemplateAssets } from '../js/server.js';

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

describe('mountReact factory input', () => {
  it('hydrates stateless markup without a bootstrap script', async () => {
    function App({ label }: { label: string }) {
      return createElement('button', null, label);
    }
    document.body.innerHTML = '<div id="root">' + renderToString(createElement(App, { label: 'stateless' })) + '</div>';
    const original = document.querySelector('button');
    const factory = vi.fn((bootstrap: unknown) => {
      expect(bootstrap).toBeUndefined();
      return createElement(App, { label: 'stateless' });
    });
    const onMounted = vi.fn();
    await act(async () => {
      mounted = await mountReact(factory, { onMounted });
    });
    expect(factory).toHaveBeenCalledOnce();
    expect(document.querySelector('button')).toBe(original);
    expect(onMounted).toHaveBeenCalledWith({ hydrated: true });
  });

  it('passes validated bootstrap to factory after prepare resolves without mutable module state', async () => {
    type State = { count: number };
    const order: string[] = [];
    function Counter({ initialCount }: { initialCount: number }) {
      const [count, setCount] = useState(initialCount);
      return createElement('button', { onClick: () => setCount(count + 1) }, String(count));
    }
    const response = renderDocument('<html><head><!--pbssr-head--></head><body><div id="root"></div></body></html>', {
      html: renderToString(createElement(Counter, { initialCount: 5 })),
      bootstrap: { count: 5 },
    });
    const parsed = new DOMParser().parseFromString(await response.text(), 'text/html');
    document.body.innerHTML = parsed.body.innerHTML;
    const original = document.querySelector('button');
    const errors = vi.fn();

    await act(async () => {
      mounted = await mountReact<State>(
        (bootstrap) => {
          order.push(`factory:${bootstrap?.count ?? 'none'}`);
          return createElement(Counter, { initialCount: bootstrap?.count ?? 0 });
        },
        {
          parse: (raw) => JSON.parse(raw) as State,
          prepare: async (state) => {
            order.push(`prepare:${state?.count ?? 'none'}`);
          },
          reactOptions: { onRecoverableError: errors },
        },
      );
    });

    expect(order).toEqual(['prepare:5', 'factory:5']);
    expect(document.querySelector('button')).toBe(original);
    expect(errors).not.toHaveBeenCalled();
    await act(async () => document.querySelector('button')!.click());
    expect(document.querySelector('button')?.textContent).toBe('6');
  });

  it('falls back to client render with app(undefined) when bootstrap is missing or invalid', async () => {
    type State = { label: string };
    function App({ label }: { label: string }) {
      return createElement('p', null, label);
    }

    // Invalid JSON bootstrap
    document.body.innerHTML =
      '<div id="root"><p>stale</p></div><script id="__PB_SSR_DATA__" type="application/json">{invalid</script>';
    const onMountedInvalid = vi.fn();
    await act(async () => {
      mounted = await mountReact<State>(
        (bootstrap) => createElement(App, { label: bootstrap?.label ?? 'fallback-invalid' }),
        {
          parse: (raw) => JSON.parse(raw) as State,
          onMounted: onMountedInvalid,
        },
      );
    });
    expect(document.querySelector('p')?.textContent).toBe('fallback-invalid');
    expect(onMountedInvalid).toHaveBeenCalledWith({ hydrated: false });

    // Missing bootstrap when parse is provided
    await act(async () => { mounted?.unmount(); mounted = undefined; });
    document.body.innerHTML = '<div id="root"><p>stale</p></div>';
    const onMountedMissing = vi.fn();
    await act(async () => {
      mounted = await mountReact<State>(
        (bootstrap) => createElement(App, { label: bootstrap?.label ?? 'fallback-missing' }),
        {
          parse: (raw) => JSON.parse(raw) as State,
          onMounted: onMountedMissing,
        },
      );
    });
    expect(document.querySelector('p')?.textContent).toBe('fallback-missing');
    expect(onMountedMissing).toHaveBeenCalledWith({ hydrated: false });
  });

  it('renders client-only shell with app(undefined) when root div is empty', async () => {
    document.body.innerHTML = '<div id="root"></div>';
    const factory = vi.fn((bootstrap: { name: string } | undefined) =>
      createElement('p', null, bootstrap ? bootstrap.name : 'client-only'),
    );
    const onMounted = vi.fn();
    await act(async () => {
      mounted = await mountReact(factory, { onMounted });
    });
    expect(factory).toHaveBeenCalledWith(undefined);
    expect(document.querySelector('p')?.textContent).toBe('client-only');
    expect(onMounted).toHaveBeenCalledWith({ hydrated: false });
  });

  it('preserves StrictMode root, useId parity, and fires onMounted once under StrictMode', async () => {
    let setups = 0;
    function App({ tag }: { tag: string }) {
      const id = useId();
      useEffect(() => { setups++; }, []);
      return createElement('label', { htmlFor: id, 'data-tag': tag }, createElement('input', { id }));
    }
    const serverTree = createElement(StrictMode, null, createElement(App, { tag: 'ok' }));
    document.body.innerHTML =
      '<div id="root">' + renderToString(serverTree) + '</div>' +
      '<script id="__PB_SSR_DATA__" type="application/json">{"tag":"ok"}</script>';
    const serverId = document.querySelector('input')!.id;
    const errors = vi.fn();
    const onMounted = vi.fn();

    await act(async () => {
      mounted = await mountReact<{ tag: string }>(
        (bootstrap) => createElement(StrictMode, null, createElement(App, { tag: bootstrap?.tag ?? 'fallback' })),
        {
          parse: (raw) => JSON.parse(raw) as { tag: string },
          onMounted,
          reactOptions: { onRecoverableError: errors },
        },
      );
    });

    expect(document.querySelector('input')!.id).toBe(serverId);
    expect(errors).not.toHaveBeenCalled();
    expect(onMounted).toHaveBeenCalledTimes(1);
    expect(onMounted).toHaveBeenCalledWith({ hydrated: true });
    expect(setups).toBe(2);
    const rootFiber = (mounted as unknown as { _internalRoot?: { current?: { child?: { elementType?: unknown } } } })._internalRoot?.current;
    expect(rootFiber?.child?.elementType).toBe(StrictMode);
  });

  it('rejects without calling factory, mounting, or removing [data-pbssr-head] tags when prepare fails', async () => {
    document.head.innerHTML = '<title data-pbssr-head>Keep me</title>';
    document.body.innerHTML = '<div id="root"><p>server</p></div>';
    const factory = vi.fn(() => createElement('p', null, 'client'));
    const onMounted = vi.fn();

    await expect(
      mountReact(factory, {
        prepare: async () => { throw new Error('prepare failed'); },
        onMounted,
      }),
    ).rejects.toThrow('prepare failed');

    expect(factory).not.toHaveBeenCalled();
    expect(onMounted).not.toHaveBeenCalled();
    expect(document.head.querySelector('[data-pbssr-head]')?.textContent).toBe('Keep me');
    expect(document.querySelector('p')?.textContent).toBe('server');
  });

  it('forwards hydration errors to reactOptions.onRecoverableError', async () => {
    document.body.innerHTML = '<div id="root"><span>server-mismatch</span></div>';
    const onRecoverableError = vi.fn();

    await act(async () => {
      mounted = await mountReact(
        () => createElement('div', null, 'client-mismatch'),
        { reactOptions: { onRecoverableError } },
      );
    });

    expect(onRecoverableError).toHaveBeenCalled();
  });
});

describe('DocumentHeadAssets and DocumentBodyAssets', () => {
  it('re-exports identical components from pbssr/react and pbssr/react-server', () => {
    expect(ServerDocumentHeadAssets).toBe(DocumentHeadAssets);
    expect(ServerDocumentBodyAssets).toBe(DocumentBodyAssets);
  });

  it('preserves inline script text through full-document rendering', () => {
    const content = `
  const label = '<!-- keep me -->';
  const markup = '<link rel="stylesheet" href="/inside-script.css">';
`;
    const template = `<!-- <script src="/ignored.js"></script> -->
<link rel="stylesheet" href="/site.css">
<script>${content}</script>`;
    const assets = extractTemplateAssets(template);

    expect(assets.inlineScripts).toEqual([{ content }]);
    expect(assets.scripts).toEqual([]);
    expect(assets.stylesheets).toEqual(['/site.css']);

    const html = renderToString(createElement(DocumentBodyAssets, { assets }));
    const parsed = new DOMParser().parseFromString(html, 'text/html');
    expect(parsed.querySelector('script')?.textContent).toBe(content);
  });

  it('preserves tag order, attributes, inline Vite dev scripts, and CSP nonces without duplicating assets', () => {
    const devTemplate = `<!doctype html>
<html lang="en">
  <head>
    <meta charset="utf-8" />
    <link rel="stylesheet" href="/assets/base.css" media="screen" crossorigin="anonymous" integrity="sha384-base" />
    <link rel="modulepreload" href="/assets/vendor.js" crossorigin />
    <link rel="modulepreload" href="/assets/shared.js" />
    <link rel="stylesheet" href="/assets/theme.css" />
    <script type="module">import RefreshRuntime from "/@react-refresh"; RefreshRuntime.injectIntoGlobalHook(window);</script>
    <script type="module" src="/@vite/client"></script>
  </head>
  <body>
    <div id="root"></div>
    <script defer src="/legacy.js" nomodule></script>
    <script type="module" src="/src/main.tsx" crossorigin></script>
  </body>
</html>`;

    const assets = extractTemplateAssets(devTemplate);
    // Extracted metadata preserves exact interleaved template order before React's modulepreload hoisting.
    expect(assets.headAssets?.map((a) => [a.rel, a.href])).toEqual([
      ['stylesheet', '/assets/base.css'],
      ['modulepreload', '/assets/vendor.js'],
      ['modulepreload', '/assets/shared.js'],
      ['stylesheet', '/assets/theme.css'],
    ]);

    const html = renderToString(
      createElement(
        'html',
        { lang: 'en' },
        createElement(
          'head',
          null,
          createElement('title', null, 'My App'),
          createElement(DocumentHeadAssets, { assets, nonce: 'req-nonce-123' }),
        ),
        createElement(
          'body',
          null,
          createElement('div', { id: 'root' }, createElement('main', null, 'hello')),
          createElement(DocumentBodyAssets, { assets, nonce: 'req-nonce-123' }),
        ),
      ),
    );

    const parsed = new DOMParser().parseFromString(`<!doctype html>${html}`, 'text/html');
    const headLinks = Array.from(parsed.head.querySelectorAll('link'));
    const stylesheets = headLinks.filter((el) => el.getAttribute('rel') === 'stylesheet');
    const preloads = headLinks.filter((el) => el.getAttribute('rel') === 'modulepreload');
    expect(stylesheets.map((el) => el.getAttribute('href'))).toEqual([
      '/assets/base.css',
      '/assets/theme.css',
    ]);
    expect(preloads.map((el) => el.getAttribute('href'))).toEqual([
      '/assets/vendor.js',
      '/assets/shared.js',
    ]);
    expect(stylesheets[0]?.getAttribute('media')).toBe('screen');
    expect(stylesheets[0]?.getAttribute('crossorigin')).toBe('anonymous');
    expect(stylesheets[0]?.getAttribute('integrity')).toBe('sha384-base');
    expect(preloads[0]?.getAttribute('crossorigin')).toBe('');
    for (const link of headLinks) {
      expect(link.getAttribute('nonce')).toBe('req-nonce-123');
    }
    // No script tags leaked into head.
    expect(parsed.head.querySelectorAll('script')).toHaveLength(0);

    const bodyScripts = Array.from(parsed.body.querySelectorAll('script'));
    expect(bodyScripts).toHaveLength(4);
    expect(bodyScripts[0]?.getAttribute('type')).toBe('module');
    expect(bodyScripts[0]?.textContent).toContain('RefreshRuntime.injectIntoGlobalHook');
    expect(bodyScripts[1]?.getAttribute('src')).toBe('/@vite/client');
    expect(bodyScripts[1]?.getAttribute('type')).toBe('module');
    expect(bodyScripts[2]?.getAttribute('src')).toBe('/legacy.js');
    expect(bodyScripts[2]?.hasAttribute('defer')).toBe(true);
    expect(bodyScripts[2]?.hasAttribute('nomodule')).toBe(true);
    expect(bodyScripts[2]?.getAttribute('type')).toBeNull();
    expect(bodyScripts[3]?.getAttribute('src')).toBe('/src/main.tsx');
    expect(bodyScripts[3]?.getAttribute('crossorigin')).toBe('');
    for (const script of bodyScripts) {
      expect(script.getAttribute('nonce')).toBe('req-nonce-123');
    }
    // No link tags duplicated in body.
    expect(parsed.body.querySelectorAll('link')).toHaveLength(0);
  });

  it('handles empty, null, undefined, and hand-crafted TemplateAssets cleanly', () => {
    expect(renderToString(createElement(DocumentHeadAssets, { assets: undefined }))).toBe('');
    expect(renderToString(createElement(DocumentHeadAssets, { assets: null }))).toBe('');
    expect(renderToString(createElement(DocumentBodyAssets, { assets: undefined }))).toBe('');
    expect(renderToString(createElement(DocumentBodyAssets, { assets: null }))).toBe('');

    const manualAssets: TemplateAssets = {
      stylesheets: ['/a.css', '/a.css'],
      modulePreloads: ['/chunk.js'],
      inlineScripts: [{ type: 'module', content: 'console.log("init")' }],
      scripts: ['/entry.js', '/entry.js'],
      headAssets: [
        { rel: 'stylesheet', href: '/a.css' },
        { rel: 'modulepreload', href: '/chunk.js' },
      ],
      bodyAssets: [
        { type: 'module', content: 'console.log("init")' },
        { src: '/entry.js', type: 'module' },
      ],
    };
    const headHtml = renderToString(createElement(DocumentHeadAssets, { assets: manualAssets }));
    expect(headHtml.match(/\/a\.css/g)).toHaveLength(1);
    expect(headHtml).toContain('rel="modulepreload"');
    expect(headHtml).not.toContain('nonce=');

    const bodyHtml = renderToString(createElement(DocumentBodyAssets, { assets: manualAssets }));
    expect(bodyHtml.match(/\/entry\.js/g)).toHaveLength(1);
    expect(bodyHtml).toContain('type="module"');
    expect(bodyHtml.indexOf('console.log("init")')).toBeLessThan(bodyHtml.indexOf('/entry.js'));
  });

  it('blocks hostile URLs and unsafe event-handler attributes even on manual TemplateAssets', () => {
    const hostileAssets: TemplateAssets = {
      scripts: [],
      stylesheets: [],
      modulePreloads: [],
      inlineScripts: [],
      headAssets: [
        {
          rel: 'stylesheet',
          href: '/safe.css?q="><script>alert(1)</script>',
          attributes: {
            media: 'screen',
            onload: 'alert(1)',
            onerror: 'alert(2)',
            dangerouslySetInnerHTML: 'hack',
          },
        },
        { rel: 'stylesheet', href: 'javascript:alert(1)' },
        { rel: 'modulepreload', href: 'vbscript:msgbox(1)' },
      ],
      bodyAssets: [
        { src: 'javascript:alert(3)', type: 'module' },
        {
          src: '/app.js',
          type: 'module',
          attributes: {
            integrity: 'sha384-ok',
            onload: 'alert(4)',
          },
        },
      ],
    };

    const headHtml = renderToString(createElement(DocumentHeadAssets, { assets: hostileAssets, nonce: 'n"1><x>' }));
    expect(headHtml).not.toContain('javascript:');
    expect(headHtml).not.toContain('vbscript:');
    expect(headHtml).not.toContain('onload');
    expect(headHtml).not.toContain('onerror');
    expect(headHtml).not.toContain('<script>');
    expect(headHtml).toContain('media="screen"');
    expect(headHtml).toContain('nonce="n&quot;1&gt;&lt;x&gt;"');

    const bodyHtml = renderToString(createElement(DocumentBodyAssets, { assets: hostileAssets }));
    expect(bodyHtml).not.toContain('javascript:');
    expect(bodyHtml).not.toContain('onload');
    expect(bodyHtml).toContain('integrity="sha384-ok"');
  });

  it('hydrates full-document assets cleanly without recoverable errors or duplicate tags', async () => {
    const assets = extractTemplateAssets(
      '<html><head><link rel="stylesheet" href="/app.css" crossorigin /><link rel="modulepreload" href="/v.js" crossorigin /></head><body><div id="root"></div><script type="module" src="/app.js" crossorigin></script></body></html>',
    );
    function FullDoc() {
      return createElement(
        'div',
        { id: 'doc-sim' },
        createElement('header', null, createElement(DocumentHeadAssets, { assets })),
        createElement('main', null, 'content'),
        createElement('footer', null, createElement(DocumentBodyAssets, { assets })),
      );
    }

    const ssrHtml = renderToString(createElement(FullDoc));
    document.body.innerHTML = `<div id="host">${ssrHtml}</div>`;
    const errors = vi.fn();
    const host = document.getElementById('host')!;
    await act(async () => {
      mounted = hydrateRoot(host, createElement(FullDoc), { onRecoverableError: errors });
    });

    expect(errors).not.toHaveBeenCalled();
    expect(host.querySelectorAll('link[rel="stylesheet"]')).toHaveLength(1);
    expect(host.querySelectorAll('link[rel="modulepreload"]')).toHaveLength(1);
    expect(host.querySelectorAll('script[src="/app.js"]')).toHaveLength(1);
  });
});
