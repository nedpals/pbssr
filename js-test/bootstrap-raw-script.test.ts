// @vitest-environment jsdom
import { describe, expect, it } from 'vitest';
import {
  createRawBootstrapScript,
  renderDocument,
  renderDocumentStream,
} from '../js/server.js';

const template = '<!doctype html><html><body><div id="root"></div></body></html>';

function parseScript(html: string): HTMLScriptElement {
  const doc = new DOMParser().parseFromString(html, 'text/html');
  const scripts = doc.querySelectorAll('script');
  expect(scripts.length).toBe(1);
  return scripts[0] as HTMLScriptElement;
}

describe('createRawBootstrapScript', () => {
  it('embeds raw JSON with escaped script content, id, and nonce', () => {
    const raw = JSON.stringify({
      closing: '</script><img src=x onerror=alert(1)>',
      separators: 'line\u2028para\u2029end',
    });
    const tag = createRawBootstrapScript(raw, {
      id: 'data"onmouseover="x\r',
      nonce: 'n"1><script>',
    });
    expect(tag).toContain('id="data&quot;onmouseover=&quot;x&#13;"');
    expect(tag).toContain('nonce="n&quot;1&gt;&lt;script&gt;"');
    expect(tag).not.toContain('</script><img');

    const script = parseScript(tag);
    expect(script.getAttribute('id')).toBe('data"onmouseover="x\r');
    expect(script.getAttribute('nonce')).toBe('n"1><script>');
    expect(JSON.parse(script.textContent!)).toEqual(JSON.parse(raw));
  });

  it('preserves eligible raw JSON spelling without reserializing', () => {
    expect(createRawBootstrapScript('{"ok": true}')).toBe(
      '<script id="__PB_SSR_DATA__" type="application/json">{"ok": true}</script>',
    );
  });

  it('rejects non-string raw JSON', () => {
    expect(() => createRawBootstrapScript(42 as never)).toThrow(TypeError);
  });
});

describe('rawBootstrap document pages', () => {
  it('renders raw bootstrap through renderDocument with shared attribute escaping', async () => {
    const res = renderDocument(template, {
      html: '<main>raw</main>',
      rawBootstrap: '{"ok": true}',
      nonce: 'n"1><x>',
    });
    const script = parseScript(await res.text());
    expect(script.getAttribute('id')).toBe('__PB_SSR_DATA__');
    expect(script.getAttribute('nonce')).toBe('n"1><x>');
    expect(script.textContent).toBe('{"ok": true}');
  });

  it('rejects pages with both bootstrap and rawBootstrap', () => {
    expect(() => renderDocument(template, {
      html: '<main>both</main>',
      bootstrap: { ok: true },
      rawBootstrap: '{"ok":true}',
    })).toThrow(/both bootstrap and rawBootstrap/);
  });

  it('appends raw bootstrap in renderDocumentStream', async () => {
    const stream = new ReadableStream<Uint8Array>({
      start(controller) {
        controller.enqueue(new TextEncoder().encode('<main>streamed</main>'));
        controller.close();
      },
    });
    const res = renderDocumentStream(template, {
      stream,
      rawBootstrap: '{"ok": true}',
    });
    const html = await res.text();
    expect(html).toContain('<main>streamed</main>');
    const script = parseScript(html);
    expect(script.textContent).toBe('{"ok": true}');
  });
});
