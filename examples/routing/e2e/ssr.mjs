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
      throw new Error(`Go server exited early with code ${child.exitCode}.\n${getLogs()}`);
    }

    try {
      const res = await fetch(`${baseUrl}/api/todos`);
      if (res.status === 200) return;
      lastError = new Error(`GET /api/todos returned HTTP ${res.status}`);
    } catch (err) {
      lastError = err;
    }

    await new Promise((resolve) => setTimeout(resolve, 50));
  }

  throw new Error(
    `Timed out waiting for ${baseUrl}/api/todos: ${lastError?.message ?? 'unknown error'}\n${getLogs()}`,
  );
}

async function stopProcess(child) {
  if (!child || child.exitCode !== null) return;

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
  const distBundle = path.join(exampleDir, 'web/dist/server/ssr/entry-server.cjs');
  if (!fs.existsSync(distBundle)) {
    throw new Error(
      `Missing built SSR bundle at ${distBundle}. Run "cd web && pnpm run build" first.`,
    );
  }

  const tempDir = fs.mkdtempSync(path.join(os.tmpdir(), 'pbssr-routing-e2e-'));
  const binPath = path.join(tempDir, process.platform === 'win32' ? 'routing.exe' : 'routing');
  execFileSync('go', ['build', '-o', binPath, '.'], {
    cwd: exampleDir,
    stdio: 'pipe',
  });

  const port = await getFreePort();
  const addr = `127.0.0.1:${port}`;
  const baseUrl = `http://${addr}`;

  const logs = [];
  const child = spawn(binPath, ['-addr', addr, '-origin', baseUrl], {
    cwd: exampleDir,
    stdio: ['ignore', 'pipe', 'pipe'],
  });
  child.stdout?.on('data', (chunk) => logs.push(chunk.toString()));
  child.stderr?.on('data', (chunk) => logs.push(chunk.toString()));
  const getLogs = () => logs.join('').trim();

  let browser = null;

  try {
    await waitForServer(baseUrl, child, getLogs);
    browser = await chromium.launch({ headless: true });

    // 1. SSR documents for each route, including 404, with JavaScript disabled.
    {
      const context = await browser.newContext({ javaScriptEnabled: false });
      try {
        const page = await context.newPage();

        const list = await page.goto(`${baseUrl}/`, { waitUntil: 'domcontentloaded' });
        assert.equal(list?.status(), 200, 'GET / should return HTTP 200');
        assert.equal(await page.title(), 'Todos');
        assert.equal(await page.locator('ul li').count(), 3);
        assert.match(await page.locator('main').innerText(), /Read the quickstart/);

        const detail = await page.goto(`${baseUrl}/todos/2`, { waitUntil: 'domcontentloaded' });
        assert.equal(detail?.status(), 200, 'GET /todos/2 should return HTTP 200');
        assert.equal(await page.title(), 'Add a second page');
        assert.match(await page.locator('main').innerText(), /Status: Open/);

        const missing = await page.goto(`${baseUrl}/todos/999`, { waitUntil: 'domcontentloaded' });
        assert.equal(missing?.status(), 404, 'GET /todos/999 should return HTTP 404');
        assert.equal(await page.title(), 'Not found');
        assert.match(await page.locator('main').innerText(), /That todo does not exist/);

        console.log('PASS [1/3] SSR route content, titles, and 404 status (JS disabled)');
      } finally {
        await context.close();
      }
    }

    // 2. Hydration and client navigation.
    {
      const context = await browser.newContext({ javaScriptEnabled: true });
      try {
        const page = await context.newPage();
        const pageErrors = [];
        const consoleErrors = [];
        const apiRequests = [];
        page.on('pageerror', (err) => pageErrors.push(err.message));
        page.on('console', (msg) => {
          if (msg.type() === 'error') consoleErrors.push(msg.text());
        });
        page.on('request', (request) => {
          const url = new URL(request.url());
          if (url.pathname.startsWith('/api/todos')) apiRequests.push(url.pathname);
        });

        const response = await page.goto(`${baseUrl}/`, { waitUntil: 'networkidle' });
        assert.equal(response?.status(), 200);
        assert.equal(await page.title(), 'Todos');
        const headState = await page.evaluate(() => ({
          serverHeadCount: document.head.querySelectorAll('[data-pbssr-head]').length,
          titleCount: document.querySelectorAll('title').length,
        }));
        assert.equal(headState.serverHeadCount, 0, 'server head marker should be removed on mount');
        assert.equal(headState.titleCount, 1, 'expected one title after hydration');

        await page.evaluate(() => {
          window.__clientMarker = 'kept';
        });
        assert.deepEqual(apiRequests, [], 'initial hydration should reuse bootstrap data');

        await page.getByRole('link', { name: 'Add a second page' }).click();
        await page.getByRole('heading', { name: 'Add a second page' }).waitFor();
        assert.equal(await page.title(), 'Add a second page');
        assert.equal(new URL(page.url()).pathname, '/todos/2');
        assert.equal(await page.evaluate(() => window.__clientMarker), 'kept');
        assert.deepEqual(apiRequests, ['/api/todos/2']);

        await page.getByRole('link', { name: 'All todos' }).click();
        await page.getByRole('heading', { name: 'Todos' }).waitFor();
        assert.equal(await page.title(), 'Todos');
        assert.equal(new URL(page.url()).pathname, '/');
        assert.equal(await page.locator('ul li').count(), 3);
        assert.equal(await page.evaluate(() => window.__clientMarker), 'kept');
        assert.deepEqual(apiRequests, ['/api/todos/2', '/api/todos']);

        await page.goBack();
        await page.getByRole('heading', { name: 'Add a second page' }).waitFor();
        assert.equal(await page.title(), 'Add a second page');
        assert.equal(new URL(page.url()).pathname, '/todos/2');

        assert.deepEqual(pageErrors, [], `Unexpected pageerror(s): ${pageErrors.join('; ')}`);
        assert.deepEqual(consoleErrors, [], `Unexpected console.error(s): ${consoleErrors.join('; ')}`);

        console.log('PASS [2/3] Hydration, client navigation, and back navigation');
      } finally {
        await context.close();
      }
    }

    // 3. Private server artifacts remain blocked.
    {
      for (const privatePath of ['/server/entry-server.cjs', '/server/ssr/entry-server.cjs', '/server/ssr/pbssr-manifest.json', '/server/email/entry-email.cjs', '/server/email/pbssr-manifest.json']) {
        const res = await fetch(`${baseUrl}${privatePath}`);
        assert.equal(res.status, 404, `GET ${privatePath} should return HTTP 404`);
      }
      console.log('PASS [3/3] Private server artifacts blocked');
    }
  } finally {
    if (browser) await browser.close();
    await stopProcess(child);
    fs.rmSync(tempDir, { recursive: true, force: true });
  }
}

main().catch((err) => {
  console.error(`FAIL: ${err?.stack || err}`);
  process.exit(1);
});
