import {
  escapeHtml,
  escapeRawBootstrapJson,
  serializeBootstrap,
} from '../../../js/server.ts';

type EscapeKind = 'html' | 'bootstrap';
type EscapeFn = (value: string) => string;

interface Item {
  id: number;
  title: string;
  category: string;
  price: number;
  rating: number;
  stock: number;
  summary: string;
}

interface ItemsPayload {
  generatedAt: string;
  total: number;
  items: Item[];
}

const experimentGlobals = globalThis as unknown as Record<string, unknown>;
const nativeHtml: EscapeFn | undefined =
  typeof experimentGlobals.__PB_EXPERIMENT_NATIVE_ESCAPE_HTML__ === 'function'
    ? (experimentGlobals.__PB_EXPERIMENT_NATIVE_ESCAPE_HTML__ as EscapeFn)
    : undefined;
const nativeBootstrap: EscapeFn | undefined =
  typeof experimentGlobals.__PB_EXPERIMENT_NATIVE_ESCAPE_BOOTSTRAP__ === 'function'
    ? (experimentGlobals.__PB_EXPERIMENT_NATIVE_ESCAPE_BOOTSTRAP__ as EscapeFn)
    : undefined;
const nativeIdentity: EscapeFn | undefined =
  typeof experimentGlobals.__PB_EXPERIMENT_NATIVE_IDENTITY__ === 'function'
    ? (experimentGlobals.__PB_EXPERIMENT_NATIVE_IDENTITY__ as EscapeFn)
    : undefined;

export function escapeHtmlNative(value: string): string {
  if (typeof value !== 'string' || !nativeHtml) return escapeHtml(value);
  return nativeHtml(value);
}

export function escapeRawBootstrapJsonNative(raw: string): string {
  if (typeof raw !== 'string' || !nativeBootstrap) return escapeRawBootstrapJson(raw);
  return nativeBootstrap(raw);
}

export function serializeBootstrapNative(value: unknown): string {
  const json = JSON.stringify(value);
  if (json === undefined) throw new TypeError('pbssr: bootstrap must be JSON-serializable');
  return escapeRawBootstrapJsonNative(json);
}

function parseEscapeKind(kind: string): EscapeKind {
  if (kind === 'html' || kind === 'bootstrap') return kind;
  throw new Error(`unknown escape kind: ${kind}`);
}

function escapeFor(kind: EscapeKind, mode: string): EscapeFn {
  const native = mode === 'native';
  if (kind === 'bootstrap') {
    return native ? escapeRawBootstrapJsonNative : escapeRawBootstrapJson;
  }
  return native ? escapeHtmlNative : escapeHtml;
}

function serializeBootstrapFor(mode: string): (value: unknown) => string {
  return mode === 'native' ? serializeBootstrapNative : serializeBootstrap;
}

function renderMarkup(payload: ItemsPayload, escape: EscapeFn): string {
  const cards = payload.items
    .map(
      (item) =>
        `<li data-item-id="${item.id}"><article><h2>${escape(item.title)}</h2><p>${escape(item.summary)}</p><dl><dt>Category</dt><dd>${escape(item.category)}</dd><dt>Price</dt><dd>$${item.price.toFixed(2)}</dd><dt>Rating</dt><dd>${item.rating.toFixed(1)}</dd><dt>Stock</dt><dd>${item.stock}</dd></dl></article></li>`,
    )
    .join('');
  return `<main data-total="${payload.total}" data-generated-at="${escape(payload.generatedAt)}"><h1>Items (${payload.items.length})</h1><ul>${cards}</ul></main>`;
}

function assembleDocument(
  payload: ItemsPayload,
  markup: string,
  bootstrap: string,
  escape: EscapeFn,
): string {
  return `<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8" />
  <title>${escape(`Items (${payload.items.length})`)}</title>
</head>
<body>
  <div id="root">${markup}</div>
  <script id="__PB_SSR_DATA__" type="application/json">${bootstrap}</script>
</body>
</html>`;
}

function serverTiming(timings: Record<string, number>): string {
  return Object.entries(timings)
    .map(([name, ms]) => `${name};dur=${ms.toFixed(3)}`)
    .join(', ');
}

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

