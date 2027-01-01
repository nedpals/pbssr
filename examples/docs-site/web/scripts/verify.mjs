import assert from 'node:assert/strict';
import { spawn } from 'node:child_process';
import fs from 'node:fs';
import http from 'node:http';
import os from 'node:os';
import path from 'node:path';
import { parseArgs } from 'node:util';
import { load as loadHtml } from 'cheerio';
import serveStatic from 'serve-static';

function readOptions(argv) {
  const { values } = parseArgs({
    args: argv,
    strict: true,
    options: {
      dir: { type: 'string' },
      bin: { type: 'string' },
      dist: { type: 'string', default: 'web/dist' },
      'base-url': { type: 'string' },
      prefix: { type: 'string', default: '/pbssr/' },
      docs: { type: 'string', default: 'web/src/content/docs.json' },
    },
  });
  let prefix = values.prefix;
  if (!prefix.startsWith('/')) prefix = `/${prefix}`;
  if (!prefix.endsWith('/')) prefix = `${prefix}/`;
  const dir = values.dir;
  const bin = values.bin;
  if (!dir && !bin) {
    throw new Error('Specify --dir (static export), --bin (live server), or both');
  }
  return {
    dir,
    bin,
    dist: values.dist,
    baseUrl: values['base-url'] ?? `http://127.0.0.1:8080${prefix}`,
    prefix,
    docs: values.docs,
  };
}

function walkFiles(rootDir, currentDir = rootDir, out = []) {
  for (const entry of fs.readdirSync(currentDir, { withFileTypes: true })) {
    const full = path.join(currentDir, entry.name);
    const rel = path.relative(rootDir, full).split(path.sep).join('/');
    if (entry.isDirectory()) {
      out.push(`${rel}/`);
      walkFiles(rootDir, full, out);
    } else {
      out.push(rel);
    }
  }
  return out;
}

function sendPlain(res, status, text) {
  res.writeHead(status, { 'Content-Type': 'text/plain; charset=utf-8' });
  res.end(text);
}

function startStaticServer(rootDir, prefix) {
  const resolvedRoot = path.resolve(rootDir);
  const serve = serveStatic(resolvedRoot, {
    index: ['index.html'],
    redirect: false,
    dotfiles: 'ignore',
    fallthrough: false,
  });

  const server = http.createServer((req, res) => {
    const method = req.method ?? 'GET';
    if (method !== 'GET' && method !== 'HEAD') {
      sendPlain(res, 405, 'Method Not Allowed');
      return;
    }

    const rawUrl = req.url ?? '/';
    const qIndex = rawUrl.indexOf('?');
    const rawPathname = qIndex >= 0 ? rawUrl.slice(0, qIndex) : rawUrl;
    const rawQuery = qIndex >= 0 ? rawUrl.slice(qIndex) : '';

    let decoded;
    try {
      decoded = decodeURIComponent(rawPathname);
    } catch {
      sendPlain(res, 400, 'Bad Request');
      return;
    }
    if (decoded.includes('\0') || decoded.includes('\\')) {
      sendPlain(res, 400, 'Bad Request');
      return;
    }
    if (!decoded.startsWith(prefix)) {
      sendPlain(res, 404, 'Not Found');
      return;
    }

    const relDecoded = decoded.slice(prefix.length);
    if (relDecoded.split('/').some((seg) => seg === '..')) {
      sendPlain(res, 404, 'Not Found');
      return;
    }

    // Rewrite request URL to strip the mount prefix before delegating to serve-static.
    req.url = `/${rawPathname.slice(prefix.length)}${rawQuery}`;
    serve(req, res, (err) => {
      if (!err) {
        sendPlain(res, 404, 'Not Found');
        return;
      }
      const status = typeof err.statusCode === 'number' ? err.statusCode : 500;
      sendPlain(res, status, status === 404 ? 'Not Found' : 'Error');
    });
  });

  return new Promise((resolve, reject) => {
    server.on('error', reject);
    server.listen(0, '127.0.0.1', () => {
      const address = server.address();
      if (!address || typeof address === 'string') {
        reject(new Error('Failed to bind static verification server'));
        return;
      }
      resolve({
        origin: `http://127.0.0.1:${address.port}`,
        close: () => new Promise((done) => server.close(() => done())),
      });
    });
  });
}

