// @vitest-environment jsdom
import { describe, expect, it } from 'vitest';
import { mountDocument } from '../js/client.js';
import {
  createBootstrapScript,
  escapeHtml,
  escapeRawBootstrapJson,
  renderDocument,
  serializeBootstrap,
} from '../js/server.js';

// Independent UTF-16 code-unit references. These deliberately avoid regexes
// and the helpers' lookup maps so lone surrogates, astral pairs, and escape
// boundaries are checked against the exact ECMAScript string value.

function unitsOf(value: string): number[] {
  const units = new Array<number>(value.length);
  for (let i = 0; i < value.length; i++) units[i] = value.charCodeAt(i);
  return units;
}

function stringFromUnits(units: number[]): string {
  let out = '';
  for (const unit of units) out += String.fromCharCode(unit);
  return out;
}

function referenceEscapeHtml(value: string): string {
  let out = '';
  for (let i = 0; i < value.length; i++) {
    switch (value.charCodeAt(i)) {
      case 0x26:
        out += '&amp;';
        break;
      case 0x3c:
        out += '&lt;';
        break;
      case 0x3e:
        out += '&gt;';
        break;
      case 0x22:
        out += '&quot;';
        break;
      case 0x27:
        out += '&#39;';
        break;
      default:
        out += String.fromCharCode(value.charCodeAt(i));
    }
  }
  return out;
}

function referenceEscapeBootstrapJson(value: string): string {
  let out = '';
  for (let i = 0; i < value.length; i++) {
    switch (value.charCodeAt(i)) {
      case 0x3c:
        out += '\\u003c';
        break;
      case 0x3e:
        out += '\\u003e';
        break;
      case 0x26:
        out += '\\u0026';
        break;
      case 0x2028:
        out += '\\u2028';
        break;
      case 0x2029:
        out += '\\u2029';
        break;
      default:
        out += String.fromCharCode(value.charCodeAt(i));
    }
  }
  return out;
}

function seededCodeUnitStrings(count: number): string[] {
  const tokens: number[][] = [
    [0x26],
    [0x3c],
    [0x3e],
    [0x22],
    [0x27],
    [0x3c, 0x2f, 0x73, 0x63, 0x72, 0x69, 0x70, 0x74, 0x3e],
    [0x3c, 0x21, 0x2d, 0x2d],
    [0x2d, 0x2d, 0x3e],
    [0x24, 0x26],
    [0x24, 0x27],
    [0x24, 0x60],
    [0x5c],
    [0x0d],
    [0x0a],
    [0x00],
    [0x2028],
    [0x2029],
    [0xd800],
    [0xdc00],
    [0xd83d, 0xde00],
    [0x1f525],
    [0x00e9],
    [0x4e2d],
    [0x61, 0x62, 0x63],
  ];
  let seed = 0x9e3779b9;
  const next = (max: number) => {
    seed = (Math.imul(seed, 1103515245) + 12345) >>> 0;
    return (seed >>> 16) % max;
  };
  const strings = [
    '',
    'plain ascii',
    'café 東京 😀 a\u0301',
    '\ud800',
    '\udc00',
    '\ud83d\ude00',
    '\udc00\ud800',
    '\ud800x\udc00',
    '\u2028\u2029',
    '<>&"\'',
    '<script>alert("x")</script>',
    '<!-- -->',
  ];
  for (let i = 0; i < count; i++) {
    const parts: string[] = [];
    const length = next(12);
    for (let j = 0; j < length; j++) {
      parts.push(stringFromUnits(tokens[next(tokens.length)]!));
    }
    strings.push(parts.join(''));
  }
  return strings;
}

