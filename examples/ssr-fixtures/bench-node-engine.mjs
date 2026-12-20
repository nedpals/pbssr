import { spawn } from 'node:child_process';
import { createHash } from 'node:crypto';
import { once } from 'node:events';
import { mkdirSync, writeFileSync } from 'node:fs';
import path from 'node:path';
import {
  bufferedVariants,
  bundleFile,
  fixturesDir,
  loadSharedBundle,
  pageQuery,
  parseArgs,
  selectBootstrapModes,
  selectCharsets,
  selectPageCases,
  selectVariantNames,
} from './bench-shared.mjs';

function distribution(samples) {
  if (samples.length === 0) return { count: 0 };
  const sorted = [...samples].sort((a, b) => a - b);
  const sum = sorted.reduce((total, value) => total + value, 0);
  const quantile = (p) => {
    let index = Math.ceil(p * sorted.length) - 1;
    if (index < 0) index = 0;
    if (index >= sorted.length) index = sorted.length - 1;
    return round3(sorted[index]);
  };
  return {
    count: sorted.length,
    min_ms: round3(sorted[0]),
    mean_ms: round3(sum / sorted.length),
    p50_ms: quantile(0.5),
    p95_ms: quantile(0.95),
    p99_ms: quantile(0.99),
    max_ms: round3(sorted[sorted.length - 1]),
  };
}

function round3(value) {
  return Math.round(value * 1000) / 1000;
}

function parseServerTiming(header) {
  const out = {};
  if (!header) return out;
  for (const entry of header.split(',')) {
    const parts = entry.split(';').map((part) => part.trim());
    if (parts.length < 2) continue;
    for (const part of parts.slice(1)) {
      if (part.startsWith('dur=')) {
        const value = Number.parseFloat(part.slice(4));
        if (Number.isFinite(value)) out[parts[0]] = value;
      }
    }
  }
  return out;
}

async function startAPI(apiBin) {
  const child = spawn(apiBin, ['-addr', '127.0.0.1:0'], {
    cwd: fixturesDir,
    stdio: ['ignore', 'pipe', 'pipe'],
  });
  let stderr = '';
  child.stderr.on('data', (chunk) => {
    stderr += chunk.toString();
  });
  let buffer = '';
  const ready = new Promise((resolve, reject) => {
    child.stdout.on('data', (chunk) => {
      buffer += chunk.toString();
      const lines = buffer.split('\n');
      buffer = lines.pop() ?? '';
      for (const line of lines) {
        const trimmed = line.trim();
        if (trimmed.startsWith('READY ')) {
          resolve(trimmed.slice('READY '.length).trim());
        }
      }
    });
    child.on('error', reject);
    child.on('exit', (code) => {
      reject(new Error(`go-api exited before READY (code ${code}): ${stderr.trim()}`));
    });
  });
  const url = await ready;
  return { child, url };
}

async function stopAPI(child) {
  if (!child || child.exitCode !== null) return;
  child.kill('SIGTERM');
  await Promise.race([
    once(child, 'exit'),
    new Promise((resolve) => setTimeout(resolve, 2000)),
  ]);
  if (child.exitCode === null) child.kill('SIGKILL');
}

async function drainResponse(response, start) {
  const bodyBytes = response.body ? (await response.arrayBuffer()).byteLength : 0;
  const totalMS = performance.now() - start;
  return { totalMS, bodyBytes };
}

async function captureResponse(response) {
  const body = response.body ? Buffer.from(await response.arrayBuffer()) : Buffer.alloc(0);
  return {
    bodyBytes: body.byteLength,
    bodySHA256: createHash('sha256').update(body).digest('hex'),
  };
}

const args = parseArgs(process.argv.slice(2));
const apiBin = args['api-bin'];
const outPath = args.out;
const iterations = Number.parseInt(args.iterations ?? '30', 10);
const warmup = Number.parseInt(args.warmup ?? '3', 10);
const runs = Number.parseInt(args.runs ?? '3', 10);
if (!apiBin || !outPath) {
  console.error('missing --api-bin or --out');
  process.exit(2);
}
if (process.env.NODE_ENV !== 'production') {
  console.error('NODE_ENV=production is required for matched Node engine measurements');
  process.exit(2);
}
if (iterations <= 0 || warmup <= 0 || runs <= 0) {
  console.error('iterations, warmup, and runs must be positive');
  process.exit(2);
}

const variants = selectVariantNames(args.variants, bufferedVariants);
const pages = selectPageCases(args.cases);
const charsets = selectCharsets(args.charsets ?? 'ascii,escape');
const bootstrapModes = args.modes ? selectBootstrapModes(args.modes) : [null];
const renderers = {};
for (const name of variants) {
  renderers[name] = loadSharedBundle(bundleFile(name));
}

const api = await startAPI(path.resolve(apiBin));
const nativeFetch = globalThis.fetch.bind(globalThis);
const payloads = new Map();
for (const page of pages) {
  for (const charset of charsets) {
    const query = new URLSearchParams();
    query.set('items', String(page.items));
    if (charset === 'escape') query.set('charset', 'escape');
    const url = new URL(`/api/items?${query.toString()}`, api.url).href;
    const response = await nativeFetch(url);
    if (!response.ok) throw new Error(`load payload ${url}: status ${response.status}`);
    const raw = await response.text();
    const bytes = Buffer.byteLength(raw);
    payloads.set(`${page.items}|${charset}`, {
      raw,
      bytes,
      sha256: createHash('sha256').update(raw).digest('hex'),
    });
  }
}

