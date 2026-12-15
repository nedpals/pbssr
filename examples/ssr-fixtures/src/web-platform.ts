import { escapeHtml, renderDocument, renderDocumentStream } from '../../../js/server.js';
import documentValues from '../testdata/document-values.json';

export default {
  async fetch(request: Request, _ctx?: unknown): Promise<Response> {
    const url = new URL(request.url);

    if (url.pathname === '/buffered' || url.pathname === '/streamed') {
      const { rootId, bootstrapId, bootstrap } = documentValues;
      const root = url.searchParams.get('template') === 'outlet'
        ? '<div id="outlet-root"><!--ssr-outlet--></div>'
        : `<div id="${escapeHtml(rootId)}"></div>`;
      const template = '<!doctype html><html lang="en"><head><meta charset="utf-8">' +
        '<!--pbssr-head--><title>Fallback title</title><!--/pbssr-head--></head>' +
        `<body>${root}<footer>End of fixture</footer></body></html>`;
      const page = {
        headHtml: '<title>Document fixture</title>',
        bootstrap,
        headers: { 'content-security-policy': "default-src 'self'" },
      };
      const options = { rootId, bootstrapId };
      const chunks = ['<main><p>First chunk</p>', '<p>Second chunk</p></main>'];
      if (url.pathname === '/buffered') {
        return renderDocument(template, { ...page, html: chunks.join('') }, options);
      }
      const stream = new ReadableStream<Uint8Array>({
        start(controller) {
          const encoder = new TextEncoder();
          for (const chunk of chunks) controller.enqueue(encoder.encode(chunk));
          controller.close();
        },
      });
      return renderDocumentStream(template, { ...page, stream }, options);
    }

    if (url.pathname === '/document-encoding') {
      const { rootId, bootstrapId, bootstrap } = documentValues;
      const template = '<!doctype html><html lang="en"><head><meta charset="utf-8">' +
        '<!--pbssr-head--><title>Fallback title</title><!--/pbssr-head--></head>' +
        `<body><div id="${escapeHtml(rootId)}"></div></body></html>`;
      return renderDocument(template, {
        headHtml: '<title>Document encoding fixture</title>',
        html: '<main>encoded</main>',
        bootstrap,
        headers: { 'content-security-policy': "default-src 'none'" },
      }, { rootId, bootstrapId });
    }

    if (url.pathname === '/binary') {
      const pngBytes = new Uint8Array([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0xff, 0x00]);
      return new Response(pngBytes, {
        status: 200,
        headers: {
          'content-type': 'image/png',
        },
      });
    }

    if (url.pathname === '/stream-transform') {
      const encoder = new TextEncoder();
      const source = new ReadableStream<Uint8Array>({
        start(controller) {
          controller.enqueue(encoder.encode('hello '));
          controller.enqueue(encoder.encode('pbssr '));
          controller.enqueue(encoder.encode('streams'));
          controller.close();
        },
      });

      const decoder = new TextDecoder();
      const transform = new TransformStream<Uint8Array, Uint8Array>({
        transform(chunk, controller) {
          const text = decoder.decode(chunk, { stream: true }).toUpperCase();
          controller.enqueue(encoder.encode(text));
        },
      });

      const transformed = source.pipeThrough(transform);
      return new Response(transformed, {
        status: 200,
        headers: {
          'content-type': 'text/plain; charset=utf-8',
        },
      });
    }

    if (url.pathname === '/checks') {
      const windowUndefined = typeof window === 'undefined';
      const parsedUrl = new URL(request.url);
      const urlInstance = parsedUrl instanceof URL;
      const params = new URLSearchParams('a=1');
      const paramsInstance = params instanceof URLSearchParams && params.get('a') === '1';

      localStorage.clear();
      sessionStorage.clear();
      localStorage.setItem('shared_key', 'local_val');
      sessionStorage.setItem('shared_key', 'session_val');
      const storageIsolated =
        localStorage.getItem('shared_key') === 'local_val' &&
        sessionStorage.getItem('shared_key') === 'session_val';

      // structuredClone with Map, Set, Date, and cycle
      const cyclic: {
        name: string;
        map: Map<string, number>;
        set: Set<string>;
        date: Date;
        self?: unknown;
      } = {
        name: 'root',
        map: new Map([['k', 42]]),
        set: new Set(['x', 'y']),
        date: new Date('2026-01-01T00:00:00.000Z'),
      };
      cyclic.self = cyclic;
      const cloned = structuredClone(cyclic);
      const structuredCloneOk =
        cloned !== cyclic &&
        cloned.self === cloned &&
        cloned.map instanceof Map &&
        cloned.map.get('k') === 42 &&
        cloned.set instanceof Set &&
        cloned.set.has('y') &&
        cloned.date instanceof Date &&
        cloned.date.toISOString() === '2026-01-01T00:00:00.000Z';

      // AbortSignal.any
      const c1 = new AbortController();
      const c2 = new AbortController();
      const combined = AbortSignal.any([c1.signal, c2.signal]);
      const beforeAbort = combined.aborted === false;
      c2.abort('cancelled-by-c2');
      const afterAbort = combined.aborted === true && combined.reason === 'cancelled-by-c2';
      const abortSignalAnyOk = beforeAbort && afterAbort;

      // TextEncoder / TextDecoder roundtrip
      const sample = 'Hello 世界 🚀';
      const encoded = new TextEncoder().encode(sample);
      const decoded = new TextDecoder().decode(encoded);
      const textCodecOk = decoded === sample;

      const ok =
        windowUndefined &&
        urlInstance &&
        paramsInstance &&
        storageIsolated &&
        structuredCloneOk &&
        abortSignalAnyOk &&
        textCodecOk;

      return Response.json({
        ok,
        windowUndefined,
        urlInstance,
        paramsInstance,
        storageIsolated,
        structuredCloneOk,
        abortSignalAnyOk,
        textCodecOk,
      });
    }

    return new Response('Not Found', { status: 404 });
  },
};
