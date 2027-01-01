import assert from 'node:assert/strict';
import fs from 'node:fs';
import http from 'node:http';
import path from 'node:path';

const MIME_TYPES = {
  '.css': 'text/css; charset=utf-8',
  '.html': 'text/html; charset=utf-8',
  '.ico': 'image/x-icon',
  '.js': 'text/javascript; charset=utf-8',
  '.json': 'application/json; charset=utf-8',
  '.map': 'application/json; charset=utf-8',
  '.mjs': 'text/javascript; charset=utf-8',
  '.png': 'image/png',
  '.svg': 'image/svg+xml',
  '.txt': 'text/plain; charset=utf-8',
  '.woff2': 'font/woff2',
};

function parseArgs(argv) {
  const opts = {
    dir: 'out',
    prefix: '/pbssr/',
    docs: 'web/src/content/docs.json',
  };
  for (let i = 0; i < argv.length; i += 1) {
    const arg = argv[i];
    if (arg === '--dir' && argv[i + 1]) {
      opts.dir = argv[++i];
    } else if (arg === '--prefix' && argv[i + 1]) {
      opts.prefix = argv[++i];
    } else if (arg === '--docs' && argv[i + 1]) {
      opts.docs = argv[++i];
    } else {
      throw new Error(`Unknown argument: ${arg}`);
    }
  }
  if (!opts.prefix.startsWith('/')) opts.prefix = `/${opts.prefix}`;
  if (!opts.prefix.endsWith('/')) opts.prefix = `${opts.prefix}/`;
  return opts;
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

function decodeHtmlAttr(value) {
  return value
    .replaceAll('&amp;', '&')
    .replaceAll('&quot;', '"')
    .replaceAll('&#39;', "'")
    .replaceAll('&lt;', '<')
    .replaceAll('&gt;', '>');
}

function extractAttrs(html, tagName, attrName) {
  const results = [];
  const tagRe = new RegExp(`<${tagName}\\b([^>]*)>`, 'gi');
  const attrRe = new RegExp(`\\b${attrName}\\s*=\\s*(?:"([^"]*)"|'([^']*)')`, 'i');
  let match;
  while ((match = tagRe.exec(html)) !== null) {
    const attrs = match[1] ?? '';
    const attrMatch = attrRe.exec(attrs);
    if (attrMatch) {
      results.push({ attrs, value: decodeHtmlAttr(attrMatch[1] ?? attrMatch[2] ?? '') });
    }
  }
  return results;
}

function extractIds(html) {
  const ids = new Set();
  const re = /\bid\s*=\s*(?:"([^"]+)"|'([^']+)')/gi;
  let match;
  while ((match = re.exec(html)) !== null) {
    ids.add(decodeHtmlAttr(match[1] ?? match[2] ?? ''));
  }
  return ids;
}

function startStaticServer(rootDir, prefix) {
  const resolvedRoot = path.resolve(rootDir);

  const server = http.createServer((req, res) => {
    const method = req.method ?? 'GET';
    if (method !== 'GET' && method !== 'HEAD') {
      res.writeHead(405, { 'Content-Type': 'text/plain; charset=utf-8' });
      res.end('Method Not Allowed');
      return;
    }

    const rawUrl = req.url ?? '/';
    const qIndex = rawUrl.indexOf('?');
    const rawPathname = qIndex >= 0 ? rawUrl.slice(0, qIndex) : rawUrl;
    let pathname;
    try {
      pathname = decodeURIComponent(rawPathname);
    } catch {
      res.writeHead(400, { 'Content-Type': 'text/plain; charset=utf-8' });
      res.end('Bad Request');
      return;
    }

    if (pathname.includes('\0') || pathname.includes('\\')) {
      res.writeHead(400, { 'Content-Type': 'text/plain; charset=utf-8' });
      res.end('Bad Request');
      return;
    }

    if (!pathname.startsWith(prefix)) {
      res.writeHead(404, { 'Content-Type': 'text/plain; charset=utf-8' });
      res.end('Not Found');
      return;
    }

    const relativeRaw = pathname.slice(prefix.length);
    const segments = relativeRaw.split('/');
    if (segments.some((seg) => seg === '..')) {
      res.writeHead(404, { 'Content-Type': 'text/plain; charset=utf-8' });
      res.end('Not Found');
      return;
    }

    const isDirRequest = relativeRaw === '' || relativeRaw.endsWith('/');
    const targetRel = isDirRequest ? `${relativeRaw}index.html` : relativeRaw;
    const candidate = path.resolve(resolvedRoot, targetRel);
    if (candidate !== resolvedRoot && !candidate.startsWith(resolvedRoot + path.sep)) {
      res.writeHead(404, { 'Content-Type': 'text/plain; charset=utf-8' });
      res.end('Not Found');
      return;
    }

    let stat;
    try {
      stat = fs.statSync(candidate);
    } catch {
      res.writeHead(404, { 'Content-Type': 'text/plain; charset=utf-8' });
      res.end('Not Found');
      return;
    }

    if (!stat.isFile()) {
      res.writeHead(404, { 'Content-Type': 'text/plain; charset=utf-8' });
      res.end('Not Found');
      return;
    }

    const ext = path.extname(candidate).toLowerCase();
    const contentType = MIME_TYPES[ext] ?? 'application/octet-stream';
    res.writeHead(200, { 'Content-Type': contentType, 'Content-Length': stat.size });
    if (method === 'HEAD') {
      res.end();
      return;
    }
    fs.createReadStream(candidate).pipe(res);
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
        server,
        origin: `http://127.0.0.1:${address.port}`,
        close: () => new Promise((done) => server.close(() => done())),
      });
    });
  });
}

