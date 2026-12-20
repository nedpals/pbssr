import { once } from 'node:events';
import { readFileSync } from 'node:fs';
import http from 'node:http';
import vm from 'node:vm';
import {
  bundleFile,
  bundlePaths,
  loadSharedBundle,
  parseArgs,
  selectVariantNames,
} from './bench-shared.mjs';

const args = parseArgs(process.argv.slice(2));
const apiBase = args['api-url'];
const port = Number.parseInt(args.port ?? '0', 10);
const host = args.host ?? '127.0.0.1';
const cacheEnabled = args.cache === true || args.cache === 'true' || args.cache === '1';
const freshEnabled = args.fresh === true || args.fresh === 'true' || args.fresh === '1';
if (freshEnabled && cacheEnabled) {
  console.error('--fresh and --cache cannot be combined');
  process.exit(2);
}
if (!apiBase) {
  console.error('missing --api-url');
  process.exit(2);
}
if (process.env.NODE_ENV !== 'production') {
  console.error('NODE_ENV=production is required for the matched Node sidecar');
  process.exit(2);
}

const variants = selectVariantNames(args.variants, Object.keys(bundlePaths));

// The shared bundles call fetch('/api/items?...'). Resolve relative URLs to the
// configured Go API process while preserving the native fetch implementation
// for HTTP deployment comparison.
const nativeFetch = globalThis.fetch.bind(globalThis);
globalThis.fetch = async (input, init) => {
  const raw = typeof input === 'string' ? input : input instanceof URL ? input.href : input.url;
  if (raw.startsWith('/')) {
    return nativeFetch(new URL(raw, apiBase).href, init);
  }
  return nativeFetch(input, init);
};

const renderers = {};
const bundleSources = {};
for (const name of variants) {
  if (freshEnabled) {
    bundleSources[name] = readFileSync(bundleFile(name), 'utf8');
  } else {
    renderers[name] = loadSharedBundle(bundleFile(name));
  }
}

const freshGlobals = {
  fetch: globalThis.fetch,
  Request,
  Response,
  Headers,
  URL,
  URLSearchParams,
  TextEncoder,
  TextDecoder,
  ReadableStream,
  WritableStream,
  TransformStream,
  performance,
  console,
  crypto: globalThis.crypto,
  setTimeout,
  clearTimeout,
  setInterval,
  clearInterval,
  queueMicrotask,
  structuredClone,
  atob,
  btoa,
  AbortController,
  AbortSignal,
  EventTarget,
  Event,
  MessageChannel,
  MessagePort,
  DOMException,
  Blob,
  FormData,
};

async function renderFresh(name, requestURL) {
  const sandbox = { ...freshGlobals };
  vm.createContext(sandbox);
  sandbox.window = sandbox;
  sandbox.self = sandbox;
  vm.runInContext(bundleSources[name], sandbox, { filename: bundleFile(name) });
  const mod = sandbox.__PB_SSR__;
  const entry = mod && mod.default ? mod.default : mod;
  if (!entry || typeof entry.fetch !== 'function') {
    throw new Error(`bundle ${name} does not export a fetch entry`);
  }
  return entry.fetch(new Request(requestURL.href, { method: 'GET' }));
}

const cache = new Map();

async function handleRender(req, res) {
  const requestURL = new URL(req.url ?? '/', 'http://127.0.0.1');
  if (requestURL.pathname !== '/render') {
    res.writeHead(404, { 'content-type': 'text/plain; charset=utf-8' });
    res.end('not found');
    return;
  }
  const name = requestURL.searchParams.get('renderer') ?? 'react';
  if (!renderers[name] && !bundleSources[name]) {
    res.writeHead(400, { 'content-type': 'text/plain; charset=utf-8' });
    res.end('unknown renderer');
    return;
  }

  const streaming = name === 'stream';
  const cacheKey = `${req.method ?? 'GET'} ${req.url ?? '/'}`;
  if (cacheEnabled && !streaming && cache.has(cacheKey)) {
    const cached = cache.get(cacheKey);
    res.writeHead(cached.status, { ...cached.headers, 'x-bench-cache': 'HIT' });
    res.end(cached.body);
    return;
  }

  const response = freshEnabled
    ? await renderFresh(name, requestURL)
    : await renderers[name].fetch(new Request(requestURL.href, { method: 'GET' }));

  const headers = {};
  for (const [key, value] of response.headers) {
    if (key.toLowerCase() === 'content-length' || key.toLowerCase() === 'x-bench-cache') continue;
    headers[key] = value;
  }

  if (streaming) {
    res.writeHead(response.status, headers);
    res.flushHeaders();
    if (!response.body) {
      res.end();
      return;
    }
    const reader = response.body.getReader();
    try {
      for (;;) {
        const { done, value } = await reader.read();
        if (done) break;
        if (!value || value.byteLength === 0) continue;
        if (!res.write(Buffer.from(value.buffer, value.byteOffset, value.byteLength))) {
          await once(res, 'drain');
        }
      }
    } finally {
      reader.releaseLock();
    }
    res.end();
    return;
  }

  const body = Buffer.from(await response.arrayBuffer());
  if (cacheEnabled) {
    cache.set(cacheKey, { status: response.status, headers, body });
    headers['x-bench-cache'] = 'MISS';
  }
  headers['content-length'] = String(body.byteLength);
  res.writeHead(response.status, headers);
  res.end(body);
}

const server = http.createServer((req, res) => {
  handleRender(req, res).catch((err) => {
    const message = err && err.stack ? err.stack : String(err);
    if (res.headersSent) {
      res.destroy(err instanceof Error ? err : new Error(message));
      return;
    }
    res.writeHead(500, { 'content-type': 'text/plain; charset=utf-8' });
    res.end(message);
  });
});
server.on('connection', (socket) => socket.setNoDelay(true));

server.listen(port, host, () => {
  const address = server.address();
  process.stdout.write(`READY http://${host}:${address.port}\n`);
});

function shutdown() {
  server.close(() => process.exit(0));
  server.closeAllConnections?.();
  setTimeout(() => process.exit(0), 1000).unref();
}
process.on('SIGTERM', shutdown);
process.on('SIGINT', shutdown);
