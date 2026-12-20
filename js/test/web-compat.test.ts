// @vitest-environment node
import { createRequire } from 'node:module';
import { describe, expect, it } from 'vitest';

const nodeRequire = createRequire(import.meta.url);
const contract = nodeRequire('../../testdata/webcompat-contract.cjs') as {
  runRuntime: () => Promise<Record<string, any>>;
  runFetch: () => Promise<Record<string, any>>;
};

function lcg(seed: number) {
  let state = seed >>> 0;
  return (max: number) => {
    state = (Math.imul(state, 1664525) + 1013904223) >>> 0;
    return (state >>> 16) % max;
  };
}

describe('Node Web API compatibility properties', () => {
  it('executes the shared Web compatibility contract deterministically', async () => {
    const runtimeA = await contract.runRuntime();
    const runtimeB = await contract.runRuntime();
    const fetchA = await contract.runFetch();
    const fetchB = await contract.runFetch();
    expect(runtimeA).toEqual(runtimeB);
    expect(fetchA).toEqual(fetchB);

    expect(runtimeA.url).toHaveLength(13);
    expect(runtimeA.properties.url).toHaveLength(64);
    expect(runtimeA.properties.searchParams).toHaveLength(64);
    expect(fetchA.properties.headers).toHaveLength(64);
  });

  it('round-trips 256 seeded URLs and URLSearchParams through Node WHATWG URL', async () => {
    const runtime = await contract.runRuntime();
    for (const item of runtime.properties.url) {
      const parsed = new URL(item.href);
      expect(parsed.href).toBe(item.href);
      expect(parsed.origin).toBe(item.origin);
      expect(new URL(parsed.pathname + parsed.search + parsed.hash, parsed.origin).href).toBe(item.href);
      expect(() => new URL(item.relative)).not.toThrow();
    }

    const next = lcg(0x51f15e);
    const schemes = ['http', 'https'];
    const hosts = ['example.test', 'sub.example.test', '127.0.0.1', '[2001:db8::1]'];
    const names = ['a', 'b', 'sp ace', 'é', 'k&'];
    const values = ['alpha', 'two words', 'x+y', 'é', '😀', '&=', '100%', ''];

    for (let i = 0; i < 256; i++) {
      const scheme = schemes[next(schemes.length)]!;
      const host = hosts[next(hosts.length)]!;
      const pairs = Array.from({ length: 1 + next(4) }, () => [
        names[next(names.length)]!,
        values[next(values.length)]!,
      ]);
      const params = new URLSearchParams(pairs);
      params.append('a', values[next(values.length)]!);
      params.delete('b');
      params.sort();

      const url = new URL(`${scheme}://${host}/p/${i}?${params.toString()}#h${i}`);
      expect(url.href).toBe(new URL(url.href).href);
      expect(url.origin).toBe(`${scheme}://${host}`);
      expect(Array.from(new URLSearchParams(url.search).entries())).toEqual(Array.from(params.entries()));
      expect(Array.from(new URLSearchParams(params.toString()).entries())).toEqual(Array.from(params.entries()));
      expect(params.size).toBe(Array.from(params.entries()).length);
    }

    for (const item of runtime.properties.searchParams) {
      expect(Array.from(new URLSearchParams(item.string).entries())).toEqual(item.roundtrip);
      expect(item.entries).toEqual(item.roundtrip);
      expect(item.size).toBe(item.roundtrip.length);
    }
  });

  it('matches a normalized model for 128 seeded Headers operation sequences', async () => {
    const fetchRes = await contract.runFetch();
    type HeaderModel = { single: Map<string, string>; cookies: string[] };
    const normalizeValue = (raw: unknown) => String(raw).replace(/^[ \t\r\n]+|[ \t\r\n]+$/g, '');
    const applyOperation = (model: HeaderModel, op: { op: string; name: unknown; value?: unknown }) => {
      const key = String(op.name).toLowerCase();
      if (op.op === 'delete') {
        model.single.delete(key);
        if (key === 'set-cookie') model.cookies = [];
        return;
      }
      const value = normalizeValue(op.value);
      if (key === 'set-cookie') {
        if (op.op === 'set') model.cookies = [value];
        else model.cookies.push(value);
        return;
      }
      if (op.op === 'set' || !model.single.has(key)) {
        model.single.set(key, value);
      } else {
        model.single.set(key, model.single.get(key) + ', ' + value);
      }
    };
    const modelEntries = (model: HeaderModel) => {
      const entries: [string, string][] = Array.from(model.single.entries());
      for (const cookie of model.cookies) entries.push(['set-cookie', cookie]);
      return entries.sort(([a], [b]) => (a < b ? -1 : a > b ? 1 : 0));
    };

    for (const item of fetchRes.properties.headers) {
      const model: HeaderModel = { single: new Map(), cookies: [] };
      for (const op of item.operations) applyOperation(model, op);
      expect(item.entries).toEqual(modelEntries(model));
    }

    const next = lcg(0x0ddba11);
    const headerNames = ['X-One', 'x-two', 'Content-Type', 'x-Extra'];
    const headerValues = ['one', ' two ', 'three', '', 'a=b', 'Value,List'];
    for (let i = 0; i < 128; i++) {
      const headers = new Headers();
      const model: HeaderModel = { single: new Map(), cookies: [] };
      for (let step = 0; step < 8; step++) {
        const op = ['append', 'set', 'delete'][next(3)]!;
        const name = headerNames[next(headerNames.length)]!;
        const raw = headerValues[next(headerValues.length)]!;
        if (op === 'delete') headers.delete(name);
        else headers[op](name, raw);
        applyOperation(model, { op, name, value: raw });
      }
      const expected = modelEntries(model);
      expect(Array.from(headers.entries())).toEqual(expected);
      for (const [name, value] of expected) {
        expect(headers.get(name.toUpperCase())).toBe(value);
        expect(headers.has(name)).toBe(true);
      }
    }
  });

  it('keeps seeded Request and Response clone bodies and headers equivalent in Node', async () => {
    const next = lcg(0xfeedface);
    const alphabet = ['a', 'Z', '0', ' ', 'é', '😀', '=', '&', '\n', '"', '</script>'];
    for (let i = 0; i < 128; i++) {
      let body = '';
      for (let n = 0; n < 1 + next(12); n++) body += alphabet[next(alphabet.length)]!;
      const req = new Request(`https://example.test/p/${i}`, { method: 'POST', body });
      const reqClone = req.clone();
      expect(await req.text()).toBe(body);
      expect(await reqClone.text()).toBe(body);
      expect(req.bodyUsed).toBe(true);
      expect(reqClone.bodyUsed).toBe(true);

      let status = 200 + next(100);
      if (status === 204 || status === 205) status = 206;
      const res = new Response(body, { status, headers: { 'x-index': String(i) } });
      const resClone = res.clone();
      expect(res.status).toBe(status);
      expect(res.headers.get('x-index')).toBe(String(i));
      expect(res.headers.get('content-type')).toBe('text/plain;charset=UTF-8');
      expect(await res.text()).toBe(body);
      expect(await resClone.text()).toBe(body);
      expect(res.bodyUsed).toBe(true);
    }
  });
});
