var __PB_SSR__ = (function(exports) {
  "use strict";
  const HTML_ESCAPE_TEST = /[&<>"']/;
  const HTML_ESCAPE_RE = /[&<>"']/g;
  const HTML_ESCAPE_MAP = {
    "&": "&amp;",
    "<": "&lt;",
    ">": "&gt;",
    '"': "&quot;",
    "'": "&#39;"
  };
  function escapeHtml(value) {
    if (!HTML_ESCAPE_TEST.test(value)) return value;
    return value.replace(HTML_ESCAPE_RE, (character) => HTML_ESCAPE_MAP[character]);
  }
  const BOOTSTRAP_ESCAPE_TEST = /[<>&\u2028\u2029]/;
  const BOOTSTRAP_ESCAPE_RE = /[<>&\u2028\u2029]/g;
  const BOOTSTRAP_ESCAPE_MAP = {
    "<": "\\u003c",
    ">": "\\u003e",
    "&": "\\u0026",
    "\u2028": "\\u2028",
    "\u2029": "\\u2029"
  };
  function escapeRawBootstrapJson(rawJson) {
    if (typeof rawJson !== "string") {
      throw new TypeError("pbssr: escapeRawBootstrapJson requires a string");
    }
    if (!BOOTSTRAP_ESCAPE_TEST.test(rawJson)) return rawJson;
    return rawJson.replace(BOOTSTRAP_ESCAPE_RE, (character) => BOOTSTRAP_ESCAPE_MAP[character]);
  }
  function serializeBootstrap(value) {
    const json = JSON.stringify(value);
    if (json === void 0) throw new TypeError("pbssr: bootstrap must be JSON-serializable");
    return escapeRawBootstrapJson(json);
  }
  const experimentGlobals = globalThis;
  const nativeHtml = typeof experimentGlobals.__PB_EXPERIMENT_NATIVE_ESCAPE_HTML__ === "function" ? experimentGlobals.__PB_EXPERIMENT_NATIVE_ESCAPE_HTML__ : void 0;
  const nativeBootstrap = typeof experimentGlobals.__PB_EXPERIMENT_NATIVE_ESCAPE_BOOTSTRAP__ === "function" ? experimentGlobals.__PB_EXPERIMENT_NATIVE_ESCAPE_BOOTSTRAP__ : void 0;
  const nativeIdentity = typeof experimentGlobals.__PB_EXPERIMENT_NATIVE_IDENTITY__ === "function" ? experimentGlobals.__PB_EXPERIMENT_NATIVE_IDENTITY__ : void 0;
  function escapeHtmlNative(value) {
    if (typeof value !== "string" || !nativeHtml) return escapeHtml(value);
    return nativeHtml(value);
  }
  function escapeRawBootstrapJsonNative(raw) {
    if (typeof raw !== "string" || !nativeBootstrap) return escapeRawBootstrapJson(raw);
    return nativeBootstrap(raw);
  }
  function serializeBootstrapNative(value) {
    const json = JSON.stringify(value);
    if (json === void 0) throw new TypeError("pbssr: bootstrap must be JSON-serializable");
    return escapeRawBootstrapJsonNative(json);
  }
  function parseEscapeKind(kind) {
    if (kind === "html" || kind === "bootstrap") return kind;
    throw new Error(`unknown escape kind: ${kind}`);
  }
  function escapeFor(kind, mode) {
    const native = mode === "native";
    if (kind === "bootstrap") {
      return native ? escapeRawBootstrapJsonNative : escapeRawBootstrapJson;
    }
    return native ? escapeHtmlNative : escapeHtml;
  }
  function serializeBootstrapFor(mode) {
    return mode === "native" ? serializeBootstrapNative : serializeBootstrap;
  }
  function renderMarkup(payload, escape) {
    const cards = payload.items.map(
      (item) => `<li data-item-id="${item.id}"><article><h2>${escape(item.title)}</h2><p>${escape(item.summary)}</p><dl><dt>Category</dt><dd>${escape(item.category)}</dd><dt>Price</dt><dd>$${item.price.toFixed(2)}</dd><dt>Rating</dt><dd>${item.rating.toFixed(1)}</dd><dt>Stock</dt><dd>${item.stock}</dd></dl></article></li>`
    ).join("");
    return `<main data-total="${payload.total}" data-generated-at="${escape(payload.generatedAt)}"><h1>Items (${payload.items.length})</h1><ul>${cards}</ul></main>`;
  }
  function assembleDocument(payload, markup, bootstrap, escape) {
    return `<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8" />
  <title>${escape(`Items (${payload.items.length})`)}</title>
</head>
<body>
  <div id="root">${markup}</div>
  <script id="__PB_SSR_DATA__" type="application/json">${bootstrap}<\/script>
</body>
</html>`;
  }
  function serverTiming(timings) {
    return Object.entries(timings).map(([name, ms]) => `${name};dur=${ms.toFixed(3)}`).join(", ");
  }
  function unitsOf(value) {
    const units = new Array(value.length);
    for (let i = 0; i < value.length; i++) units[i] = value.charCodeAt(i);
    return units;
  }
  function stringFromUnits(units) {
    let out = "";
    for (const unit of units) out += String.fromCharCode(unit);
    return out;
  }
  function escapeCodeUnits(kind, units, mode) {
    const escape = escapeFor(parseEscapeKind(kind), mode);
    return unitsOf(escape(stringFromUnits(units)));
  }
  function serializeBootstrapCodeUnits(units, mode) {
    const value = stringFromUnits(units);
    return unitsOf(serializeBootstrapFor(mode)({ value }));
  }
  function renderFull(rawText, mode) {
    const payload = JSON.parse(rawText);
    const escape = escapeFor("html", mode);
    const markup = renderMarkup(payload, escape);
    const bootstrap = escapeFor("bootstrap", mode)(rawText);
    const html = assembleDocument(payload, markup, bootstrap, escape);
    return { html, markup, bootstrap, items: payload.items.length };
  }
  function renderFullCodeUnits(rawText, mode) {
    return unitsOf(renderFull(rawText, mode).html);
  }
  function measurePipeline(rawText, mode) {
    const escape = escapeFor("html", mode);
    const escapeBootstrap = escapeFor("bootstrap", mode);
    const t0 = performance.now();
    const payload = JSON.parse(rawText);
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
      totalMs: tAssemble - t0
    };
  }
  function measureEscapeStages(rawText, mode) {
    const escape = escapeFor("html", mode);
    const escapeBootstrap = escapeFor("bootstrap", mode);
    const serialize = serializeBootstrapFor(mode);
    const t0 = performance.now();
    const payload = JSON.parse(rawText);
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
      totalMs: tStringifyBootstrap - t0
    };
  }
  function measureIdentityMarkup(rawText) {
    const t0 = performance.now();
    const payload = JSON.parse(rawText);
    const tParse = performance.now();
    const markup = renderMarkup(payload, (value) => value);
    const tMarkup = performance.now();
    return {
      parseMs: tParse - t0,
      markupMs: tMarkup - tParse,
      markupUnits: markup.length,
      totalMs: tMarkup - t0
    };
  }
  function measureBoundary(value, mode, kind) {
    const escape = escapeFor(parseEscapeKind(kind), mode);
    const t0 = performance.now();
    const result = escape(value);
    const t1 = performance.now();
    return { inputUnits: value.length, outputUnits: result.length, escapeMs: t1 - t0 };
  }
  let preparedBoundaryInput = "";
  function prepareBoundaryInput(pattern, repeat) {
    preparedBoundaryInput = pattern.repeat(repeat);
    return preparedBoundaryInput.length;
  }
  function measurePreparedBoundary(mode, kind) {
    const escape = escapeFor(parseEscapeKind(kind), mode);
    const t0 = performance.now();
    const result = escape(preparedBoundaryInput);
    const t1 = performance.now();
    return {
      inputUnits: preparedBoundaryInput.length,
      outputUnits: result.length,
      escapeMs: t1 - t0
    };
  }
  function measureCallOverhead(value, iterations, mode, kind) {
    let call;
    if (kind === "identity") {
      call = mode === "native" && nativeIdentity ? nativeIdentity : (input) => input;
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
  const entry = {
    async fetch(request) {
      const url = new URL(request.url);
      const query = new URLSearchParams(url.search);
      const caseName = query.get("case") ?? "ascii-clean";
      const mode = query.get("mode") ?? "js";
      const stage = query.get("stage") ?? "full";
      const escape = escapeFor("html", mode);
      const escapeBootstrap = escapeFor("bootstrap", mode);
      const t0 = performance.now();
      const res = await fetch(`/api/items?case=${encodeURIComponent(caseName)}`);
      if (!res.ok) {
        return new Response(`upstream error: ${res.status}`, { status: 502 });
      }
      const tFetch = performance.now();
      if (stage === "fetch") {
        return new Response("ok", {
          status: 200,
          headers: { "server-timing": serverTiming({ fetch: tFetch - t0, total: tFetch - t0 }) }
        });
      }
      const rawText = await res.text();
      const tText = performance.now();
      if (stage === "text") {
        return new Response(String(rawText.length), {
          status: 200,
          headers: {
            "server-timing": serverTiming({
              fetch: tFetch - t0,
              text: tText - tFetch,
              total: tText - t0
            })
          }
        });
      }
      const payload = JSON.parse(rawText);
      const tParse = performance.now();
      if (stage === "parse") {
        return new Response(String(payload.items.length), {
          status: 200,
          headers: {
            "server-timing": serverTiming({
              fetch: tFetch - t0,
              text: tText - tFetch,
              parse: tParse - tText,
              total: tParse - t0
            })
          }
        });
      }
      const markup = renderMarkup(payload, escape);
      const tRender = performance.now();
      if (stage === "render") {
        return new Response(markup, {
          status: 200,
          headers: {
            "content-type": "text/html; charset=utf-8",
            "server-timing": serverTiming({
              fetch: tFetch - t0,
              text: tText - tFetch,
              parse: tParse - tText,
              render: tRender - tParse,
              total: tRender - t0
            })
          }
        });
      }
      const bootstrap = escapeBootstrap(rawText);
      const html = assembleDocument(payload, markup, bootstrap, escape);
      const tSerialize = performance.now();
      const response = new Response(html, {
        status: 200,
        headers: { "content-type": "text/html; charset=utf-8" }
      });
      const tResponse = performance.now();
      response.headers.set(
        "server-timing",
        serverTiming({
          fetch: tFetch - t0,
          text: tText - tFetch,
          parse: tParse - tText,
          render: tRender - tParse,
          serialize: tSerialize - tRender,
          response: tResponse - tSerialize,
          total: tResponse - t0
        })
      );
      return response;
    }
  };
  exports.default = entry;
  exports.escapeCodeUnits = escapeCodeUnits;
  exports.escapeHtmlNative = escapeHtmlNative;
  exports.escapeRawBootstrapJsonNative = escapeRawBootstrapJsonNative;
  exports.measureBoundary = measureBoundary;
  exports.measureCallOverhead = measureCallOverhead;
  exports.measureEscapeStages = measureEscapeStages;
  exports.measureIdentityMarkup = measureIdentityMarkup;
  exports.measurePipeline = measurePipeline;
  exports.measurePreparedBoundary = measurePreparedBoundary;
  exports.prepareBoundaryInput = prepareBoundaryInput;
  exports.renderFull = renderFull;
  exports.renderFullCodeUnits = renderFullCodeUnits;
  exports.serializeBootstrapCodeUnits = serializeBootstrapCodeUnits;
  exports.serializeBootstrapNative = serializeBootstrapNative;
  Object.defineProperties(exports, { __esModule: { value: true }, [Symbol.toStringTag]: { value: "Module" } });
  return exports;
})({});
if (typeof globalThis !== "undefined" && typeof __PB_SSR__ !== "undefined") {
  globalThis.__PB_SSR__ = __PB_SSR__;
}
