// @vitest-environment jsdom
import {
  act,
  createElement,
  StrictMode,
  Suspense,
  use,
  useEffect,
  useId,
} from 'react';
import type { Root } from 'react-dom/client';
import { renderToString } from 'react-dom/server';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { mountDocument } from '../js/client.js';
import { mountReact, mountReactDocument } from '../js/react.js';
import { defineReactServer } from '../js/react-server.js';

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true });

let mounted: Root | undefined;

afterEach(async () => {
  if (mounted) {
    await act(async () => mounted?.unmount());
    mounted = undefined;
  }
  document.head.innerHTML = '';
  document.body.innerHTML = '';
  document.documentElement.removeAttribute('lang');
});

const TEMPLATE =
  '<!doctype html><html lang="en"><head><!--pbssr-head--></head><body><div id="root"></div></body></html>';

function installDocument(html: string) {
  const parsed = new DOMParser().parseFromString(`<!doctype html>${html}`, 'text/html');
  document.documentElement.innerHTML = parsed.documentElement.innerHTML;
  if (parsed.documentElement.lang) document.documentElement.lang = parsed.documentElement.lang;
}

function FullDocument({ label }: { label: string }) {
  const id = useId();
  const payload = JSON.stringify({ label });
  return createElement(
    'html',
    { lang: 'en' },
    createElement(
      'head',
      null,
      createElement('meta', { charSet: 'utf-8' }),
      createElement('title', null, 'SSR title'),
      createElement('link', {
        rel: 'stylesheet',
        href: '/assets/app.css',
        nonce: 'csp-nonce',
      }),
      createElement('meta', { 'data-pbssr-head': '', name: 'description', content: 'srv' }),
    ),
    createElement(
      'body',
      null,
      createElement(
        'div',
        { id: 'root' },
        createElement('label', { htmlFor: id }, label),
        createElement('input', { id }),
      ),
      createElement('script', {
        id: '__PB_SSR_DATA__',
        type: 'application/json',
        dangerouslySetInnerHTML: { __html: payload },
      }),
      createElement('script', {
        type: 'module',
        src: '/assets/app.js',
        nonce: 'csp-nonce',
      }),
    ),
  );
}