describe('escapeHtml Unicode and surrogate differential', () => {
  it('matches an independent UTF-16 reference over adversarial strings', () => {
    for (const value of seededCodeUnitStrings(512)) {
      expect(unitsOf(escapeHtml(value))).toEqual(unitsOf(referenceEscapeHtml(value)));
    }
  });

  it('returns untouched clean strings including astral and lone-surrogate code units', () => {
    const cases = [
      '',
      'plain ascii',
      'café 東京',
      '\ud83d\ude00',
      '\ud800',
      '\udc00',
      '\ud800x\udc00',
      '\u2028\u2029',
      '$` $1',
    ];
    for (const value of cases) {
      const result = escapeHtml(value);
      expect(result).toBe(value);
      expect(unitsOf(result)).toEqual(unitsOf(value));
    }
  });

  it('escapes every marker and boundary entity exactly', () => {
    expect(escapeHtml('\ud83d\ude00<\ud800>&"\'\udc00')).toBe(
      '\ud83d\ude00&lt;\ud800&gt;&amp;&quot;&#39;\udc00',
    );
    expect(unitsOf(escapeHtml('\ud800&'))).toEqual([0xd800, 0x26, 0x61, 0x6d, 0x70, 0x3b]);
  });
});

describe('escapeRawBootstrapJson Unicode and surrogate differential', () => {
  it('matches an independent UTF-16 reference over adversarial strings', () => {
    for (const value of seededCodeUnitStrings(512)) {
      expect(unitsOf(escapeRawBootstrapJson(value))).toEqual(
        unitsOf(referenceEscapeBootstrapJson(value)),
      );
    }
  });

  it('preserves lone surrogate code units while escaping script and separator markers', () => {
    const raw = stringFromUnits([0x22, 0xd800, 0x3c, 0x2f, 0x73, 0x63, 0x72, 0x69, 0x70, 0x74, 0x3e, 0x26, 0x2028, 0xdc00, 0x22]);
    const escaped = escapeRawBootstrapJson(raw);
    expect(unitsOf(escaped)).toEqual(
      unitsOf(stringFromUnits([0x22, 0xd800]) + '\\u003c/script\\u003e\\u0026\\u2028' + stringFromUnits([0xdc00, 0x22])),
    );
    expect(escaped).not.toMatch(/[<>&\u2028\u2029]/u);
  });

  it('rejects non-strings before doing any escaping', () => {
    for (const value of [undefined, null, 0, true, {}, [], () => '']) {
      expect(() => escapeRawBootstrapJson(value as never)).toThrow(TypeError);
    }
  });
});