function startLiveServer(binPath, distDir, baseUrl) {
  const absBin = path.resolve(binPath);
  const absDist = path.resolve(distDir);
  const emptyCwd = fs.mkdtempSync(path.join(os.tmpdir(), 'pbssr-docs-live-'));

  const child = spawn(
    absBin,
    ['serve', '-addr', '127.0.0.1:0', '-dist', absDist, '-base-url', baseUrl],
    { cwd: emptyCwd, stdio: ['ignore', 'pipe', 'pipe'] },
  );

  let logs = '';
  let exited = false;
  const exitPromise = new Promise((resolve) => {
    const settle = (code, signal, err) => {
      if (exited) return;
      exited = true;
      resolve({ code, signal, err });
    };
    child.once('close', (code, signal) => settle(code, signal));
    child.once('error', (err) => settle(null, null, err));
  });

  const ready = new Promise((resolve, reject) => {
    const timeout = setTimeout(() => {
      reject(new Error(`Live server timed out waiting for listen log:\n${logs}`));
    }, 10_000);

    const onData = (chunk) => {
      logs += chunk.toString('utf8');
      const match = /listening on (http:\/\/127\.0\.0\.1:\d+)/.exec(logs);
      if (match) {
        clearTimeout(timeout);
        resolve(match[1]);
      }
    };

    child.stdout.on('data', onData);
    child.stderr.on('data', onData);
    child.once('error', (err) => {
      clearTimeout(timeout);
      reject(err);
    });
    child.once('close', (code, signal) => {
      clearTimeout(timeout);
      reject(new Error(`Live server exited before ready (code=${code}, signal=${signal}):\n${logs}`));
    });
  });

  const close = async () => {
    try {
      if (!exited) {
        child.kill('SIGTERM');
        const forceTimer = setTimeout(() => {
          if (!exited) child.kill('SIGKILL');
        }, 5_000);
        const result = await exitPromise;
        clearTimeout(forceTimer);
        assert.equal(
          result.code,
          0,
          `Live server did not shut down cleanly (code=${result.code}, signal=${result.signal}):\n${logs}`,
        );
      } else {
        await exitPromise;
      }
      assert.deepEqual(
        fs.readdirSync(emptyCwd),
        [],
        'Live server must not write exported files into its working directory',
      );
    } finally {
      fs.rmSync(emptyCwd, { recursive: true, force: true });
    }
  };

  return ready.then(
    (origin) => ({ origin, close }),
    async (err) => {
      await close().catch(() => {});
      throw err;
    },
  );
}

function rawGet(origin, rawPath, method = 'GET') {
  return new Promise((resolve, reject) => {
    const req = http.request(
      { host: '127.0.0.1', port: Number(new URL(origin).port), path: rawPath, method },
      (res) => {
        const chunks = [];
        res.on('data', (chunk) => chunks.push(chunk));
        res.on('end', () => {
          resolve({
            status: res.statusCode ?? 0,
            headers: res.headers,
            body: Buffer.concat(chunks).toString('utf8'),
          });
        });
      },
    );
    req.on('error', reject);
    req.end();
  });
}

function joinPrefix(prefix, route) {
  const cleanRoute = route.startsWith('/') ? route.slice(1) : route;
  return `${prefix}${cleanRoute}`;
}

function parsePage(html) {
  const $ = loadHtml(html);
  const ids = new Set();
  $('[id]').each((_, el) => {
    const id = $(el).attr('id');
    if (id) ids.add(id);
  });
  return { $, ids };
}

