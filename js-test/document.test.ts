// @vitest-environment jsdom
import { afterEach, describe, expect, it, vi } from 'vitest';
import {
  createBootstrapScript,
  createHtmlResponse,
  createRequestHandler,
  extractHoistedHeadTags,
  extractTemplateAssets,
  renderDocument,
  renderDocumentMode,
  renderDocumentStream,
  renderHeadOnlyDocument,
  renderShellDocument,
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
      headAssets: [
        { rel: 'modulepreload', href: '/assets/vendor-DEF456.js', attributes: { crossorigin: '' } },
        { rel: 'stylesheet', href: '/assets/index-GHI789.css', attributes: { crossorigin: '' } },
      ],
      bodyAssets: [
        { src: '/assets/index-ABC123.js', type: 'module', attributes: { crossorigin: '' } },
      ],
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
      headAssets: [
        { rel: 'stylesheet', href: '/styles.css?v=1&lang=en' },
      ],
      bodyAssets: [
        {
          type: 'module',
          content: 'import RefreshRuntime from "/@react-refresh"; RefreshRuntime.injectIntoGlobalHook(window);',
        },
        { src: '/@vite/client', type: 'module' },
        { src: '/src/main.tsx', type: 'module' },
      ],
    });
  });

  it('preserves interleaved order and safe attributes while stripping unsafe attributes and URLs', () => {
    const template = `<!doctype html>
<html>
  <head>
    <link rel="stylesheet" href="/a.css" media="screen" integrity="sha384-aaa" crossorigin="anonymous" onload="alert(1)" />
    <link rel="modulepreload" href="/chunk.js" fetchpriority="high" referrerpolicy="no-referrer" onerror="evil()" />
    <link rel="stylesheet" href="/b.css" />
    <link rel="stylesheet" href="javascript:alert(1)" />
    <link rel="modulepreload" href="  JaVaScRiPt:alert(2)" />
    <script defer src="/legacy.js" integrity="sha384-bbb" nomodule onclick="hack()"></script>
    <script type="module" nonce="tmpl-nonce">window.__DEV__ = true;</script>
    <script src="vbscript:msgbox(1)"></script>
  </head>
  <body>
    <div id="root"></div>
    <script type="module" src="/entry.js" async></script>
  </body>
</html>`;

    const assets = extractTemplateAssets(template);
    expect(assets.headAssets).toEqual([
      {
        rel: 'stylesheet',
        href: '/a.css',
        attributes: { media: 'screen', integrity: 'sha384-aaa', crossorigin: 'anonymous' },
      },
      {
        rel: 'modulepreload',
        href: '/chunk.js',
        attributes: { fetchpriority: 'high', referrerpolicy: 'no-referrer' },
      },
      { rel: 'stylesheet', href: '/b.css' },
    ]);
    expect(assets.bodyAssets).toEqual([
      {
        src: '/legacy.js',
        attributes: { defer: '', integrity: 'sha384-bbb', nomodule: '' },
      },
      {
        type: 'module',
        content: 'window.__DEV__ = true;',
        attributes: { nonce: 'tmpl-nonce' },
      },
      {
        src: '/entry.js',
        type: 'module',
        attributes: { async: '' },
      },
    ]);
  });
});

