import assert from 'node:assert/strict';
import { chromium } from 'playwright';

const origin = process.argv[2];
assert.ok(origin, 'missing origin');

const cases = [
  {
    name: 'react-combined-raw',
    path: '/render/react?bootstrap=combined',
    items: 20,
    total: 20,
  },
  {
    name: 'plain-paginated-fallback',
    path: '/render-paginated/plain?limit=20&bootstrap=combined',
    items: 20,
    total: 1000,
  },
];

const browser = await chromium.launch();
try {
  for (const current of cases) {
    const page = await browser.newPage();
    const pageErrors = [];
    const consoleErrors = [];
    page.on('pageerror', (error) => pageErrors.push(error.message));
    page.on('console', (message) => {
      if (message.type() === 'error') consoleErrors.push(message.text());
    });

    const response = await page.goto(`${origin}${current.path}`, { waitUntil: 'load' });
    assert.equal(response?.status(), 200, `${current.name}: status`);
    const headers = await response.allHeaders();
    assert.match(headers['content-security-policy'] ?? '', /script-src 'self' 'nonce-pbssr-bootstrap-browser'/, `${current.name}: CSP`);
    await page.waitForFunction(() => window.__HYDRATION_DONE__ === true);

    const result = await page.evaluate(() => ({
      error: window.__HYDRATION_ERROR__ ?? null,
      mountResult: window.__MOUNT_RESULT__ ?? null,
      hydrated: window.__HYDRATED__ ?? null,
    }));
    assert.equal(result.error, null, `${current.name}: hydration error: ${result.error}`);
    assert.equal(result.mountResult, 'hydrated', `${current.name}: mount result`);
    assert.ok(result.hydrated, `${current.name}: missing hydration result`);

    const hydrated = result.hydrated;
    assert.equal(hydrated.items, current.items, `${current.name}: item count`);
    assert.equal(hydrated.total, current.total, `${current.name}: total`);
    assert.equal(hydrated.scriptId, '__PB_SSR_DATA__', `${current.name}: script id`);
    assert.equal(hydrated.scriptType, 'application/json', `${current.name}: script type`);
    assert.equal(hydrated.bootstrapScriptCount, 1, `${current.name}: one payload script`);
    assert.equal(hydrated.bodyImages, 0, `${current.name}: escaped script context`);
    assert.equal(hydrated.preparedItems, current.items, `${current.name}: prepared count`);
    assert.match(hydrated.generatedAt ?? '', /東京/, `${current.name}: Unicode generatedAt`);
    assert.match(hydrated.firstTitle ?? '', /<Gear> &/, `${current.name}: escaped title`);

    await page.locator('main').click();
    await page.locator('main').click();
    const clicks = await page.evaluate(() => ({
      count: document.querySelector('main')?.getAttribute('data-clicks') ?? null,
      preserved: window.__PB_SSR_MAIN__ === document.querySelector('main'),
    }));
    assert.equal(clicks.count, '2', `${current.name}: hydrated click`);
    assert.equal(clicks.preserved, true, `${current.name}: root preserved`);
    assert.deepEqual(pageErrors, [], `${current.name}: page errors: ${pageErrors.join('; ')}`);
    assert.deepEqual(consoleErrors, [], `${current.name}: console errors: ${consoleErrors.join('; ')}`);
    console.log(`PASS: ${current.name} browser hydration in Chromium ${browser.version()}`);
    await page.close();
  }
} finally {
  await browser.close();
}
