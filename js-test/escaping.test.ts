import { describe, expect, it } from 'vitest';
import {
  escapeHtml,
  escapeRawBootstrapJson,
  serializeBootstrap,
} from '../js/server.js';

function referenceEscapeHtml(value: string): string {
  return value.replace(/[&<>"']/g, (character) => ({
    '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;',
  })[character]!);
}

function referenceEscapeBootstrapJson(rawJson: string): string {
  return rawJson.replace(/[<>&\u2028\u2029]/g, (character) =>
    '\\u' + character.charCodeAt(0).toString(16).padStart(4, '0'));
}

function seededStrings(count: number): string[] {
  const alphabet = [
    '</script>', '<!--', '-->', '&', '<', '>', '"', "'", '\\', '\r', '\n',
    '\u2028', '\u2029', '$&', 'plain ascii', 'café', '😀', '{', '}', ':',
  ];
  let seed = 0x5f3759df;
  const nextInt = (max: number) => {
    seed = (Math.imul(seed, 1664525) + 1013904223) >>> 0;
    return (seed >>> 16) % max;
  };
  const strings: string[] = ['', 'plain ascii text', 'a\u2028b\u2029c', '<', '>', '&', '"', "'", '<>&"\'', 'café 😀 <tag> & done'];
  for (let i = 0; i < count; i++) {
    let out = '';
    const tokens = 1 + nextInt(10);
    for (let j = 0; j < tokens; j++) out += alphabet[nextInt(alphabet.length)];
    strings.push(out);
  }
  return strings;
}

describe('escapeHtml fast path', () => {
  it('returns clean ASCII, Unicode, and empty strings unchanged', () => {
    for (const value of ['', 'plain ascii text', 'café', '😀 emoji', 'a\u2028b\u2029c', '${not escaped}']) {
      expect(escapeHtml(value)).toBe(value);
    }
  });

  it('escapes all five HTML special characters with exact entities', () => {
    expect(escapeHtml('&')).toBe('&amp;');
    expect(escapeHtml('<')).toBe('&lt;');
    expect(escapeHtml('>')).toBe('&gt;');
    expect(escapeHtml('"')).toBe('&quot;');
    expect(escapeHtml("'")).toBe('&#39;');
    expect(escapeHtml('<>&"\'')).toBe('&lt;&gt;&amp;&quot;&#39;');
  });

  it('handles special characters at every boundary and in XSS payloads', () => {
    expect(escapeHtml('&<script>alert("x")</script>')).toBe(
      '&amp;&lt;script&gt;alert(&quot;x&quot;)&lt;/script&gt;',
    );
    expect(escapeHtml('prefix<')).toBe('prefix&lt;');
    expect(escapeHtml('>suffix')).toBe('&gt;suffix');
    expect(escapeHtml('"/>')).toBe('&quot;/&gt;');
    expect(escapeHtml('<img src=x onerror=alert(1)>')).toBe(
      '&lt;img src=x onerror=alert(1)&gt;',
    );
  });

  it('matches the reference regex replacement for seeded strings', () => {
    for (const value of seededStrings(256)) {
      expect(escapeHtml(value)).toBe(referenceEscapeHtml(value));
    }
  });
});

describe('escapeRawBootstrapJson fast path', () => {
  it('returns clean ASCII unchanged', () => {
    for (const raw of ['', '{"ok":true}', '{"text":"plain ascii","n":123}', '[]']) {
      expect(escapeRawBootstrapJson(raw)).toBe(raw);
    }
  });

  it('escapes script-closing, comment, ampersand, and line separators exactly', () => {
    expect(escapeRawBootstrapJson('<')).toBe('\\u003c');
    expect(escapeRawBootstrapJson('>')).toBe('\\u003e');
    expect(escapeRawBootstrapJson('&')).toBe('\\u0026');
    expect(escapeRawBootstrapJson('\u2028')).toBe('\\u2028');
    expect(escapeRawBootstrapJson('\u2029')).toBe('\\u2029');
    expect(escapeRawBootstrapJson('<>&\u2028\u2029')).toBe(
      '\\u003c\\u003e\\u0026\\u2028\\u2029',
    );
  });

  it('neutralizes XSS payloads and preserves JSON round-tripping', () => {
    const raw = JSON.stringify({
      closing: '</script><img src=x onerror=alert(1)>',
      comment: '<!-- -->',
      amp: 'a&b',
      separators: 'line\u2028para\u2029end',
      unicode: 'café 😀',
    });
    const escaped = escapeRawBootstrapJson(raw);
    expect(escaped).not.toMatch(/[<>&\u2028\u2029]/u);
    expect(escaped).toContain('\\u003c/script\\u003e');
    expect(escaped).toContain('\\u003c!-- --\\u003e');
    expect(JSON.parse(escaped)).toEqual(JSON.parse(raw));
  });

  it('handles markers at string boundaries and matches the reference for seeded strings', () => {
    expect(escapeRawBootstrapJson('<abc')).toBe('\\u003cabc');
    expect(escapeRawBootstrapJson('abc>')).toBe('abc\\u003e');
    expect(escapeRawBootstrapJson('a&<b>c\u2028d\u2029e')).toBe(
      'a\\u0026\\u003cb\\u003ec\\u2028d\\u2029e',
    );
    for (const raw of seededStrings(256)) {
      expect(escapeRawBootstrapJson(raw)).toBe(referenceEscapeBootstrapJson(raw));
    }
  });

  it('rejects non-string input with a TypeError', () => {
    for (const value of [undefined, null, 0, 42, true, {}, [], Symbol('raw'), () => '{}']) {
      expect(() => escapeRawBootstrapJson(value as never)).toThrow(TypeError);
    }
  });
});

describe('serializeBootstrap fast path', () => {
  it('shares escapeRawBootstrapJson output and preserves JSON semantics', () => {
    const cases = [
      { ok: true },
      { text: 'plain ascii', count: 3 },
      { evil: '</script><!-- --> & \u2028 \u2029', unicode: 'café 😀' },
      ['<', '>', '&', '\u2028', '\u2029'],
      null,
    ];
    for (const value of cases) {
      const serialized = serializeBootstrap(value);
      expect(serialized).toBe(escapeRawBootstrapJson(JSON.stringify(value)));
      if (value !== null) expect(serialized).not.toMatch(/[<>&\u2028\u2029]/u);
      expect(JSON.parse(serialized)).toEqual(value);
    }
  });

  it('rejects non-JSON-serializable values with a TypeError', () => {
    for (const value of [undefined, () => {}, Symbol('x')]) {
      expect(() => serializeBootstrap(value)).toThrow(TypeError);
    }
  });
});