// Reuse the pre-fetched API payloads without a network hop. This keeps the
// in-process comparison on the exact server JSON bytes while avoiding loopback
// HTTP overhead.
globalThis.fetch = async (input, init) => {
  const raw = typeof input === 'string' ? input : input instanceof URL ? input.href : input.url;
  if (raw.startsWith('/api/items')) {
    const url = new URL(raw, 'http://127.0.0.1');
    const items = url.searchParams.get('items') ?? '1000';
    const charset = url.searchParams.get('charset') === 'escape' ? 'escape' : 'ascii';
    const payload = payloads.get(`${items}|${charset}`);
    if (!payload) throw new Error(`missing payload for items=${items} charset=${charset}`);
    return new Response(payload.raw, {
      status: 200,
      headers: {
        'content-type': 'application/json',
        'content-length': String(payload.bytes),
      },
    });
  }
  return nativeFetch(input, init);
};

const cells = [];
try {
  for (let run = 1; run <= runs; run += 1) {
    const runVariants = [...variants];
    if (run > 1 && runVariants.length > 1) {
      const shift = (run - 1) % runVariants.length;
      runVariants.push(...runVariants.splice(0, shift));
    }
    const runBootstrapModes = [...bootstrapModes];
    if (run > 1 && runBootstrapModes.length > 1) {
      const shift = (run - 1) % runBootstrapModes.length;
      runBootstrapModes.push(...runBootstrapModes.splice(0, shift));
    }
    for (const variant of runVariants) {
      const renderer = renderers[variant];
      for (const page of pages) {
        for (const charset of charsets) {
          for (const bootstrapMode of runBootstrapModes) {
            const modeLabel = bootstrapMode ?? 'combined';
            const query = pageQuery(variant, page, charset, bootstrapMode ?? '');
            const target = `http://127.0.0.1/render?${query}`;
            const payload = payloads.get(`${page.items}|${charset}`);
            let expectedBytes = 0;
            let bodySHA256 = '';
            for (let i = 0; i < warmup; i += 1) {
              const response = await renderer.fetch(new Request(target, { method: 'GET' }));
              if (response.status !== 200) throw new Error(`warmup ${target}: status ${response.status}`);
              if (i === 0) {
                const captured = await captureResponse(response);
                expectedBytes = captured.bodyBytes;
                bodySHA256 = captured.bodySHA256;
              } else {
                const drained = await drainResponse(response, performance.now());
                if (drained.bodyBytes !== expectedBytes) {
                  throw new Error(`warmup ${target}: bytes ${drained.bodyBytes} != ${expectedBytes}`);
                }
              }
            }
            const wallSamples = [];
            const phaseSamples = new Map();
            let bodyBytes = 0;
            for (let i = 0; i < iterations; i += 1) {
              const start = performance.now();
              const response = await renderer.fetch(new Request(target, { method: 'GET' }));
              const drained = await drainResponse(response, start);
              if (response.status !== 200) throw new Error(`measure ${target}: status ${response.status}`);
              if (drained.bodyBytes !== expectedBytes) {
                throw new Error(`measure ${target}: bytes ${drained.bodyBytes} != ${expectedBytes}`);
              }
              bodyBytes = drained.bodyBytes;
              wallSamples.push(round3(drained.totalMS));
              const phases = parseServerTiming(response.headers.get('server-timing'));
              for (const [name, value] of Object.entries(phases)) {
                if (!phaseSamples.has(name)) phaseSamples.set(name, []);
                phaseSamples.get(name).push(value);
              }
            }
            const phases = {};
            for (const [name, samples] of [...phaseSamples.entries()].sort(([a], [b]) => a.localeCompare(b))) {
              phases[name] = distribution(samples);
            }
            cells.push({
              run,
              variant,
              case: page.name,
              charset,
              bootstrap: modeLabel,
              items: page.items,
              rendered_items: page.rendered,
              total: page.total,
              iterations,
              warmup,
              payload_bytes: payload.bytes,
              payload_sha256: payload.sha256,
              body_bytes: bodyBytes,
              body_sha256: bodySHA256,
              wall_ms: distribution(wallSamples),
              phases_ms: phases,
              wall_samples_ms: wallSamples,
            });
            console.error(
              `node-engine run=${run} variant=${variant} case=${page.name} charset=${charset} ` +
                `bootstrap=${modeLabel} p50=${distribution(wallSamples).p50_ms}ms bytes=${bodyBytes}`,
            );
          }
        }
      }
    }
  }
} finally {
  await stopAPI(api.child);
}

const report = {
  generated_at: new Date().toISOString(),
  config: {
    variants,
    cases: pages.map((page) => page.name),
    charsets,
    bootstrap_modes: bootstrapModes.map((mode) => mode ?? 'combined'),
    iterations,
    warmup,
    runs,
    node_version: process.version,
    node_env: process.env.NODE_ENV,
  },
  payloads: [...payloads.entries()].map(([key, payload]) => ({
    key,
    bytes: payload.bytes,
    sha256: payload.sha256,
  })),
  cells,
};
mkdirSync(path.dirname(path.resolve(outPath)), { recursive: true });
writeFileSync(outPath, `${JSON.stringify(report)}\n`);
console.log(
  `node engine: variants=${variants.length} cases=${pages.length} charsets=${charsets.length} runs=${runs} cells=${cells.length}`,
);
process.exit(0);
