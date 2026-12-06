import assert from 'node:assert/strict';
import { execFileSync, spawn } from 'node:child_process';
import fs from 'node:fs';
import { createRequire } from 'node:module';
import net from 'node:net';
import os from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const exampleDir = fileURLToPath(new URL('../', import.meta.url));
const require = createRequire(new URL('../web/package.json', import.meta.url));
const { chromium } = require('playwright');

function getFreePort() {
  return new Promise((resolve, reject) => {
    const server = net.createServer();
    server.unref();
    server.on('error', reject);
    server.listen(0, '127.0.0.1', () => {
      const address = server.address();
      if (!address || typeof address === 'string') {
        server.close(() => reject(new Error('Failed to resolve ephemeral port')));
        return;
      }
      const { port } = address;
      server.close((err) => {
        if (err) reject(err);
        else resolve(port);
      });
    });
  });
}

async function waitForServer(baseUrl, child, getLogs) {
  const deadline = Date.now() + 10_000;
  let lastError = null;

  while (Date.now() < deadline) {
    if (child.exitCode !== null) {
      throw new Error(
        `Go server exited early with code ${child.exitCode}.\n${getLogs()}`,
      );
    }

    try {
      const res = await fetch(`${baseUrl}/api/notes`);
      if (res.status === 200) {
        return;
      }
      lastError = new Error(`GET /api/notes returned HTTP ${res.status}`);
    } catch (err) {
      lastError = err;
    }

    await new Promise((resolve) => setTimeout(resolve, 50));
  }

  throw new Error(
    `Timed out waiting for ${baseUrl}/api/notes: ${lastError?.message ?? 'unknown error'}\n${getLogs()}`,
  );
}

async function stopProcess(child) {
  if (!child || child.exitCode !== null) {
    return;
  }

  child.kill('SIGTERM');
  const exited = await Promise.race([
    new Promise((resolve) => child.once('exit', () => resolve(true))),
    new Promise((resolve) => setTimeout(() => resolve(false), 3_000)),
  ]);

  if (!exited && child.exitCode === null) {
    child.kill('SIGKILL');
    await new Promise((resolve) => child.once('exit', resolve));
  }
}