describe('mountReactDocument', () => {
  it('hydrates a full document on explicit shouldHydrate while preserving head, assets, nonce, payload, and useId', async () => {
    const ssrHtml = renderToString(
      createElement(StrictMode, null, createElement(FullDocument, { label: 'hello' })),
    );
    installDocument(ssrHtml);

    const title = document.querySelector('title');
    const link = document.querySelector('link[href="/assets/app.css"]');
    const assetScript = document.querySelector('script[src="/assets/app.js"]');
    const payload = document.getElementById('__PB_SSR_DATA__');
    const input = document.querySelector('input');
    const serverId = input?.id;
    expect(serverId).toBeTruthy();

    const errors = vi.fn();
    const shouldHydrate = vi.fn(() => true);
    const beforeHydrate = vi.fn();
    const beforeRender = vi.fn();
    const hydrate = vi.fn(() => createElement(FullDocument, { label: 'hello' }));
    const render = vi.fn(() => createElement('div', null, 'unexpected client render'));
    const onMounted = vi.fn();

    await act(async () => {
      mounted = await mountReactDocument({
        shouldHydrate,
        hydrate,
        render,
        wrap: (children) => createElement(StrictMode, null, children),
        beforeHydrate,
        beforeRender,
        onMounted,
        reactOptions: { onRecoverableError: errors },
      });
    });

    expect(shouldHydrate).toHaveBeenCalledOnce();
    expect(beforeHydrate).toHaveBeenCalledOnce();
    expect(beforeRender).not.toHaveBeenCalled();
    expect(hydrate).toHaveBeenCalledOnce();
    expect(render).not.toHaveBeenCalled();
    expect(errors).not.toHaveBeenCalled();

    expect(document.querySelector('title')).toBe(title);
    expect(document.title).toBe('SSR title');
    expect(document.querySelector('link[href="/assets/app.css"]')).toBe(link);
    expect(document.querySelector('link[href="/assets/app.css"]')?.getAttribute('nonce')).toBe('csp-nonce');
    expect(document.querySelector('script[src="/assets/app.js"]')).toBe(assetScript);
    expect(document.querySelector('script[src="/assets/app.js"]')?.getAttribute('nonce')).toBe('csp-nonce');
    expect(document.getElementById('__PB_SSR_DATA__')).toBe(payload);
    expect(JSON.parse(payload!.textContent!)).toEqual({ label: 'hello' });
    expect(document.querySelector('[data-pbssr-head]')?.getAttribute('content')).toBe('srv');

    expect(document.querySelector('input')?.id).toBe(serverId);
    expect(onMounted).toHaveBeenCalledTimes(1);
    expect(onMounted).toHaveBeenCalledWith({ hydrated: true });
  });

  it('renders a non-hydrated shell after beforeRender, never hydrating markup/payload even when present', async () => {
    installDocument(
      '<html lang="en"><head><title>Old</title><link rel="stylesheet" href="/assets/app.css"></head>' +
        '<body><div id="root"><p>stale server markup</p></div>' +
        '<script id="__PB_SSR_DATA__" type="application/json">{"stale":true}</script></body></html>',
    );
    const order: string[] = [];
    let setups = 0;

    function ShellChild() {
      const id = useId();
      useEffect(() => {
        setups++;
      }, []);
      return createElement(
        'div',
        { id: 'root' },
        createElement('label', { htmlFor: id }, 'client'),
        createElement('input', { id }),
      );
    }

    function ShellDocument() {
      return createElement(
        'html',
        { lang: 'en' },
        createElement(
          'head',
          null,
          createElement('title', null, 'Client shell'),
          createElement('link', { rel: 'stylesheet', href: '/assets/app.css' }),
        ),
        createElement('body', null, createElement(ShellChild)),
      );
    }

    const shouldHydrate = vi.fn(() => false);
    const hydrate = vi.fn(() => createElement('div', null, 'hydrated'));
    const beforeHydrate = vi.fn();
    const beforeRender = vi.fn(async () => {
      order.push('beforeRender:start');
      await Promise.resolve();
      order.push('beforeRender:end');
    });
    const render = vi.fn(() => {
      order.push('render-tree');
      return createElement(ShellDocument);
    });
    const onMounted = vi.fn(() => order.push('onMounted'));

    await act(async () => {
      mounted = await mountReactDocument({
        shouldHydrate,
        hydrate,
        render,
        wrap: (children) => createElement(StrictMode, null, children),
        beforeHydrate,
        beforeRender,
        onMounted,
      });
    });

    expect(order).toEqual([
      'beforeRender:start',
      'beforeRender:end',
      'render-tree',
      'onMounted',
    ]);
    expect(shouldHydrate).toHaveBeenCalledOnce();
    expect(hydrate).not.toHaveBeenCalled();
    expect(beforeHydrate).not.toHaveBeenCalled();
    expect(document.title).toBe('Client shell');
    expect(document.querySelector('#root')?.textContent).toContain('client');
    expect(document.querySelector('#root')?.textContent).not.toContain('stale');
    expect(document.querySelector('link[href="/assets/app.css"]')).not.toBeNull();
    expect(setups).toBe(2);
    expect(onMounted).toHaveBeenCalledTimes(1);
    expect(onMounted).toHaveBeenCalledWith({ hydrated: false });
  });

  it('does not mount or invoke callbacks when beforeRender rejects', async () => {
    installDocument('<html lang="en"><head><title>Keep</title></head><body><div id="root"></div></body></html>');
    const render = vi.fn(() => createElement('p', null, 'never'));
    const onMounted = vi.fn();

    await expect(
      mountReactDocument({
        shouldHydrate: () => false,
        hydrate: () => createElement('p', null, 'never'),
        render,
        beforeRender: async () => {
          throw new Error('prepare failed');
        },
        onMounted,
      }),
    ).rejects.toThrow('prepare failed');

    expect(render).not.toHaveBeenCalled();
    expect(onMounted).not.toHaveBeenCalled();
    expect(document.title).toBe('Keep');
  });
});

