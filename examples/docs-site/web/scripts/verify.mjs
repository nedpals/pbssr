import assert from 'node:assert/strict';
import fs from 'node:fs';
import http from 'node:http';
import path from 'node:path';
import { parseArgs } from 'node:util';
import { load as loadHtml } from 'cheerio';
import serveStatic from 'serve-static';

function readOptions(argv) {
  const { values } = parseArgs({
    args: argv,
    strict: true,
    options: {
      dir: { type: 'string', default: 'out' },
      prefix: { type: 'string', default: '/pbssr/' },
      docs: { type: 'string', default: 'web/src/content/docs.json' },
    },
  });
  let prefix = values.prefix;
  if (!prefix.startsWith('/')) prefix = `/${prefix}`;
  if (!prefix.endsWith('/')) prefix = `${prefix}/`;
  return { dir: values.dir, prefix, docs: values.docs };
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

async function main() {
  const opts = readOptions(process.argv.slice(2));
  const outDir = path.resolve(opts.dir);
  const docsPath = path.resolve(opts.docs);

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

  const docs = JSON.parse(fs.readFileSync(docsPath, 'utf8'));
  assert.ok(Array.isArray(docs) && docs.length > 0, 'docs.json must be a non-empty array');

  // 1. Verify no private server artifacts leaked into the static export directory.
  const exportedEntries = walkFiles(outDir);
  for (const entry of exportedEntries) {
    assert.ok(
      !entry.startsWith('server/') &&
        !entry.endsWith('entry-server.cjs') &&
        !entry.endsWith('pbssr-manifest.json'),
      `Private server artifact leaked into export: ${entry}`,
    );
  }
  console.log(`PASS [1/5] Export directory clean (${exportedEntries.length} entries, no server artifacts)`);

  const { origin, close } = await startStaticServer(outDir, opts.prefix);
  try {
    // 2. Fetch every documented route directly and inspect HTML with cheerio.
    const pageByPath = new Map();
    const internalLinks = [];
    const assetUrls = new Set();

    for (const doc of docs) {
      const urlPath = joinPrefix(opts.prefix, doc.route);
      const res = await rawGet(origin, urlPath);
      assert.equal(res.status, 200, `GET ${urlPath} expected 200, got ${res.status}`);
      assert.match(String(res.headers['content-type'] ?? ''), /^text\/html\b/i, `${urlPath} must serve text/html`);
      assert.ok(!res.body.includes('<!--ssr-outlet-->'), `${urlPath} still contains <!--ssr-outlet-->`);
      assert.ok(!res.body.includes('<!--pbssr-head-->'), `${urlPath} still contains <!--pbssr-head-->`);
      assert.ok(!res.body.includes('<!--/pbssr-head-->'), `${urlPath} still contains <!--/pbssr-head-->`);

      const parsed = parsePage(res.body);
      const { $ } = parsed;
      const title = $('title').first().text().trim();
      assert.ok(title, `${urlPath} must include a non-empty <title>`);
      assert.ok(title.includes(doc.title), `${urlPath} <title> "${title}" must contain "${doc.title}"`);
      assert.ok($('a.heading-anchor').length > 0, `${urlPath} must contain heading anchors`);
      pageByPath.set(urlPath, parsed);

      $('a[href]').each((_, el) => {
        const href = $(el).attr('href') ?? '';
        if (href.startsWith(opts.prefix) || href.startsWith('#')) {
          internalLinks.push({ from: urlPath, href });
        } else if (href.startsWith('/')) {
          assert.fail(`${urlPath}: root-relative link ${href} must start with ${opts.prefix}`);
        }
      });
      $('link[rel="stylesheet"][href]').each((_, el) => {
        const href = $(el).attr('href') ?? '';
        assert.ok(
          href.startsWith(opts.prefix),
          `${urlPath}: stylesheet href ${href} must start with ${opts.prefix}`,
        );
        assetUrls.add(href);
      });
      $('script[src]').each((_, el) => {
        const src = $(el).attr('src') ?? '';
        assert.ok(
          src.startsWith(opts.prefix),
          `${urlPath}: script src ${src} must start with ${opts.prefix}`,
        );
        assetUrls.add(src);
      });
    }

    // Confirm nested page has highlighted Go code tokens emitted by rehype-highlight.
    const nestedPath = joinPrefix(opts.prefix, '/guides/static-export/');
    const nestedPage = pageByPath.get(nestedPath);
    assert.ok(nestedPage, `Expected nested guide route ${nestedPath} in docs.json`);
    assert.ok(
      nestedPage.$('pre code.language-go .hljs-keyword').length > 0 &&
        nestedPage.$('pre code.language-go .hljs-string').length > 0,
      `${nestedPath} must contain highlighted Go code tokens`,
    );
    assert.ok(
      nestedPage.$('figcaption.code-label, .code-header .code-label').first().text().trim() === 'main.go',
      `${nestedPath} must preserve fenced code title="main.go"`,
    );
    console.log(`PASS [2/5] Direct route renders OK (${docs.length} routes, incl. nested ${nestedPath} + anchors + Go highlights)`);

    // 3. Verify every internal link and fragment anchor resolves.
    assert.ok(internalLinks.length > 0, 'Expected internal links in exported HTML');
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
        assert.equal(res.status, 200, `Broken link from ${from}: ${href} returned ${res.status}`);
        page = parsePage(res.body);
        pageByPath.set(targetPath, page);
      }
      if (hash) {
        assert.ok(page.ids.has(hash), `Broken anchor from ${from}: ${href} missing id="${hash}"`);
      }
      verifiedPaths.add(href);
    }
    console.log(`PASS [3/5] Internal links and anchors verified (${verifiedPaths.size} unique targets)`);

    // 4. Verify all referenced CSS/JS assets exist under the prefix and return valid MIME types.
    assert.ok(assetUrls.size >= 2, `Expected at least CSS and JS assets, found ${assetUrls.size}`);
    for (const assetPath of assetUrls) {
      const res = await rawGet(origin, assetPath);
      assert.equal(res.status, 200, `Asset ${assetPath} returned ${res.status}`);
      assert.ok(res.body.length > 0, `Asset ${assetPath} is empty`);
      const ct = String(res.headers['content-type'] ?? '');
      if (assetPath.endsWith('.css')) {
        assert.match(ct, /^text\/css\b/i, `Asset ${assetPath} expected text/css, got ${ct}`);
      } else if (assetPath.endsWith('.js') || assetPath.endsWith('.mjs')) {
        assert.match(ct, /^(text|application)\/javascript\b/i, `Asset ${assetPath} expected javascript MIME, got ${ct}`);
      }
    }
    console.log(`PASS [4/5] Referenced assets verified (${assetUrls.size} assets)`);

    // 5. Verify unknown routes, outside-mount paths, dotfiles, private paths, malformed URLs, and traversal.
    const mustBe404 = [
      ...(opts.prefix !== '/'
        ? ['/', '/guides/static-export/', opts.prefix.slice(0, -1)]
        : []),
      joinPrefix(opts.prefix, '/does-not-exist/'),
      joinPrefix(opts.prefix, '/does-not-exist'),
      joinPrefix(opts.prefix, '/guides/missing/'),
      joinPrefix(opts.prefix, '/.pbssr-prerender'),
      joinPrefix(opts.prefix, '/server/ssr/entry-server.cjs'),
      joinPrefix(opts.prefix, '/server/ssr/pbssr-manifest.json'),
    ];
    for (const probe of mustBe404) {
      const res = await rawGet(origin, probe);
      assert.equal(res.status, 404, `GET ${probe} expected 404, got ${res.status}`);
    }
    for (const bad of [`${opts.prefix}%E0%A4%A`, `${opts.prefix}a%5Cb`]) {
      const res = await rawGet(origin, bad);
      assert.equal(res.status, 400, `GET ${bad} expected 400, got ${res.status}`);
    }
    for (const traversal of [`${opts.prefix}../main.go`, `${opts.prefix}%2e%2e/main.go`]) {
      const res = await rawGet(origin, traversal);
      assert.ok(res.status === 400 || res.status === 404, `GET ${traversal} expected 400/404, got ${res.status}`);
    }
    const postRes = await rawGet(origin, opts.prefix, 'POST');
    assert.equal(postRes.status, 405, `POST ${opts.prefix} expected 405, got ${postRes.status}`);
    console.log(`PASS [5/5] Unknown routes, outside-prefix paths, dotfiles, private paths, malformed URLs, traversal, and POST rejected`);
  } finally {
    await close();
  }
}

main().catch((err) => {
  console.error(`FAIL: ${err?.stack || err}`);
  process.exit(1);
});