async function verifySite(mode, origin, docs, prefix) {
  const pageByPath = new Map();
  const snapshots = new Map();
  const internalLinks = [];
  const assetUrls = new Set();

  for (const doc of docs) {
    const urlPath = joinPrefix(prefix, doc.route);
    const res = await rawGet(origin, urlPath);
    assert.equal(res.status, 200, `[${mode}] GET ${urlPath} expected 200, got ${res.status}`);
    assert.match(String(res.headers['content-type'] ?? ''), /^text\/html\b/i, `[${mode}] ${urlPath} must serve text/html`);
    if (mode === 'live') {
      assert.match(
        String(res.headers['cache-control'] ?? ''),
        /\bpublic\b/i,
        `[${mode}] ${urlPath} must include Cache-Control: public`,
      );
    }
    assert.ok(!res.body.includes('<!--ssr-outlet-->'), `[${mode}] ${urlPath} still contains <!--ssr-outlet-->`);
    assert.ok(!res.body.includes('<!--pbssr-head-->'), `[${mode}] ${urlPath} still contains <!--pbssr-head-->`);
    assert.ok(!res.body.includes('<!--/pbssr-head-->'), `[${mode}] ${urlPath} still contains <!--/pbssr-head-->`);

    const parsed = parsePage(res.body);
    const { $ } = parsed;
    assert.equal($('#__PB_SSR_DATA__').length, 0, `[${mode}] ${urlPath} should not emit bootstrap JSON`);
    const title = $('title').first().text().trim();
    assert.ok(title, `[${mode}] ${urlPath} must include a non-empty <title>`);
    assert.ok(title.includes(doc.title), `[${mode}] ${urlPath} <title> "${title}" must contain "${doc.title}"`);
    assert.ok($('a.heading-anchor').length > 0, `[${mode}] ${urlPath} must contain heading anchors`);
    pageByPath.set(urlPath, parsed);
    snapshots.set(doc.route, {
      title,
      description: $('meta[name="description"]').attr('content') ?? '',
      rootHtml: $('#root').html() ?? '',
    });

    $('a[href]').each((_, el) => {
      const href = $(el).attr('href') ?? '';
      if (href.startsWith(prefix) || href.startsWith('#')) {
        internalLinks.push({ from: urlPath, href });
      } else if (href.startsWith('/')) {
        assert.fail(`[${mode}] ${urlPath}: root-relative link ${href} must start with ${prefix}`);
      }
    });
    $('link[rel="stylesheet"][href]').each((_, el) => {
      const href = $(el).attr('href') ?? '';
      assert.ok(href.startsWith(prefix), `[${mode}] ${urlPath}: stylesheet href ${href} must start with ${prefix}`);
      assetUrls.add(href);
    });
    $('script[src]').each((_, el) => {
      const src = $(el).attr('src') ?? '';
      assert.ok(src.startsWith(prefix), `[${mode}] ${urlPath}: script src ${src} must start with ${prefix}`);
      assetUrls.add(src);
    });
  }

  // Confirm nested page has highlighted Go code tokens emitted by rehype-highlight.
  const nestedPath = joinPrefix(prefix, '/guides/static-export/');
  const nestedPage = pageByPath.get(nestedPath);
  assert.ok(nestedPage, `[${mode}] Expected nested guide route ${nestedPath} in docs.json`);
  assert.ok(
    nestedPage.$('pre code.language-go .hljs-keyword').length > 0 &&
      nestedPage.$('pre code.language-go .hljs-string').length > 0,
    `[${mode}] ${nestedPath} must contain highlighted Go code tokens`,
  );
  assert.ok(
    nestedPage.$('figcaption.code-label, .code-header .code-label').first().text().trim() === 'main.go',
    `[${mode}] ${nestedPath} must preserve fenced code title="main.go"`,
  );

  // Verify every internal link and fragment anchor resolves.
  assert.ok(internalLinks.length > 0, `[${mode}] Expected internal links in rendered HTML`);
  const verifiedPaths = new Set();
  for (const { from, href } of internalLinks) {
    let targetPath;
    let hash;
    if (href.startsWith('#')) {
      targetPath = from;
      hash = href.slice(1);
    } else {
      const hashIdx = href.indexOf('#');
      targetPath = hashIdx >= 0 ? href.slice(0, hashIdx) : href;
      hash = hashIdx >= 0 ? href.slice(hashIdx + 1) : '';
    }
    let page = pageByPath.get(targetPath);
    if (!page) {
      const res = await rawGet(origin, targetPath);
      assert.equal(res.status, 200, `[${mode}] Broken link from ${from}: ${href} returned ${res.status}`);
      page = parsePage(res.body);
      pageByPath.set(targetPath, page);
    }
    if (hash) {
      assert.ok(page.ids.has(hash), `[${mode}] Broken anchor from ${from}: ${href} missing id="${hash}"`);
    }
    verifiedPaths.add(href);
  }

  // Verify all referenced CSS/JS assets exist under the prefix and return valid MIME types.
  assert.ok(assetUrls.size >= 2, `[${mode}] Expected at least CSS and JS assets, found ${assetUrls.size}`);
  for (const assetPath of assetUrls) {
    const res = await rawGet(origin, assetPath);
    assert.equal(res.status, 200, `[${mode}] Asset ${assetPath} returned ${res.status}`);
    assert.ok(res.body.length > 0, `[${mode}] Asset ${assetPath} is empty`);
    const ct = String(res.headers['content-type'] ?? '');
    if (assetPath.endsWith('.css')) {
      assert.match(ct, /^text\/css\b/i, `[${mode}] Asset ${assetPath} expected text/css, got ${ct}`);
    } else if (assetPath.endsWith('.js') || assetPath.endsWith('.mjs')) {
      assert.match(ct, /^(text|application)\/javascript\b/i, `[${mode}] Asset ${assetPath} expected javascript MIME, got ${ct}`);
    }
  }

  // Verify unknown routes, outside-prefix paths, dotfiles, private paths, malformed URLs, traversal, and POST.
  const mustBe404 = [
    ...(prefix !== '/' ? ['/', '/guides/static-export/'] : []),
    ...(mode === 'static' && prefix !== '/' ? [prefix.slice(0, -1)] : []),
    joinPrefix(prefix, '/does-not-exist/'),
    joinPrefix(prefix, '/does-not-exist'),
    joinPrefix(prefix, '/guides/missing/'),
    joinPrefix(prefix, '/.pbssr-prerender'),
    joinPrefix(prefix, '/server/ssr/entry-server.cjs'),
    joinPrefix(prefix, '/server/ssr/pbssr-manifest.json'),
  ];
  for (const probe of mustBe404) {
    const res = await rawGet(origin, probe);
    assert.equal(res.status, 404, `[${mode}] GET ${probe} expected 404, got ${res.status}`);
    if (mode === 'live' && probe === joinPrefix(prefix, '/does-not-exist/')) {
      assert.doesNotMatch(
        String(res.headers['cache-control'] ?? ''),
        /\bpublic\b/i,
        `[${mode}] 404 response for ${probe} must not be publicly cached`,
      );
      const { $ } = parsePage(res.body);
      assert.equal($('#__PB_SSR_DATA__').length, 0, `[${mode}] 404 page should not emit bootstrap JSON`);
      assert.match($('h1').text(), /Page not found/i, `[${mode}] 404 page must render not-found markup`);
    }
  }
  if (mode === 'live' && prefix !== '/') {
    const bareMount = await rawGet(origin, prefix.slice(0, -1));
    assert.equal(bareMount.status, 200, `[${mode}] GET ${prefix.slice(0, -1)} expected 200, got ${bareMount.status}`);
  }
  const badEscape = await rawGet(origin, `${prefix}%E0%A4%A`);
  assert.equal(badEscape.status, 400, `[${mode}] GET ${prefix}%E0%A4%A expected 400, got ${badEscape.status}`);
  const backslash = await rawGet(origin, `${prefix}a%5Cb`);
  if (mode === 'static') {
    assert.equal(backslash.status, 400, `[${mode}] GET ${prefix}a%5Cb expected 400, got ${backslash.status}`);
  } else {
    assert.ok(
      backslash.status === 400 || backslash.status === 404,
      `[${mode}] GET ${prefix}a%5Cb expected 400/404, got ${backslash.status}`,
    );
  }
  for (const traversal of [`${prefix}../main.go`, `${prefix}%2e%2e/main.go`]) {
    const res = await rawGet(origin, traversal);
    assert.ok(res.status === 400 || res.status === 404, `[${mode}] GET ${traversal} expected 400/404, got ${res.status}`);
  }
  const postRes = await rawGet(origin, prefix, 'POST');
  assert.equal(postRes.status, 405, `[${mode}] POST ${prefix} expected 405, got ${postRes.status}`);

  console.log(
    `PASS [${mode}] ${docs.length} routes, ${verifiedPaths.size} links/anchors, ${assetUrls.size} assets, 404/outside-prefix/private/POST checks`,
  );
  return { snapshots, assets: [...assetUrls].sort() };
}