describe('defineReactServer', () => {
  it('omits bootstrap and does not leak load/context values by default', async () => {
    const handler = defineReactServer<{ secretContext: string }, { secret: string }, unknown>({
      load: async () => ({ secret: 'TOP_SECRET_LOAD_VALUE' }),
      render: (data) => createElement('main', null, `public:${data.secret.length}`),
    });

    const response = await handler(new Request('https://example.test/'), {
      template: TEMPLATE,
      secretContext: 'TOP_SECRET_CONTEXT_VALUE',
    });
    const html = await response.text();

    expect(response.status).toBe(200);
    expect(html).toContain('public:');
    expect(html).not.toContain('TOP_SECRET_LOAD_VALUE');
    expect(html).not.toContain('TOP_SECRET_CONTEXT_VALUE');
    expect(html).not.toContain('__PB_SSR_DATA__');
    expect(html).not.toContain('<script id="__PB_SSR_DATA__"');
  });

  it('short-circuits with a raw load Response without calling render or bootstrap', async () => {
    const short = new Response(null, { status: 302, headers: { location: '/next' } });
    const render = vi.fn(() => createElement('main', null, 'should not render'));
    const bootstrap = vi.fn(() => ({ leaked: true }));
    const handler = defineReactServer({
      load: () => short,
      render,
      bootstrap,
    });

    const response = await handler(new Request('https://example.test/'), { template: TEMPLATE });
    expect(response).toBe(short);
    expect(response.status).toBe(302);
    expect(response.headers.get('location')).toBe('/next');
    expect(render).not.toHaveBeenCalled();
    expect(bootstrap).not.toHaveBeenCalled();
  });

  it('supports rendered head tags, opt-in bootstrap escaping, per-request nonce, status, and headers', async () => {
    const evil = '</script><img src=x onerror=alert(1)>\u2028<!--&$&';
    const handler = defineReactServer<
      Record<string, never>,
      { evil: string; public: string },
      { evil: string; public: string }
    >({
      load: () => ({ evil, public: 'visible' }),
      render: (data) =>
        createElement(
          'main',
          null,
          createElement('title', null, 'Define Server'),
          createElement('p', null, data.public),
        ),
      bootstrap: (data) => data,
      response: () => ({
        status: 201,
        headers: { 'x-react-server': 'yes' },
        headHtml: '<meta data-pbssr-head name="custom" content="ok">',
        nonce: 'n"1><script>',
      }),
    });

    const response = await handler(new Request('https://example.test/'), { template: TEMPLATE });
    const html = await response.text();
    const parsed = new DOMParser().parseFromString(html, 'text/html');

    expect(response.status).toBe(201);
    expect(response.headers.get('x-react-server')).toBe('yes');
    expect(parsed.head.querySelector('title[data-pbssr-head]')?.textContent).toBe('Define Server');
    expect(parsed.head.querySelector('meta[name="custom"]')?.getAttribute('content')).toBe('ok');
    const script = parsed.getElementById('__PB_SSR_DATA__');
    expect(script).not.toBeNull();
    expect(script?.getAttribute('nonce')).toBe('n"1><script>');
    expect(html).toContain('nonce="n&quot;1&gt;&lt;script&gt;"');
    expect(html).toContain('\\u003c/script\\u003e');
    expect(html).not.toContain('</script><img');
    expect(parsed.querySelector('img')).toBeNull();
    expect(JSON.parse(script!.textContent!)).toEqual({ evil, public: 'visible' });
  });

  it('supports bootstrap returning undefined without emitting a payload script', async () => {
    const handler = defineReactServer({
      load: () => ({ private: 'SECRET' }),
      render: () => createElement('p', null, 'ok'),
      bootstrap: () => undefined,
    });
    const response = await handler(new Request('https://example.test/'), { template: TEMPLATE });
    const html = await response.text();
    expect(html).toContain('ok');
    expect(html).not.toContain('__PB_SSR_DATA__');
    expect(html).not.toContain('SECRET');
  });

  it('supports streaming with renderReactPageStream while preserving response metadata and bootstrap', async () => {
    let resolveData!: (value: string) => void;
    const dataPromise = new Promise<string>((resolve) => {
      resolveData = resolve;
    });
    function Greeting() {
      const value = use(dataPromise);
      return createElement('p', null, value);
    }
    function App() {
      return createElement(
        Suspense,
        { fallback: createElement('p', null, 'loading') },
        createElement(Greeting),
      );
    }

    const handler = defineReactServer({
      stream: true,
      load: async () => ({ public: 'stream-value' }),
      render: () => createElement(App),
      bootstrap: (data) => data,
      response: () => ({ status: 202, headers: { 'x-streamed': '1' } }),
    });

    resolveData('hello stream');
    const response = await handler(new Request('https://example.test/'), { template: TEMPLATE });
    expect(response.status).toBe(202);
    expect(response.headers.get('x-streamed')).toBe('1');
    const html = await response.text();
    expect(html).toContain('hello stream');
    const parsed = new DOMParser().parseFromString(html, 'text/html');
    expect(JSON.parse(parsed.getElementById('__PB_SSR_DATA__')!.textContent!)).toEqual({
      public: 'stream-value',
    });
  });
});

