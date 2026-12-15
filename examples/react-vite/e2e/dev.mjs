import assert from 'node:assert/strict';
import { execFileSync, spawn } from 'node:child_process';
import fs from 'node:fs';
import { createRequire } from 'node:module';
import net from 'node:net';
import os from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const exampleDir = fileURLToPath(new URL('../', import.meta.url));
const webDir = path.join(exampleDir, 'web');
const require = createRequire(new URL('../web/package.json', import.meta.url));
const { chromium } = require('playwright');

function freePort() {
  return new Promise((resolve, reject) => {
    const server = net.createServer();
    server.unref();
    server.on('error', reject);
    server.listen(0, '127.0.0.1', () => {
      const address = server.address();
      if (!address || typeof address === 'string') {
        server.close(() => reject(new Error('failed to resolve ephemeral port')));
        return;
      }
      const { port } = address;
      server.close((err) => (err ? reject(err) : resolve(port)));
    });
  });
}

function capture(child, logs, label) {
  const append = (chunk) => logs.push(`[${label}] ${chunk.toString()}`);
  child.stdout?.on('data', append);
  child.stderr?.on('data', append);
}

async function waitForURL(url, child, logs) {
  const deadline = Date.now() + 120_000;
  let lastError;
  while (Date.now() < deadline) {
    if (child.exitCode !== null) {
      throw new Error(`process exited with ${child.exitCode} while waiting for ${url}\n${logs.join('')}`);
    }
    try {
      const response = await fetch(url, { headers: { Accept: '*/*' } });
      if (response.ok) return;
      lastError = new Error(`${url} returned HTTP ${response.status}`);
    } catch (err) {
      lastError = err;
    }
    await new Promise((resolve) => setTimeout(resolve, 100));
  }
  throw new Error(`timed out waiting for ${url}: ${lastError?.message ?? 'unknown error'}\n${logs.join('')}`);
}