describe('createBootstrapScript and createHtmlResponse', () => {
  it('builds XSS-safe bootstrap scripts with escaped id and optional nonce', () => {
    const tag = createBootstrapScript(
      { bad: '</script><img src=x onerror=alert(1)>' },
      { id: 'data"onmouseover="x\r', nonce: 'n"1><script>' },
    );
    expect(tag).toContain('id="data&quot;onmouseover=&quot;x&#13;"');
    expect(tag).toContain('nonce="n&quot;1&gt;&lt;script&gt;"');
    expect(tag).not.toContain('</script><img');
    expect(tag).toContain('\\u003c/script\\u003e');

    const shorthand = createBootstrapScript({ ok: true }, '__CUSTOM__');
    expect(shorthand).toBe('<script id="__CUSTOM__" type="application/json">{"ok":true}</script>');
  });

  it('round-trips 256 seeded bootstrap payloads and attributes', () => {
    const alphabet = [
      '</script>',
      '</ScRiPt>',
      '<script>',
      '<!--',
      '-->',
      ']]>',
      '\u2028',
      '\u2029',
      '"',
      "'",
      '&',
      '<',
      '>',
      '\\',
      '\r',
      '\n',
      '$&',
      '<!--pbssr-head-->',
      'x=1',
      'café 😀',
    ];
    let seed = 0x5f3759df;
    const nextInt = (max: number) => {
      seed = (Math.imul(seed, 1664525) + 1013904223) >>> 0;
      return (seed >>> 16) % max;
    };
    const makeString = (tokens: number) => {
      let out = '';
      for (let i = 0; i < tokens; i++) out += alphabet[nextInt(alphabet.length)];
      return out;
    };

    for (let i = 0; i < 256; i++) {
      const payload = {
        text: makeString(1 + nextInt(8)),
        nested: [makeString(1 + nextInt(5)), { key: makeString(1 + nextInt(4)) }],
        n: i,
      };
      const id = `boot-${i}-${makeString(1 + nextInt(3))}`;
      const nonce = i % 2 === 0 ? `nonce-${makeString(1 + nextInt(3))}` : undefined;
      const scriptTag = createBootstrapScript(payload, nonce ? { id, nonce } : { id });

      const doc = new DOMParser().parseFromString(`<!doctype html><html><body>${scriptTag}</body></html>`, 'text/html');
      expect(doc.body.children.length).toBe(1);
      const el = doc.body.children[0]!;
      expect(el.tagName).toBe('SCRIPT');
      expect(el.getAttribute('type')).toBe('application/json');
      expect(el.getAttribute('id')).toBe(id);
      expect(el.getAttribute('nonce')).toBe(nonce ?? null);
      const json = el.textContent!;
      expect(json).not.toMatch(/[<>&\u2028\u2029]/u);
      expect(JSON.parse(json)).toEqual(payload);
    }
  });

  it('wraps complete HTML documents with doctype and default content-type while preserving status/headers', async () => {
    const res = createHtmlResponse('<html lang="en"><head><title>App</title></head><body></body></html>', {
      status: 404,
      headers: { 'x-mode': 'head-only' },
    });
    expect(res.status).toBe(404);
    expect(res.headers.get('content-type')).toBe('text/html; charset=utf-8');
    expect(res.headers.get('x-mode')).toBe('head-only');
    expect(await res.text()).toBe('<!doctype html><html lang="en"><head><title>App</title></head><body></body></html>');

    const alreadyDoctype = createHtmlResponse('<!DOCTYPE html><html></html>', {
      headers: { 'content-type': 'text/html; charset=iso-8859-1' },
    });
    expect(alreadyDoctype.headers.get('content-type')).toBe('text/html; charset=iso-8859-1');
    expect(await alreadyDoctype.text()).toBe('<!DOCTYPE html><html></html>');

    const noDoctype = createHtmlResponse('<html></html>', { doctype: false });
    expect(await noDoctype.text()).toBe('<html></html>');
  });
});

