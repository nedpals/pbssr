import assert from 'node:assert/strict';
import { chromium } from 'playwright';

const cases = [
  {
    name: 'svelte',
    url: process.argv[2],
    path: '/',
    title: 'Browser inside Goja',
    asyncContent: null,
    nonce: 'pbssr-svelte-nonce',
    color: 'rgb(12, 34, 56)',
    buttonColor: 'rgb(200, 100, 50)',
    solidHydration: false,
  },
  {
    name: 'svelte',
    url: process.argv[2],
    path: '/async',
    title: 'Browser async inside Goja',
    asyncContent: 'async data for Browser',
    nonce: 'pbssr-svelte-nonce',
    color: 'rgb(12, 34, 56)',
    buttonColor: 'rgb(200, 100, 50)',
    solidHydration: false,
  },
  {
    name: 'solid',
    url: process.argv[3],
    path: '/',
    title: 'Browser inside Goja',
    asyncContent: null,
    nonce: 'pbssr-solid-nonce',
    color: 'rgb(70, 80, 90)',
    buttonColor: 'rgb(30, 120, 200)',
    solidHydration: true,
  },
  {
    name: 'solid',
    url: process.argv[3],
    path: '/async',
    title: 'Browser async inside Goja',
    asyncContent: 'async data for Browser',
    nonce: 'pbssr-solid-nonce',
    color: 'rgb(70, 80, 90)',
    buttonColor: 'rgb(30, 120, 200)',
    solidHydration: true,
  },
  {
    name: 'solid',
    url: process.argv[3],
    path: '/stream',
    title: 'Browser async inside Goja',
    asyncContent: 'async data for Browser',
    nonce: 'pbssr-solid-nonce',
    color: 'rgb(70, 80, 90)',
    buttonColor: 'rgb(30, 120, 200)',
    solidHydration: true,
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

    const response = await page.goto(`${current.url}${current.path}?label=Browser&count=7`, { waitUntil: 'networkidle' });
    assert.ok(response, `${current.name}: navigation returned no response`);
    assert.equal(response.status(), 200, `${current.name}: status`);
    const headers = await response.allHeaders();
    assert.equal(
      headers['content-security-policy'],
      `default-src 'self'; script-src 'self' 'nonce-${current.nonce}'; style-src 'self'; base-uri 'none'; object-src 'none'`,
      `${current.name}: content-security-policy`,
    );
    if (current.asyncContent) {
      await page.waitForFunction(
        (expected) => document.getElementById('async-content')?.textContent === expected,
        current.asyncContent,
      );
    }

    const state = await page.evaluate(({ solidHydration }) => {
      const main = document.querySelector('main[data-framework]');
      const counter = document.getElementById('counter');
      const content = document.getElementById('ssr-content');
      const asyncContent = document.getElementById('async-content');
      const stylesheet = document.querySelector('link[rel="stylesheet"]');
      const moduleScript = document.head.querySelector('script[type="module"]');
      const hydrationScript = solidHydration
        ? document.head.querySelector('script[nonce]')
        : null;
      const headScripts = Array.from(document.head.querySelectorAll('script'));
      return {
        title: document.title,
        titleCount: document.head.querySelectorAll('title').length,
        fallbackPresent: document.head.innerHTML.includes('fallback'),
        headMarkerPresent: document.head.innerHTML.includes('pbssr-head'),
        outletMarkerPresent: document.body.innerHTML.includes('ssr-outlet'),
        mainFramework: main?.getAttribute('data-framework'),
        mainRequestURL: main?.getAttribute('data-request-url'),
        mainColor: main ? getComputedStyle(main).color : null,
        counterText: counter?.textContent?.trim(),
        counterColor: counter ? getComputedStyle(counter).backgroundColor : null,
        contentText: content?.textContent,
        asyncContentText: asyncContent?.textContent ?? null,
        contentInitialCount: content?.getAttribute('data-initial-count'),
        stylesheetCount: document.querySelectorAll('link[rel="stylesheet"]').length,
        stylesheetHref: stylesheet?.getAttribute('href'),
        stylesheetRuleCount: document.styleSheets[0]?.cssRules?.length ?? 0,
        buttonPreserved: window.__PBSSR_SSR_BUTTON__ === counter,
        contentPreserved: window.__PBSSR_SSR_CONTENT__ === content,
        hydrationScriptPresent: solidHydration ? hydrationScript?.textContent?.includes('window._$HY') ?? false : null,
        hydrationScriptNonce: hydrationScript?.nonce ?? null,
        hydrationScriptBeforeModule: solidHydration && hydrationScript && moduleScript
          ? headScripts.indexOf(hydrationScript) < headScripts.indexOf(moduleScript)
          : null,
        hasSolidHydrationRuntime: solidHydration ? typeof window._$HY === 'object' && window._$HY !== null : null,
        solidHydrationKey: solidHydration ? main?.hasAttribute('data-hk') ?? false : null,
      };
    }, { solidHydration: current.solidHydration });

    assert.equal(state.title, current.title, `${current.name}: title`);
    assert.equal(state.titleCount, 1, `${current.name}: single title`);
    assert.equal(state.fallbackPresent, false, `${current.name}: fallback head replaced`);
    assert.equal(state.headMarkerPresent, false, `${current.name}: head marker removed`);
    assert.equal(state.outletMarkerPresent, false, `${current.name}: outlet marker removed`);
    assert.equal(state.mainFramework, current.name, `${current.name}: framework marker`);
    assert.equal(state.mainRequestURL, `${current.path}?label=Browser&count=7`, `${current.name}: request marker`);
    assert.equal(state.mainColor, current.color, `${current.name}: CSS color`);
    assert.equal(state.counterText, 'Count: 7', `${current.name}: SSR counter`);
    assert.equal(state.counterColor, current.buttonColor, `${current.name}: CSS button color`);
    assert.equal(state.contentText, 'SSR content from Browser', `${current.name}: SSR content`);
    assert.equal(state.asyncContentText, current.asyncContent, `${current.name}: async SSR content`);
    assert.equal(state.contentInitialCount, '7', `${current.name}: SSR content marker`);
    assert.equal(state.stylesheetCount, 1, `${current.name}: stylesheet count`);
    assert.match(state.stylesheetHref, /^\/assets\/index-[\w-]+\.css$/, `${current.name}: stylesheet href`);
    assert.ok(state.stylesheetRuleCount > 0, `${current.name}: stylesheet loaded`);
    assert.equal(state.buttonPreserved, true, `${current.name}: SSR button node preserved during hydration`);
    assert.equal(state.contentPreserved, true, `${current.name}: SSR content node preserved during hydration`);

    if (current.solidHydration) {
      assert.equal(state.hydrationScriptPresent, true, 'solid: hydration script present in head');
      assert.equal(state.hydrationScriptNonce, current.nonce, 'solid: hydration script nonce');
      assert.equal(state.hydrationScriptBeforeModule, true, 'solid: hydration script precedes module script');
      assert.equal(state.hasSolidHydrationRuntime, true, 'solid: hydration runtime initialized');
      assert.equal(state.solidHydrationKey, true, 'solid: SSR hydration key retained');
      assert.ok(state.hydrationScriptBeforeModule, 'solid: hydration script ordering');
    }

    await page.locator('#counter').click();
    await page.locator('#counter').click();
    assert.equal((await page.locator('#counter').textContent())?.trim(), 'Count: 9', `${current.name}: click interaction`);
    await page.locator('#echo-input').fill('hello');
    assert.equal((await page.locator('#echo-output').textContent())?.trim(), 'Echo: hello', `${current.name}: input interaction`);
    assert.equal(await page.evaluate(() => window.__PBSSR_SSR_BUTTON__ === document.getElementById('counter')), true, `${current.name}: node preserved after interaction`);
    assert.equal(await page.locator('#ssr-content').textContent(), 'SSR content from Browser', `${current.name}: SSR content preserved after interaction`);
    assert.deepEqual(pageErrors, [], `${current.name}: page errors: ${pageErrors.join('; ')}`);
    assert.deepEqual(consoleErrors, [], `${current.name}: console errors: ${consoleErrors.join('; ')}`);
    console.log(`PASS: ${current.name} ${current.path} SSR hydration, head/CSS/markers, CSP, and interactions in Chromium ${browser.version()}`);
    await page.close();
  }
} finally {
  await browser.close();
}