async function main() {
  assert.ok(fs.existsSync(path.join(exampleDir, 'web/dist/server/entry-server.cjs')), 'Run make build first');
  const tempDir = fs.mkdtempSync(path.join(os.tmpdir(), 'pbssr-tanstack-'));
  const binary = path.join(tempDir, process.platform === 'win32' ? 'server.exe' : 'server');
  execFileSync('go', ['build', '-o', binary, '.'], { cwd: exampleDir, stdio: 'pipe' });
  const port = await getFreePort();
  const addr = `127.0.0.1:${port}`;
  const baseUrl = `http://${addr}`;
  const logs = [];
  const child = spawn(binary, ['-addr', addr, '-origin', baseUrl], { cwd: exampleDir, stdio: ['ignore', 'pipe', 'pipe'] });
  child.stdout.on('data', (chunk) => logs.push(chunk.toString()));
  child.stderr.on('data', (chunk) => logs.push(chunk.toString()));
  let browser;
  try {
    await waitForServer(baseUrl, child, () => logs.join(''));
    browser = await chromium.launch();

    const noJs = await browser.newContext({ javaScriptEnabled: false });
    try {
      const page = await noJs.newPage();
      const response = await page.goto(`${baseUrl}/notes/1`);
      assert.equal(response.status(), 200);
      assert.equal(await page.title(), 'Walk to the river | PBSSR');
      assert.match(await page.locator('article').innerText(), /Take the footbridge beside the market/);
      assert.equal(await page.locator('button').innerText(), 'Clicks: 0');
      assert.match(await page.locator('main').evaluate((el) => getComputedStyle(el).maxWidth), /640px/);
      console.log('PASS: Goja full-document SSR and built CSS with JavaScript disabled');
    } finally { await noJs.close(); }

    for (const { label, skew } of [
      { label: 'aligned clocks', skew: 0 },
      { label: 'browser ten minutes ahead', skew: 600_000 },
      { label: 'browser ten minutes behind', skew: -600_000 },
    ]) {
      const context = await browser.newContext();
      try {
        await context.addInitScript((skew) => {
          // Change the clock without changing browser timers.
          const originalNow = Date.now;
          Date.now = () => originalNow() + skew;
          localStorage.setItem('pbssr.clicks', '7');
        }, skew);
        const page = await context.newPage();
        const errors = [];
        const reads = [];
        page.on('pageerror', (error) => errors.push(error.message));
        page.on('console', (message) => { if (message.type() === 'error') errors.push(message.text()); });
        page.on('request', (request) => { if (request.url().includes('/api/notes')) reads.push(request.url()); });
        const response = await page.goto(`${baseUrl}/notes/1`, { waitUntil: 'networkidle' });
        const html = await response.text();
        assert.ok(!html.includes('PBSSR_EXCLUDED_QUERY_SENTINEL'), 'Excluded Query data must not enter the HTML');
        const serverTime = html.match(/<time>([^<]+)<\/time>/)?.[1];
        await page.waitForFunction(() => document.documentElement.dataset.mounted === 'true' && !window.$_TSR);
        await page.getByRole('button', { name: 'Clicks: 7', exact: true }).waitFor();
        assert.deepEqual(reads, [], `SSR hydration must not refetch with ${label}`);
        assert.equal(await page.locator('time').textContent(), serverTime);
        const persisted = await page.evaluate(() => localStorage.getItem('pbssr.notes.v1'));
        assert.ok(!persisted.includes('PBSSR_EXCLUDED_QUERY_SENTINEL'));
        await page.getByRole('button', { name: 'Clicks: 7', exact: true }).click();
        assert.equal(await page.locator('button').innerText(), 'Clicks: 8');
        assert.equal(await page.locator('head title').count(), 1);
        assert.equal(await page.locator('head meta[name="viewport"]').count(), 1);
        console.log(`PASS: official Query hydration with ${label}, filtered data, and post-commit storage`);

        await page.getByRole('link', { name: 'All notes', exact: true }).click();
        await page.getByRole('heading', { name: 'Field notes', exact: true }).waitFor();
        await page.getByRole('link', { name: 'Market shortcut', exact: true }).click();
        await page.getByRole('heading', { name: 'Market shortcut', exact: true }).waitFor();
        assert.equal(await page.title(), 'Market shortcut | PBSSR');
        assert.equal(reads.length, 2, 'Client navigation should fetch the list and second note');
        assert.deepEqual(errors, []);
        console.log('PASS: client navigation updates data and document metadata');
      } finally { await context.close(); }
    }

    const fallback = await browser.newContext();
    try {
      const page = await fallback.newPage();
      const errors = [];
      page.on('pageerror', (error) => errors.push(error.message));
      page.on('console', (message) => { if (message.type() === 'error') errors.push(message.text()); });
      // Old page metadata must disappear even when it is not in a selector allowlist.
      await page.route(`${baseUrl}/notes/1?headOnly=1`, async (route) => {
        const response = await route.fetch();
        const html = await response.text();
        await route.fulfill({ response, body: html.replace('</head>', '<meta data-stale-head name="previous-page" content="old"><meta data-stale-head property="og:title" content="Old page"><link data-stale-head rel="canonical" href="https://old.example/"></head>') });
      });
      const response = await page.goto(`${baseUrl}/notes/1?headOnly=1`, { waitUntil: 'networkidle' });
      const metadataHtml = await response.text();
      assert.ok(metadataHtml.includes('<div id="root"></div>'));
      assert.ok(!metadataHtml.includes('$_TSR'));
      await page.getByRole('heading', { name: 'Walk to the river', exact: true }).waitFor();
      assert.equal(await page.locator('head title').count(), 1);
      assert.equal(await page.locator('head meta[name="description"]').count(), 1);
      assert.equal(await page.locator('head [data-stale-head]').count(), 0, 'A shell mount must replace stale head metadata without a manual selector list');
      await page.waitForFunction(() => Boolean(localStorage.getItem('pbssr.notes.v1')));
      const shellResponse = await fetch(`${baseUrl}/index.html`);
      const shell = await shellResponse.text();
      assert.equal(shellResponse.headers.get('cache-control'), 'no-cache');
      assert.ok(!shell.includes('$_TSR'));
      assert.ok(!shell.includes('Walk to the river'));
      await page.route('**/api/notes**', (route) => route.abort());
      await page.route(`${baseUrl}/notes/1`, (route) => route.fulfill({ contentType: 'text/html', body: shell }));
      await page.goto(`${baseUrl}/notes/1`, { waitUntil: 'networkidle' });
      await page.getByRole('heading', { name: 'Walk to the river', exact: true }).waitFor();
      assert.equal(await page.title(), 'Walk to the river | PBSSR');
      assert.equal(await page.locator('head meta[name="robots"]').count(), 0, 'The bare shell noindex metadata must be replaced');
      assert.match(await page.locator('main').evaluate((el) => getComputedStyle(el).maxWidth), /640px/, 'React must retain the Vite stylesheet when mounting the document');
      assert.deepEqual(errors, [], 'The cached note should load without making a blocked API request');
      console.log('PASS: metadata-only mount and cached shell mount with API access blocked');
    } finally { await fallback.close(); }
  } finally {
    if (browser) await browser.close();
    await stopProcess(child);
    fs.rmSync(tempDir, { recursive: true, force: true });
  }
}

main().catch((error) => { console.error(error); process.exitCode = 1; });