describe('bootstrap script context with surrogate and XSS inputs', () => {
  it('serializes lone surrogates and reconstructs identical code units', () => {
    const lone = stringFromUnits([0x61, 0xd800, 0x62, 0xdc00, 0x3c, 0x2f, 0x73, 0x63, 0x72, 0x69, 0x70, 0x74, 0x3e]);
    const serialized = serializeBootstrap({ lone, emoji: '😀', separators: '\u2028\u2029', amp: '&' });
    expect(serialized).not.toMatch(/[<>&\u2028\u2029]/u);
    expect(typeof serialized).toBe('string');
    const parsed = JSON.parse(serialized) as { lone: string; emoji: string; separators: string; amp: string };
    expect(unitsOf(parsed.lone)).toEqual(unitsOf(lone));
    expect(parsed.emoji).toBe('😀');
    expect(parsed.separators).toBe('\u2028\u2029');
    expect(parsed.amp).toBe('&');
  });

  it('keeps single script element boundaries while escaping id, nonce, and payload', () => {
    const payload = {
      closing: '</script><img src=x onerror=alert(1)>',
      comment: '<!-- -->',
      separators: 'a\u2028b\u2029c',
      lone: stringFromUnits([0xd800, 0x26, 0x3c, 0xdc00]),
    };
    const html = createBootstrapScript(payload, {
      id: 'id" onload=alert(1)\r',
      nonce: 'n" onerror=alert(2)\r',
    });
    expect(html.match(/<script\b/g)).toHaveLength(1);
    expect(html.match(/<\/script>/g)).toHaveLength(1);
    expect(html).toContain('id="id&quot; onload=alert(1)&#13;"');
    expect(html).toContain('nonce="n&quot; onerror=alert(2)&#13;"');
    const openEnd = html.indexOf('>') + 1;
    const closeStart = html.lastIndexOf('</script>');
    const inner = html.slice(openEnd, closeStart);
    expect(inner).not.toMatch(/[<>&\u2028\u2029]/u);
    expect(JSON.parse(inner)).toEqual(payload);
    expect(unitsOf((JSON.parse(inner) as { lone: string }).lone)).toEqual(unitsOf(payload.lone));
  });

  it('escapes markers at script and replacement-pattern boundaries', () => {
    for (const raw of ['<', '>', '&', '\u2028', '\u2029', "$&'$`", 'a<script>b</script>c']) {
      const json = JSON.stringify({ raw });
      const escaped = escapeRawBootstrapJson(json);
      expect(escaped).not.toMatch(/[<>&\u2028\u2029]/u);
      expect(JSON.parse(escaped)).toEqual({ raw });
    }
  });

  it('keeps document bootstrap placement and code-unit semantics in the real helper', async () => {
    const lone = stringFromUnits([0x3c, 0x2f, 0x73, 0x63, 0x72, 0x69, 0x70, 0x74, 0x3e, 0xd800, 0x26, 0xdc00]);
    const payload = { lone, list: ['</script>', '<!-- -->', 'a\u2028b\u2029c'] };
    const template = '<!doctype html><html><head><meta charset="utf-8"></head><body><div id="root"></div></body></html>';
    const res = renderDocument(
      template,
      {
        html: '<main>&lt;/script&gt;</main>',
        bootstrap: payload,
        nonce: 'n" onerror=alert(1)\r',
      },
      { bootstrapId: 'data" onload=alert(1)' },
    );
    const html = await res.text();
    expect(html.match(/<script\b/g)).toHaveLength(1);
    expect(html.match(/<\/script>/g)).toHaveLength(1);
    expect(html).toContain('id="data&quot; onload=alert(1)"');
    expect(html).toContain('nonce="n&quot; onerror=alert(1)&#13;"');
    const openEnd = html.indexOf('>', html.indexOf('<script')) + 1;
    const closeStart = html.lastIndexOf('</script>');
    const inner = html.slice(openEnd, closeStart);
    expect(inner).not.toMatch(/[<>&\u2028\u2029]/u);
    const parsed = JSON.parse(inner) as { lone: string; list: string[] };
    expect(unitsOf(parsed.lone)).toEqual(unitsOf(lone));
    expect(parsed.list).toEqual(payload.list);
  });

  it('hydrates the rendered document with identical bootstrap code units', async () => {
    const lone = stringFromUnits([
      0x3c, 0x2f, 0x73, 0x63, 0x72, 0x69, 0x70, 0x74, 0x3e, 0xd800, 0x26, 0xdc00,
    ]);
    const payload = { lone, list: ['</script>', 'a\u2028b\u2029c', '😀'] };
    const template =
      '<!doctype html><html><head><meta charset="utf-8"></head><body><div id="root"></div></body></html>';
    const res = renderDocument(template, {
      html: '<main><h1>Ready</h1></main>',
      bootstrap: payload,
    });
    const html = await res.text();
    const parsedDoc = new DOMParser().parseFromString(html, 'text/html');
    expect(parsedDoc.querySelectorAll('script')).toHaveLength(1);
    expect(parsedDoc.querySelector('img')).toBeNull();
    expect(parsedDoc.querySelector('main')?.textContent).toBe('Ready');

    let hydrated = false;
    const state = await mountDocument<typeof payload, typeof payload>({
      document: parsedDoc,
      hydrate: (root, bootstrap) => {
        hydrated = true;
        expect(root.textContent).toContain('Ready');
        return bootstrap!;
      },
      render: () => {
        throw new Error('expected hydration');
      },
    });
    expect(hydrated).toBe(true);
    expect(unitsOf(state.lone)).toEqual(unitsOf(lone));
    expect(state.list).toEqual(payload.list);
  });
});
