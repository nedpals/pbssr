// @vitest-environment jsdom
import { afterEach, describe, expect, it, vi } from 'vitest';
import {
  createRequestHandler,
  extractHoistedHeadTags,
  extractTemplateAssets,
  renderDocument,
  renderDocumentStream,
  serializeBootstrap,
} from '../js/server.js';
import { mountDocument } from '../js/client.js';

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

  it('rejects missing or duplicate root/outlet markers', () => {
    for (const template of ['<head></head>', '<!--pbssr-head-->', '<!--pbssr-head--><div id="root"></div><div id="root"></div>']) {
      expect(() => renderDocument(template, { html: 'body' })).toThrow(/exactly one/);
    }
  });

  it('injects headHtml before </head> when no head marker is present and leaves empty head unchanged', async () => {
    const template = '<!doctype html><html><HEAD><meta charset="utf-8"></HEAD><body><div id="root"></div></body></html>';
    const withHead = renderDocument(template, {
      html: '<p>hi</p>',
      headHtml: '<title>$&injected</title>',
    });
    expect(await withHead.text()).toBe(
      '<!doctype html><html><HEAD><meta charset="utf-8"><title>$&injected</title></HEAD><body><div id="root"><p>hi</p></div></body></html>',
    );

    const withoutHead = renderDocument(template, { html: '<p>hi</p>' });
    expect(await withoutHead.text()).toBe(
      '<!doctype html><html><HEAD><meta charset="utf-8"></HEAD><body><div id="root"><p>hi</p></div></body></html>',
    );

    expect(() => renderDocument('<div><div id="root"></div></div>', { html: 'x', headHtml: '<title>t</title>' })).toThrow(/<\/head>/);
  });

  it('replaces paired <!--pbssr-head-->...<!--/pbssr-head--> blocks and single <!--pbssr-head--> markers', async () => {
    const paired = '<html><head><!--pbssr-head--><title>Fallback</title><!--/pbssr-head--></head><body><div id="root"></div></body></html>';
    const pairedRes = renderDocument(paired, { html: '<p>ssr</p>', headHtml: '<title>SSR</title>' });
    expect(await pairedRes.text()).toBe('<html><head><title>SSR</title></head><body><div id="root"><p>ssr</p></div></body></html>');

    const clearedRes = renderDocument(paired, { html: '<p>ssr</p>' });
    expect(await clearedRes.text()).toBe('<html><head></head><body><div id="root"><p>ssr</p></div></body></html>');

    const single = '<html><head><!--pbssr-head--></head><body><div id="root"></div></body></html>';
    expect(await renderDocument(single, { html: '<p>ssr</p>', headHtml: '<title>One</title>' }).text())
      .toBe('<html><head><title>One</title></head><body><div id="root"><p>ssr</p></div></body></html>');

    expect(() => renderDocument('<!--/pbssr-head--><!--pbssr-head--><div id="root"></div>', { html: 'x' })).toThrow(/after opening/);
  });

  it('supports custom paired and single head markers', async () => {
    const compact = '<html><head><!--HEAD--><title>Old</title><!--/HEAD--></head><body><div id="root"></div></body></html>';
    expect(await renderDocument(compact, { html: 'ok', headHtml: '<title>New</title>' }, { headMarker: '<!--HEAD-->' }).text())
      .toBe('<html><head><title>New</title></head><body><div id="root">ok</div></body></html>');

    const spaced = '<html><head><!-- HEAD --><title>Old</title><!-- /HEAD --></head><body><div id="root"></div></body></html>';
    expect(await renderDocument(spaced, { html: 'ok', headHtml: '<title>Spaced</title>' }, { headMarker: '<!-- HEAD -->' }).text())
      .toBe('<html><head><title>Spaced</title></head><body><div id="root">ok</div></body></html>');

    const singleCustom = '<html><head><!--CUSTOM--></head><body><div id="root"></div></body></html>';
    expect(await renderDocument(singleCustom, { html: 'ok', headHtml: '<title>Single</title>' }, { headMarker: '<!--CUSTOM-->' }).text())
      .toBe('<html><head><title>Single</title></head><body><div id="root">ok</div></body></html>');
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
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {});
    try {
      const render = vi.fn(() => 'client');
      expect(await mountDocument({ parse: (text) => JSON.parse(text) ?? undefined, render, hydrate: () => 'hydrated' })).toBe('client');
      expect(render).toHaveBeenCalledOnce();
      if (raw === '') {
        expect(warn).not.toHaveBeenCalled();
      } else {
        expect(warn).toHaveBeenCalledOnce();
        expect(warn.mock.calls[0]?.[0]).toContain('pbssr: invalid or rejected SSR bootstrap data');
      }
    } finally {
      warn.mockRestore();
    }
  });

  it('invokes onBootstrapError on JSON syntax error and undefined parse result without warning', async () => {
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {});
    try {
      document.body.innerHTML = '<div id="root"><p>old</p></div><script id="__PB_SSR_DATA__" type="application/json">{bad</script>';
      const onSyntaxError = vi.fn();
      const render1 = vi.fn(() => 'client1');
      expect(await mountDocument({ onBootstrapError: onSyntaxError, render: render1, hydrate: () => 'hydrated' })).toBe('client1');
      expect(render1).toHaveBeenCalledOnce();
      expect(onSyntaxError).toHaveBeenCalledOnce();
      expect(onSyntaxError.mock.calls[0]?.[0]).toBeInstanceOf(SyntaxError);
      expect(onSyntaxError.mock.calls[0]?.[1]).toBe('{bad');

      document.getElementById('__PB_SSR_DATA__')!.textContent = '{"ok":false}';
      const onRejected = vi.fn();
      const render2 = vi.fn(() => 'client2');
      expect(
        await mountDocument({
          parse: () => undefined,
          onBootstrapError: onRejected,
          render: render2,
          hydrate: () => 'hydrated',
        }),
      ).toBe('client2');
      expect(render2).toHaveBeenCalledOnce();
      expect(onRejected).toHaveBeenCalledOnce();
      expect(onRejected.mock.calls[0]?.[0]).toBeInstanceOf(Error);
      expect(onRejected.mock.calls[0]?.[1]).toBe('{"ok":false}');
      expect(warn).not.toHaveBeenCalled();
    } finally {
      warn.mockRestore();
    }
  });

  it('does not warn in render mode and invokes onBootstrapError before throwing in hydrate mode', async () => {
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {});
    try {
      document.body.innerHTML = '<div id="root"><p>old</p></div><script id="__PB_SSR_DATA__" type="application/json">{bad</script>';
      const onRenderErr = vi.fn();
      expect(await mountDocument({ mode: 'render', onBootstrapError: onRenderErr, render: () => 'rendered', hydrate: () => 'hydrated' })).toBe('rendered');
      expect(onRenderErr).not.toHaveBeenCalled();
      expect(warn).not.toHaveBeenCalled();

      const onHydrateErr = vi.fn();
      await expect(
        mountDocument({ mode: 'hydrate', onBootstrapError: onHydrateErr, render: () => 'rendered', hydrate: () => 'hydrated' }),
      ).rejects.toThrow('explicit hydration');
      expect(onHydrateErr).toHaveBeenCalledOnce();
      expect(onHydrateErr.mock.calls[0]?.[0]).toBeInstanceOf(SyntaxError);
      expect(onHydrateErr.mock.calls[0]?.[1]).toBe('{bad');
      expect(warn).not.toHaveBeenCalled();
    } finally {
      warn.mockRestore();
    }
  });

  it('does not mount or remove server head when state preparation fails', async () => {
    document.head.innerHTML = '<title data-pbssr-head>server</title>';
    document.body.innerHTML = '<div id="root"></div>';
    const render = vi.fn();
    await expect(mountDocument({ parse: JSON.parse, prepare: async () => { throw new Error('loader failed'); }, hydrate: render, render })).rejects.toThrow('loader failed');
    expect(render).not.toHaveBeenCalled();
    expect(document.title).toBe('server');
  });

  it.each([
    '<div id="root"><!--ssr-outlet--></div>',
    '<div id="root">   \n\t  </div>',
  ])('does not hydrate comment-only or whitespace-only roots: %s', async (markup) => {
    document.body.innerHTML = markup;
    const hydrate = vi.fn(() => 'hydrated');
    const render = vi.fn(() => 'client');
    expect(await mountDocument({ hydrate, render })).toBe('client');
    expect(hydrate).not.toHaveBeenCalled();
    expect(render).toHaveBeenCalledOnce();
  });

  it('hydrates when root contains non-whitespace text', async () => {
    document.body.innerHTML = '<div id="root">server text</div>';
    const hydrate = vi.fn(() => 'hydrated');
    const render = vi.fn(() => 'client');
    expect(await mountDocument({ hydrate, render })).toBe('hydrated');
    expect(hydrate).toHaveBeenCalledOnce();
    expect(render).not.toHaveBeenCalled();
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

describe('streaming document rendering', () => {
  it('streams prefix immediately, pipes chunks in order, and appends XSS-safe bootstrap in suffix', async () => {
    const encoder = new TextEncoder();
    const decoder = new TextDecoder();
    let pushSecond!: () => void;
    let closeStream!: () => void;

    const bodyStream = new ReadableStream<Uint8Array>({
      start(controller) {
        controller.enqueue(encoder.encode('<span>chunk1</span>'));
        pushSecond = () => controller.enqueue(encoder.encode('<span>chunk2</span>'));
        closeStream = () => controller.close();
      },
    });

    const response = renderDocumentStream(
      '<html><head><!--pbssr-head--></head><body><div id="root"></div></body></html>',
      {
        stream: bodyStream,
        headHtml: '<title>Streamed</title>',
        bootstrap: { evil: '</script><img src=x onerror=alert(1)>' },
        status: 201,
        headers: { 'x-stream': 'yes' },
      },
    );

    expect(response.status).toBe(201);
    expect(response.headers.get('content-type')).toBe('text/html; charset=utf-8');
    expect(response.headers.get('x-stream')).toBe('yes');

    const reader = response.body!.getReader();
    const first = await reader.read();
    expect(first.done).toBe(false);
    expect(decoder.decode(first.value)).toBe('<html><head><title>Streamed</title></head><body><div id="root">');

    const second = await reader.read();
    expect(decoder.decode(second.value)).toBe('<span>chunk1</span>');

    pushSecond();
    const third = await reader.read();
    expect(decoder.decode(third.value)).toBe('<span>chunk2</span>');

    closeStream();
    const fourth = await reader.read();
    const suffixText = decoder.decode(fourth.value);
    expect(suffixText).toContain('</div>\n<script id="__PB_SSR_DATA__" type="application/json">');
    expect(suffixText).not.toContain('</script><img');
    expect(suffixText).toContain('\\u003c/script\\u003e');
    expect(suffixText.endsWith('</body></html>')).toBe(true);

    const end = await reader.read();
    expect(end.done).toBe(true);
  });

  it('propagates stream cancellation to the underlying page stream reader', async () => {
    const cancelSpy = vi.fn();
    const bodyStream = new ReadableStream<Uint8Array>({
      cancel: cancelSpy,
    });

    const response = renderDocumentStream(
      '<html><head></head><body><div id="root"></div></body></html>',
      { stream: bodyStream },
    );

    await response.body!.cancel('client disconnected');
    expect(cancelSpy).toHaveBeenCalledWith('client disconnected');
  });

  it('supports StreamDocumentPage in createRequestHandler with <!--ssr-outlet-->', async () => {
    const encoder = new TextEncoder();
    const handler = createRequestHandler(() => ({
      stream: new ReadableStream<Uint8Array>({
        start(controller) {
          controller.enqueue(encoder.encode('<p>streamed-outlet</p>'));
          controller.close();
        },
      }),
      headHtml: '<title>Outlet Stream</title>',
      bootstrap: { ok: true },
    }));

    const response = await handler(new Request('https://example.test/'), {
      template: '<html><head></head><body><main id="app"><!--ssr-outlet--></main></body></html>',
    });

    const html = await response.text();
    const parsed = new DOMParser().parseFromString(html, 'text/html');
    expect(parsed.title).toBe('Outlet Stream');
    expect(parsed.getElementById('app')!.innerHTML).toBe('<p>streamed-outlet</p>');
    expect(parsed.getElementById('app')!.querySelector('script')).toBeNull();
    expect(parsed.getElementById('__PB_SSR_DATA__')!.parentElement).toBe(parsed.body);
    expect(JSON.parse(parsed.getElementById('__PB_SSR_DATA__')!.textContent!)).toEqual({ ok: true });
  });
});

describe('extractTemplateAssets', () => {
  it('extracts hashed scripts, stylesheets, and modulepreloads from a Vite production index.html', () => {
    const prodHtml = `<!doctype html>
<html lang="en">
  <head>
    <meta charset="UTF-8" />
    <link rel="icon" href="/favicon.ico" />
    <script type="module" crossorigin src="/assets/index-ABC123.js"></script>
    <link rel="modulepreload" crossorigin href="/assets/vendor-DEF456.js">
    <link href="/assets/index-GHI789.css" rel="stylesheet" crossorigin>
    <!-- <script type="module" src="/assets/commented-out.js"></script> -->
  </head>
  <body>
    <div id="root"></div>
    <script id="__PB_SSR_DATA__" type="application/json">{"ignored":true}</script>
  </body>
</html>`;

    expect(extractTemplateAssets(prodHtml)).toEqual({
      scripts: ['/assets/index-ABC123.js'],
      stylesheets: ['/assets/index-GHI789.css'],
      modulePreloads: ['/assets/vendor-DEF456.js'],
      inlineScripts: [],
    });
  });

  it('extracts dev client scripts and inline module preambles from Vite transformIndexHtml output', () => {
    const devHtml = `<!doctype html>
<html>
  <head>
    <script type="module">import RefreshRuntime from "/@react-refresh"; RefreshRuntime.injectIntoGlobalHook(window);</script>
    <script type="module" src="/@vite/client"></script>
    <link rel='stylesheet' href='/styles.css?v=1&amp;lang=en' />
  </head>
  <body>
    <div id="root"></div>
    <script type="module" src="/src/main.tsx"></script>
    <script type="application/ld+json">{"@type":"WebSite"}</script>
  </body>
</html>`;

    expect(extractTemplateAssets(devHtml)).toEqual({
      scripts: ['/@vite/client', '/src/main.tsx'],
      stylesheets: ['/styles.css?v=1&lang=en'],
      modulePreloads: [],
      inlineScripts: [
        {
          type: 'module',
          content: 'import RefreshRuntime from "/@react-refresh"; RefreshRuntime.injectIntoGlobalHook(window);',
        },
      ],
    });
  });
});
