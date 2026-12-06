import assert from 'node:assert/strict';
import { execFileSync, spawn } from 'node:child_process';
import fs from 'node:fs';
import { createRequire } from 'node:module';
import net from 'node:net';
import os from 'node:os';
import path from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';

const __filename = fileURLToPath(import.meta.url);
const __dirname = path.dirname(__filename);
const exampleDir = path.resolve(__dirname, '..');
const repoRoot = path.resolve(exampleDir, '../../..');

async function loadPlaywright() {
  const require = createRequire(import.meta.url);
  const candidates = [];

  if (process.env.NODE_PATH) {
    for (const entry of process.env.NODE_PATH.split(path.delimiter)) {
      if (entry) {
        candidates.push(path.join(entry, 'playwright'));
      }
    }
  }

  candidates.push('playwright');
  candidates.push(path.join(repoRoot, 'place-app/web/node_modules/playwright'));

  for (const candidate of candidates) {
    try {
      const resolved = require.resolve(candidate);
      const mod = await import(pathToFileURL(resolved).href);
      return mod.default ?? mod;
    } catch {
      // Try next candidate.
    }
  }

  throw new Error(
    [
      'Playwright is not available.',
      'Install playwright, set NODE_PATH to a directory containing playwright,',
      `or install dependencies in ${path.join(repoRoot, 'place-app/web')}.`,
    ].join(' '),
  );
}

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
      const res = await fetch(`${baseUrl}/api/posts`);
      if (res.status === 200) {
        return;
      }
      lastError = new Error(`GET /api/posts returned HTTP ${res.status}`);
    } catch (err) {
      lastError = err;
    }

    await new Promise((resolve) => setTimeout(resolve, 50));
  }

  throw new Error(
    `Timed out waiting for ${baseUrl}/api/posts: ${lastError?.message ?? 'unknown error'}\n${getLogs()}`,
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
  const distBundle = path.join(exampleDir, 'web/dist/server/entry-server.cjs');
  if (!fs.existsSync(distBundle)) {
    throw new Error(
      `Missing built SSR bundle at ${distBundle}. Run "cd web && pnpm run build" first.`,
    );
  }

  const { chromium } = await loadPlaywright();

  let tempDir = null;
  let binPath = process.env.PBSSR_BIN;
  if (!binPath) {
    tempDir = fs.mkdtempSync(path.join(os.tmpdir(), 'pbssr-e2e-'));
    binPath = path.join(tempDir, process.platform === 'win32' ? 'react-vite.exe' : 'react-vite');
    execFileSync('go', ['build', '-o', binPath, '.'], {
      cwd: exampleDir,
      stdio: 'pipe',
    });
  }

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

    // 1. Progressive enhancement (JavaScript disabled)
    {
      const context = await browser.newContext({ javaScriptEnabled: false });
      try {
        const page = await context.newPage();
        const response = await page.goto(`${baseUrl}/`, { waitUntil: 'domcontentloaded' });
        assert.ok(response, 'GET / returned no response');
        assert.equal(response.status(), 200, 'GET / should return HTTP 200');

        const title = await page.title();
        assert.equal(title, 'pbssr + React + Vite', 'SSR document title mismatch');

        const bodyText = await page.locator('main').innerText();
        assert.match(bodyText, /Server-rendered in Goja/);
        assert.match(bodyText, /Hydrated in React 19/);
        assert.match(bodyText, /Built with Vite/);

        const bootstrapRaw = await page.locator('#__PB_SSR_DATA__').textContent();
        assert.ok(bootstrapRaw, 'Expected #__PB_SSR_DATA__ bootstrap script');
        const bootstrapPosts = JSON.parse(bootstrapRaw);
        assert.equal(Array.isArray(bootstrapPosts), true);
        assert.equal(bootstrapPosts.length, 3);
        assert.equal(bootstrapPosts[0].title, 'Server-rendered in Goja');

        console.log('PASS [1/4] Progressive enhancement (JS disabled)');
      } finally {
        await context.close();
      }
    }

    // 2. Stateful hydration (JavaScript enabled)
    {
      const context = await browser.newContext({ javaScriptEnabled: true });
      try {
        const page = await context.newPage();
        const pageErrors = [];
        const consoleErrors = [];
        page.on('pageerror', (err) => pageErrors.push(err.message));
        page.on('console', (msg) => {
          if (msg.type() === 'error') {
            consoleErrors.push(msg.text());
          }
        });

        const response = await page.goto(`${baseUrl}/`, { waitUntil: 'networkidle' });
        assert.ok(response, 'GET / returned no response');
        assert.equal(response.status(), 200);

        const counterButton = page.getByRole('button', { name: /Hydrated clicks:/ });
        await counterButton.waitFor({ state: 'visible' });

        const headState = await page.evaluate(() => ({
          pbssrHeadCount: document.head.querySelectorAll('[data-pbssr-head]').length,
          titleCount: document.head.querySelectorAll('title').length,
          title: document.title,
        }));
        assert.equal(headState.pbssrHeadCount, 0, 'Expected [data-pbssr-head] tags removed after hydration');
        assert.equal(headState.titleCount, 1, 'Expected single <title> element after hydration');
        assert.equal(headState.title, 'pbssr + React + Vite');

        const items = page.locator('ul li');
        assert.equal(await items.count(), 3, 'Expected 3 SSR posts before filtering');

        const filterInput = page.getByLabel('Filter posts');
        await filterInput.fill('React 19');
        assert.equal(await items.count(), 1, 'Expected 1 filtered post matching "React 19"');
        assert.match(await items.first().innerText(), /Hydrated in React 19/);

        await filterInput.fill('');
        assert.equal(await items.count(), 3, 'Expected all 3 posts after clearing filter');

        await counterButton.click();
        await counterButton.click();
        assert.equal((await counterButton.innerText()).trim(), 'Hydrated clicks: 2');
        assert.equal(await items.count(), 3, 'Expected SSR posts to remain rendered after counter clicks');

        assert.deepEqual(pageErrors, [], `Unexpected pageerror(s): ${pageErrors.join('; ')}`);
        assert.deepEqual(consoleErrors, [], `Unexpected console.error(s): ${consoleErrors.join('; ')}`);

        console.log('PASS [2/4] Stateful hydration (JS enabled)');
      } finally {
        await context.close();
      }
    }

    // 3. Bare SPA shell & cache headers
    {
      const shellRes = await fetch(`${baseUrl}/index.html`);
      assert.equal(shellRes.status, 200, 'GET /index.html should return HTTP 200');
      assert.equal(
        shellRes.headers.get('cache-control'),
        'no-cache',
        'GET /index.html should set Cache-Control: no-cache',
      );
      const shellHtml = await shellRes.text();
      assert.equal(
        shellHtml.includes('Server-rendered in Goja'),
        false,
        'GET /index.html should not contain SSR-rendered posts',
      );
      assert.equal(
        shellHtml.includes('__PB_SSR_DATA__'),
        false,
        'GET /index.html should not contain __PB_SSR_DATA__',
      );

      const context = await browser.newContext({ javaScriptEnabled: true });
      try {
        const page = await context.newPage();
        const pageErrors = [];
        const consoleErrors = [];
        page.on('pageerror', (err) => pageErrors.push(err.message));
        page.on('console', (msg) => {
          if (msg.type() === 'error') {
            consoleErrors.push(msg.text());
          }
        });

        await page.goto(`${baseUrl}/index.html`, { waitUntil: 'networkidle' });
        await page.getByRole('heading', { name: 'pbssr + React 19 + Vite' }).waitFor({ state: 'visible' });

        const counterButton = page.getByRole('button', { name: /Hydrated clicks:/ });
        await counterButton.click();
        assert.equal((await counterButton.innerText()).trim(), 'Hydrated clicks: 1');

        assert.deepEqual(pageErrors, [], `Unexpected pageerror(s) on /index.html: ${pageErrors.join('; ')}`);
        assert.deepEqual(consoleErrors, [], `Unexpected console.error(s) on /index.html: ${consoleErrors.join('; ')}`);

        console.log('PASS [3/4] Bare SPA shell & cache headers');
      } finally {
        await context.close();
      }
    }

    // 4. Private server artifacts blocked
    {
      for (const privatePath of ['/server/entry-server.cjs', '/server/pbssr-manifest.json']) {
        const res = await fetch(`${baseUrl}${privatePath}`);
        assert.equal(res.status, 404, `GET ${privatePath} should return HTTP 404`);
      }

      console.log('PASS [4/4] Private server artifacts blocked');
    }
  } finally {
    if (browser) {
      await browser.close();
    }
    await stopProcess(child);
    if (tempDir) {
      fs.rmSync(tempDir, { recursive: true, force: true });
    }
  }
}

main().catch((err) => {
  console.error(`FAIL: ${err?.stack || err}`);
  process.exit(1);
});