function assertParity(live, staticExport, docs) {
  assert.deepEqual(staticExport.assets, live.assets, 'Asset URLs must match between live SSR and static export');
  for (const doc of docs) {
    const livePage = live.snapshots.get(doc.route);
    const staticPage = staticExport.snapshots.get(doc.route);
    assert.ok(livePage && staticPage, `Missing parity snapshot for route ${doc.route}`);
    assert.equal(staticPage.title, livePage.title, `Title mismatch on ${doc.route}`);
    assert.equal(staticPage.description, livePage.description, `Description mismatch on ${doc.route}`);
    assert.equal(staticPage.rootHtml, livePage.rootHtml, `Rendered #root markup mismatch on ${doc.route}`);
  }
  console.log(`PASS [parity] Live SSR and static export match on ${docs.length} routes and ${live.assets.length} assets (no bootstrap JSON)`);
}

async function main() {
  const opts = readOptions(process.argv.slice(2));
  const docs = JSON.parse(fs.readFileSync(path.resolve(opts.docs), 'utf8'));
  assert.ok(Array.isArray(docs) && docs.length > 0, 'docs.json must be a non-empty array');

  let liveSnapshot = null;
  if (opts.bin) {
    const server = await startLiveServer(opts.bin, opts.dist, opts.baseUrl);
    try {
      liveSnapshot = await verifySite('live', server.origin, docs, opts.prefix);
    } finally {
      await server.close();
    }
  }

  let staticSnapshot = null;
  if (opts.dir) {
    const outDir = path.resolve(opts.dir);
    assert.ok(fs.existsSync(outDir), `Export directory does not exist: ${outDir}`);
    const outStat = fs.statSync(outDir);
    assert.ok(outStat.isDirectory(), `Export path is not a directory: ${outDir}`);
    if (process.platform !== 'win32') {
      assert.equal(
        outStat.mode & 0o555,
        0o555,
        `Export directory must be readable and traversable (mode ${(outStat.mode & 0o777).toString(8)})`,
      );
    }

    const exportedEntries = walkFiles(outDir);
    for (const entry of exportedEntries) {
      assert.ok(
        !entry.startsWith('server/') &&
          !entry.endsWith('entry-server.cjs') &&
          !entry.endsWith('pbssr-manifest.json'),
        `Private server artifact leaked into export: ${entry}`,
      );
    }
    console.log(`PASS [static] Export directory clean (${exportedEntries.length} entries, no server artifacts)`);

    const server = await startStaticServer(outDir, opts.prefix);
    try {
      staticSnapshot = await verifySite('static', server.origin, docs, opts.prefix);
    } finally {
      await server.close();
    }
  }

  if (liveSnapshot && staticSnapshot) {
    assertParity(liveSnapshot, staticSnapshot, docs);
  }
}

main().catch((err) => {
  console.error(`FAIL: ${err?.stack || err}`);
  process.exit(1);
});