function rawGet(origin, rawPath) {
  return new Promise((resolve, reject) => {
    const req = http.request(
      { host: '127.0.0.1', port: Number(new URL(origin).port), path: rawPath, method: 'GET' },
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

async function main() {
  const opts = parseArgs(process.argv.slice(2));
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
    // 2. Fetch every documented route directly and inspect HTML.
    const pageHtmlByPath = new Map();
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
      const titleMatch = /<title\b[^>]*>([^<]+)<\/title>/i.exec(res.body);
      assert.ok(titleMatch && titleMatch[1].trim(), `${urlPath} must include a non-empty <title>`);
      assert.ok(titleMatch[1].includes(doc.title), `${urlPath} <title> "${titleMatch[1]}" must contain "${doc.title}"`);
      assert.ok(res.body.includes('class="heading-anchor"'), `${urlPath} must contain heading anchors`);
      pageHtmlByPath.set(urlPath, { html: res.body, ids: extractIds(res.body) });

      for (const anchor of extractAttrs(res.body, 'a', 'href')) {
        if (anchor.value.startsWith(opts.prefix) || anchor.value.startsWith('#')) {
          internalLinks.push({ from: urlPath, href: anchor.value });
        } else if (anchor.value.startsWith('/')) {
          assert.fail(`${urlPath}: root-relative link ${anchor.value} must start with ${opts.prefix}`);
        }
      }
      for (const link of extractAttrs(res.body, 'link', 'href')) {
        if (/\brel\s*=\s*(?:"stylesheet"|'stylesheet'|stylesheet)/i.test(link.attrs)) {
          assert.ok(
            link.value.startsWith(opts.prefix),
            `${urlPath}: stylesheet href ${link.value} must start with ${opts.prefix}`,
          );
          assetUrls.add(link.value);
        }
      }
      for (const script of extractAttrs(res.body, 'script', 'src')) {
        assert.ok(
          script.value.startsWith(opts.prefix),
          `${urlPath}: script src ${script.value} must start with ${opts.prefix}`,
        );
        assetUrls.add(script.value);
      }
    }

    // Confirm nested page has highlighted Go code tokens.
    const nestedPath = joinPrefix(opts.prefix, '/guides/static-export/');
    const nestedPage = pageHtmlByPath.get(nestedPath);
    assert.ok(nestedPage, `Expected nested guide route ${nestedPath} in docs.json`);
    assert.ok(
      nestedPage.html.includes('tok-kw') && nestedPage.html.includes('tok-str'),
      `${nestedPath} must contain highlighted Go code tokens`,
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
      let page = pageHtmlByPath.get(targetPath);
      if (!page) {
        const res = await rawGet(origin, targetPath);
        assert.equal(res.status, 200, `Broken link from ${from}: ${href} returned ${res.status}`);
        page = { html: res.body, ids: extractIds(res.body) };
        pageHtmlByPath.set(targetPath, page);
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

    // 5. Verify unknown routes, unprefixed routes, private paths, and traversal return 404/400.
    const mustBe404 = [
      '/',
      '/guides/static-export/',
      joinPrefix(opts.prefix, '/does-not-exist/'),
      joinPrefix(opts.prefix, '/does-not-exist'),
      joinPrefix(opts.prefix, '/guides/missing/'),
      joinPrefix(opts.prefix, '/server/ssr/entry-server.cjs'),
      joinPrefix(opts.prefix, '/server/ssr/pbssr-manifest.json'),
    ];
    for (const probe of mustBe404) {
      const res = await rawGet(origin, probe);
      assert.equal(res.status, 404, `GET ${probe} expected 404, got ${res.status}`);
    }
    for (const traversal of [`${opts.prefix}../main.go`, `${opts.prefix}%2e%2e/main.go`]) {
      const res = await rawGet(origin, traversal);
      assert.ok(res.status === 400 || res.status === 404, `GET ${traversal} expected 400/404, got ${res.status}`);
    }
    console.log(`PASS [5/5] Unknown routes, outside-prefix paths, private paths, and traversal rejected`);
  } finally {
    await close();
  }
}

main().catch((err) => {
  console.error(`FAIL: ${err?.stack || err}`);
  process.exit(1);
});