export function escapeCodeUnits(kind: string, units: number[], mode: string): number[] {
  const escape = escapeFor(parseEscapeKind(kind), mode);
  return unitsOf(escape(stringFromUnits(units)));
}

export function serializeBootstrapCodeUnits(units: number[], mode: string): number[] {
  const value = stringFromUnits(units);
  return unitsOf(serializeBootstrapFor(mode)({ value }));
}

export function renderFull(rawText: string, mode: string): {
  html: string;
  markup: string;
  bootstrap: string;
  items: number;
} {
  const payload = JSON.parse(rawText) as ItemsPayload;
  const escape = escapeFor('html', mode);
  const markup = renderMarkup(payload, escape);
  const bootstrap = escapeFor('bootstrap', mode)(rawText);
  const html = assembleDocument(payload, markup, bootstrap, escape);
  return { html, markup, bootstrap, items: payload.items.length };
}

export function renderFullCodeUnits(rawText: string, mode: string): number[] {
  return unitsOf(renderFull(rawText, mode).html);
}

export function measurePipeline(rawText: string, mode: string): Record<string, number> {
  const escape = escapeFor('html', mode);
  const escapeBootstrap = escapeFor('bootstrap', mode);

  const t0 = performance.now();
  const payload = JSON.parse(rawText) as ItemsPayload;
  const tParse = performance.now();
  const markup = renderMarkup(payload, escape);
  const tMarkup = performance.now();
  const bootstrap = escapeBootstrap(rawText);
  const tBootstrap = performance.now();
  const html = assembleDocument(payload, markup, bootstrap, escape);
  const tAssemble = performance.now();

  return {
    items: payload.items.length,
    jsonUnits: rawText.length,
    markupUnits: markup.length,
    bootstrapUnits: bootstrap.length,
    htmlUnits: html.length,
    parseMs: tParse - t0,
    markupMs: tMarkup - tParse,
    bootstrapMs: tBootstrap - tMarkup,
    assembleMs: tAssemble - tBootstrap,
    totalMs: tAssemble - t0,
  };
}

export function measureEscapeStages(rawText: string, mode: string): Record<string, number> {
  const escape = escapeFor('html', mode);
  const escapeBootstrap = escapeFor('bootstrap', mode);
  const serialize = serializeBootstrapFor(mode);

  const t0 = performance.now();
  const payload = JSON.parse(rawText) as ItemsPayload;
  const tParse = performance.now();

  let units = 0;
  const calls = payload.items.length * 3 + 1;
  for (const item of payload.items) {
    units += escape(item.title).length;
    units += escape(item.summary).length;
    units += escape(item.category).length;
  }
  units += escape(payload.generatedAt).length;
  const tEscapeFields = performance.now();

  const rawEscaped = escapeBootstrap(rawText);
  const tBootstrapRaw = performance.now();

  const serialized = serialize(payload);
  const tStringifyBootstrap = performance.now();

  return {
    calls,
    escapeUnits: units,
    bootstrapUnits: rawEscaped.length,
    serializedUnits: serialized.length,
    parseMs: tParse - t0,
    escapeFieldsMs: tEscapeFields - tParse,
    bootstrapRawMs: tBootstrapRaw - tEscapeFields,
    stringifyBootstrapMs: tStringifyBootstrap - tBootstrapRaw,
    totalMs: tStringifyBootstrap - t0,
  };
}

export function measureIdentityMarkup(rawText: string): Record<string, number> {
  const t0 = performance.now();
  const payload = JSON.parse(rawText) as ItemsPayload;
  const tParse = performance.now();
  const markup = renderMarkup(payload, (value) => value);
  const tMarkup = performance.now();
  return {
    parseMs: tParse - t0,
    markupMs: tMarkup - tParse,
    markupUnits: markup.length,
    totalMs: tMarkup - t0,
  };
}