describe('bootstrap payload client error handling', () => {
  it('treats explicit null, missing, and malformed payloads as unusable with parse/onBootstrapError', async () => {
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {});
    try {
      for (const raw of ['null', '{bad', undefined]) {
        document.body.innerHTML =
          '<div id="root"><p>server</p></div>' +
          (raw === undefined
            ? ''
            : `<script id="__PB_SSR_DATA__" type="application/json">${raw}</script>`);
        const onBootstrapError = vi.fn();
        const docRender = vi.fn(() => 'client');
        expect(
          await mountDocument({
            parse: (text) => {
              const parsed = JSON.parse(text) as unknown;
              return parsed === null ? undefined : (parsed as object);
            },
            onBootstrapError,
            render: docRender,
            hydrate: () => 'hydrated',
          }),
        ).toBe('client');
        expect(docRender).toHaveBeenCalledOnce();
        if (raw === undefined) expect(onBootstrapError).not.toHaveBeenCalled();
        else expect(onBootstrapError).toHaveBeenCalledOnce();
      }
      expect(warn).not.toHaveBeenCalled();
    } finally {
      warn.mockRestore();
    }
  });

  it('mountReact falls back to client render with app(undefined) for malformed bootstrap and reports it', async () => {
    document.body.innerHTML =
      '<div id="root"><p>stale</p></div><script id="__PB_SSR_DATA__" type="application/json">{bad</script>';
    const onBootstrapError = vi.fn();
    const onMounted = vi.fn();
    await act(async () => {
      mounted = await mountReact<{ label: string }>(
        (bootstrap) => createElement('p', null, bootstrap?.label ?? 'fallback'),
        { parse: (raw) => JSON.parse(raw) as { label: string }, onBootstrapError, onMounted },
      );
    });
    expect(document.querySelector('p')?.textContent).toBe('fallback');
    expect(onBootstrapError).toHaveBeenCalledOnce();
    expect(onBootstrapError.mock.calls[0]?.[0]).toBeInstanceOf(SyntaxError);
    expect(onMounted).toHaveBeenCalledWith({ hydrated: false });
  });
});