async function stop(child) {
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
  const tempDir = fs.mkdtempSync(path.join(os.tmpdir(), 'pbssr-react-dev-'));
  const logs = [];
  let backend;
  let vite;
  let browser;

  try {
    const backendPort = await freePort();
    const vitePort = await freePort();
    const backendURL = `http://127.0.0.1:${backendPort}`;
    const viteURL = `http://127.0.0.1:${vitePort}`;
    const env = {
      ...process.env,
      PBSSR_DEV_API_TARGET: backendURL,
    };

    const binary = path.join(tempDir, process.platform === 'win32' ? 'react-vite.exe' : 'react-vite');
    execFileSync('go', ['build', '-o', binary, '.'], { cwd: exampleDir, stdio: 'pipe' });
    backend = spawn(binary, ['-addr', `127.0.0.1:${backendPort}`, '-origin', viteURL, '-dev'], {
      cwd: exampleDir,
      stdio: ['ignore', 'pipe', 'pipe'],
    });
    capture(backend, logs, 'server');

    vite = spawn(path.join(webDir, 'node_modules/.bin/vite'), [
      '--host', '127.0.0.1',
      '--port', String(vitePort),
      '--strictPort',
    ], { cwd: webDir, env, stdio: ['ignore', 'pipe', 'pipe'] });
    capture(vite, logs, 'vite');

    await waitForURL(`${backendURL}/api/posts`, backend, logs);
    await waitForURL(`${viteURL}/@vite/client`, vite, logs);

    // 1. Dev SSR HTML carries Vite dev assets, SSR content, and the app title.
    const devResponse = await fetch(`${viteURL}/`, { headers: { Accept: 'text/html' } });
    const devHTML = await devResponse.text();
    assert.equal(devResponse.status, 200, 'dev SSR / status');
    assert.match(devHTML, /\/@vite\/client/, 'dev SSR HTML missing Vite client');
    assert.match(devHTML, /\/src\/main\.tsx/, 'dev SSR HTML missing app entry');
    assert.match(devHTML, /<title[^>]*>pbssr \+ React \+ Vite<\/title>/);
    assert.match(devHTML, /Server-rendered in Goja/);
    assert.match(devHTML, /id="__PB_SSR_DATA__"/);
    assert.doesNotMatch(devHTML, /\/assets\/index-[A-Za-z0-9_-]+\.js/, 'dev SSR HTML referenced a production asset');

    // 2. The empty-root shell keeps app branding and dev assets without SSR markup.
    const shellResponse = await fetch(`${viteURL}/index.html`, { headers: { Accept: 'text/html' } });
    const shellHTML = await shellResponse.text();
    assert.equal(shellResponse.status, 200, 'dev /index.html status');
    assert.match(shellHTML, /<title[^>]*>pbssr \+ React \+ Vite<\/title>/);
    assert.match(shellHTML, /<div id="root"><\/div>/);
    assert.match(shellHTML, /\/@vite\/client/);
    assert.match(shellHTML, /\/src\/main\.tsx/);
    assert.doesNotMatch(shellHTML, /Server-rendered in Goja/);
    assert.doesNotMatch(shellHTML, /__PB_SSR_DATA__/);

    // 3. Browser hydration loads dev modules and keeps interactive state working.
    browser = await chromium.launch({ headless: true });
    const context = await browser.newContext();
    const page = await context.newPage();
    const errors = [];
    const loadedDevAssets = new Set();
    page.on('pageerror', (err) => errors.push(err.message));
    page.on('console', (msg) => {
      if (msg.type() === 'error') errors.push(msg.text());
    });
    page.on('response', (response) => {
      const url = new URL(response.url());
      if (response.status() === 200 && (url.pathname === '/@vite/client' || url.pathname === '/src/main.tsx')) {
        loadedDevAssets.add(url.pathname);
      }
    });

    const navResponse = await page.goto(`${viteURL}/`, { waitUntil: 'networkidle' });
    assert.equal(navResponse?.status(), 200);
    assert.equal(await page.title(), 'pbssr + React + Vite');
    await page.getByRole('heading', { name: 'pbssr + React 19 + Vite' }).waitFor();
    const counter = page.getByRole('button', { name: /Hydrated clicks:/ });
    await counter.click();
    assert.equal((await counter.innerText()).trim(), 'Hydrated clicks: 1');
    const filter = page.getByLabel('Filter posts');
    await filter.fill('React 19');
    assert.equal(await page.locator('ul li').count(), 1);
    await filter.fill('');
    assert.equal(await page.locator('ul li').count(), 3);
    assert.deepEqual([...loadedDevAssets].sort(), ['/@vite/client', '/src/main.tsx']);
    assert.deepEqual(errors, [], `dev browser errors: ${errors.join('; ')}`);

    // 4. The bare dev shell also hydrates and keeps the app title.
    const shellContext = await browser.newContext();
    const shellPage = await shellContext.newPage();
    const shellErrors = [];
    shellPage.on('pageerror', (err) => shellErrors.push(err.message));
    shellPage.on('console', (msg) => {
      if (msg.type() === 'error') shellErrors.push(msg.text());
    });
    const shellNav = await shellPage.goto(`${viteURL}/index.html`, { waitUntil: 'networkidle' });
    assert.equal(shellNav?.status(), 200);
    assert.equal(await shellPage.title(), 'pbssr + React + Vite');
    await shellPage.getByRole('heading', { name: 'pbssr + React 19 + Vite' }).waitFor();
    const shellCounter = shellPage.getByRole('button', { name: /Hydrated clicks:/ });
    await shellCounter.click();
    assert.equal((await shellCounter.innerText()).trim(), 'Hydrated clicks: 1');
    assert.deepEqual(shellErrors, [], `dev shell browser errors: ${shellErrors.join('; ')}`);
    await shellContext.close();

    console.log('PASS: pbssr react-vite dev SSR assets, shell, and browser hydration');
  } finally {
    await browser?.close();
    await stop(vite);
    await stop(backend);
    fs.rmSync(tempDir, { recursive: true, force: true });
  }
}

main().catch((err) => {
  console.error(`FAIL: ${err?.stack || err}`);
  process.exitCode = 1;
});