export function measureBoundary(value: string, mode: string, kind: string): Record<string, number> {
  const escape = escapeFor(parseEscapeKind(kind), mode);
  const t0 = performance.now();
  const result = escape(value);
  const t1 = performance.now();
  return { inputUnits: value.length, outputUnits: result.length, escapeMs: t1 - t0 };
}

let preparedBoundaryInput = '';

export function prepareBoundaryInput(pattern: string, repeat: number): number {
  preparedBoundaryInput = pattern.repeat(repeat);
  return preparedBoundaryInput.length;
}

export function measurePreparedBoundary(mode: string, kind: string): Record<string, number> {
  const escape = escapeFor(parseEscapeKind(kind), mode);
  const t0 = performance.now();
  const result = escape(preparedBoundaryInput);
  const t1 = performance.now();
  return {
    inputUnits: preparedBoundaryInput.length,
    outputUnits: result.length,
    escapeMs: t1 - t0,
  };
}

export function measureCallOverhead(
  value: string,
  iterations: number,
  mode: string,
  kind: string,
): Record<string, number> {
  let call: EscapeFn;
  if (kind === 'identity') {
    call = mode === 'native' && nativeIdentity ? nativeIdentity : (input: string) => input;
  } else {
    call = escapeFor(parseEscapeKind(kind), mode);
  }
  let units = 0;
  const t0 = performance.now();
  for (let i = 0; i < iterations; i++) {
    units += call(value).length;
  }
  const t1 = performance.now();
  return { iterations, units, totalMs: t1 - t0 };
}

export default {
  async fetch(request: Request): Promise<Response> {
    const url = new URL(request.url);
    const query = new URLSearchParams(url.search);
    const caseName = query.get('case') ?? 'ascii-clean';
    const mode = query.get('mode') ?? 'js';
    const stage = query.get('stage') ?? 'full';
    const escape = escapeFor('html', mode);
    const escapeBootstrap = escapeFor('bootstrap', mode);

    const t0 = performance.now();
    const res = await fetch(`/api/items?case=${encodeURIComponent(caseName)}`);
    if (!res.ok) {
      return new Response(`upstream error: ${res.status}`, { status: 502 });
    }
    const tFetch = performance.now();
    if (stage === 'fetch') {
      return new Response('ok', {
        status: 200,
        headers: { 'server-timing': serverTiming({ fetch: tFetch - t0, total: tFetch - t0 }) },
      });
    }
    const rawText = await res.text();
    const tText = performance.now();
    if (stage === 'text') {
      return new Response(String(rawText.length), {
        status: 200,
        headers: {
          'server-timing': serverTiming({
            fetch: tFetch - t0,
            text: tText - tFetch,
            total: tText - t0,
          }),
        },
      });
    }
    const payload = JSON.parse(rawText) as ItemsPayload;
    const tParse = performance.now();
    if (stage === 'parse') {
      return new Response(String(payload.items.length), {
        status: 200,
        headers: {
          'server-timing': serverTiming({
            fetch: tFetch - t0,
            text: tText - tFetch,
            parse: tParse - tText,
            total: tParse - t0,
          }),
        },
      });
    }
    const markup = renderMarkup(payload, escape);
    const tRender = performance.now();
    if (stage === 'render') {
      return new Response(markup, {
        status: 200,
        headers: {
          'content-type': 'text/html; charset=utf-8',
          'server-timing': serverTiming({
            fetch: tFetch - t0,
            text: tText - tFetch,
            parse: tParse - tText,
            render: tRender - tParse,
            total: tRender - t0,
          }),
        },
      });
    }
    const bootstrap = escapeBootstrap(rawText);
    const html = assembleDocument(payload, markup, bootstrap, escape);
    const tSerialize = performance.now();
    const response = new Response(html, {
      status: 200,
      headers: { 'content-type': 'text/html; charset=utf-8' },
    });
    const tResponse = performance.now();
    response.headers.set(
      'server-timing',
      serverTiming({
        fetch: tFetch - t0,
        text: tText - tFetch,
        parse: tParse - tText,
        render: tRender - tParse,
        serialize: tSerialize - tRender,
        response: tResponse - tSerialize,
        total: tResponse - t0,
      }),
    );
    return response;
  },
};