describe('render modes (full, head-only, shell)', () => {
  const baseTemplate = `<!doctype html>
<html lang="en">
  <head>
    <meta charset="utf-8" />
    <!--pbssr-head--><title>Brand Fallback</title><meta name="robots" content="noindex"><!--/pbssr-head-->
    <link rel="stylesheet" href="/assets/app.css" crossorigin />
  </head>
  <body>
    <div id="root"><!--ssr-outlet--></div>
    <script type="module" src="/assets/app.js" crossorigin></script>
  </body>
</html>`;

  it('renders full mode with body markup, route head, and serialized bootstrap', async () => {
    const res = renderDocumentMode(baseTemplate, {
      mode: 'full',
      html: '<main>Full page</main>',
      headHtml: '<title>Article $&amp;</title>',
      bootstrap: { secretSafe: 'public-only', xss: '</script>' },
      status: 200,
      headers: { 'x-render-mode': 'full' },
    });
    expect(res.status).toBe(200);
    expect(res.headers.get('content-type')).toBe('text/html; charset=utf-8');
    expect(res.headers.get('x-render-mode')).toBe('full');
    const html = await res.text();
    expect(html).toContain('<title>Article $&amp;</title>');
    expect(html).not.toContain('Brand Fallback');
    expect(html).toContain('<div id="root"><main>Full page</main></div>');
    expect(html).toContain('id="__PB_SSR_DATA__"');
    expect(html).toContain('\\u003c/script\\u003e');
  });

  it('renders head-only mode with SEO metadata, empty root, and never emits body or bootstrap payloads', async () => {
    const res = renderHeadOnlyDocument(
      baseTemplate,
      {
        headHtml: '<title>Invite Link $&</title><meta property="og:title" content="Join">',
        status: 200,
        headers: { 'x-robots-tag': 'noindex, nofollow', 'cache-control': 'private, no-store' },
        // Simulate an untyped caller attempting to pass body/private bootstrap.
        ...({ html: '<main>PRIVATE_BODY</main>', bootstrap: { token: 'TOP_SECRET_TOKEN' } } as object),
      },
    );
    expect(res.status).toBe(200);
    expect(res.headers.get('content-type')).toBe('text/html; charset=utf-8');
    expect(res.headers.get('x-robots-tag')).toBe('noindex, nofollow');
    expect(res.headers.get('cache-control')).toBe('private, no-store');
    const html = await res.text();
    expect(html).toContain('<title>Invite Link $&</title><meta property="og:title" content="Join">');
    expect(html).not.toContain('Brand Fallback');
    expect(html).toContain('<div id="root"></div>');
    expect(html).toContain('<link rel="stylesheet" href="/assets/app.css" crossorigin />');
    expect(html).toContain('<script type="module" src="/assets/app.js" crossorigin></script>');
    expect(html).not.toContain('PRIVATE_BODY');
    expect(html).not.toContain('TOP_SECRET_TOKEN');
    expect(html).not.toContain('__PB_SSR_DATA__');
  });

  it('renders shell mode preserving fallback branding, assets, status, and headers without bootstrap', async () => {
    const res = renderShellDocument(baseTemplate, {
      status: 200,
      headers: { 'cache-control': 'no-store', 'x-shell': 'offline' },
      ...({ html: '<p>SHOULD_NOT_APPEAR</p>', bootstrap: { private: true } } as object),
    });
    expect(res.status).toBe(200);
    expect(res.headers.get('cache-control')).toBe('no-store');
    expect(res.headers.get('x-shell')).toBe('offline');
    const html = await res.text();
    expect(html).toContain('<title>Brand Fallback</title>');
    expect(html).toContain('<div id="root"></div>');
    expect(html).not.toContain('<!--ssr-outlet-->');
    expect(html).toContain('/assets/app.css');
    expect(html).toContain('/assets/app.js');
    expect(html).not.toContain('SHOULD_NOT_APPEAR');
    expect(html).not.toContain('__PB_SSR_DATA__');
  });

  it('dispatches head-only and shell through renderDocumentMode and rejects invalid modes', async () => {
    const headOnlyRes = renderDocumentMode(baseTemplate, {
      mode: 'head-only',
      headHtml: '<title>Head Only</title>',
      status: 404,
      headers: { 'x-mode': 'head' },
    });
    expect(headOnlyRes.status).toBe(404);
    expect(headOnlyRes.headers.get('x-mode')).toBe('head');
    const headOnlyHtml = await headOnlyRes.text();
    expect(headOnlyHtml).toContain('<title>Head Only</title>');
    expect(headOnlyHtml).toContain('<div id="root"></div>');
    expect(headOnlyHtml).not.toContain('__PB_SSR_DATA__');

    const shellRes = renderDocumentMode(baseTemplate, {
      mode: 'shell',
      status: 503,
      headers: { 'retry-after': '10' },
    });
    expect(shellRes.status).toBe(503);
    expect(shellRes.headers.get('retry-after')).toBe('10');
    const shellHtml = await shellRes.text();
    expect(shellHtml).toContain('<title>Brand Fallback</title>');
    expect(shellHtml).toContain('<div id="root"></div>');

    expect(() => renderDocumentMode(baseTemplate, { mode: 'invalid' as never })).toThrow(/unsupported render mode/);
    expect(() => renderShellDocument('')).toThrow(/non-empty string/);
  });
});
