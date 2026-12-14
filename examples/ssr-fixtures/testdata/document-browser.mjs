import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { createRequire } from 'node:module';

const require = createRequire(new URL('../../tanstack-router/web/package.json', import.meta.url));
const { chromium } = require('playwright');
const values = JSON.parse(readFileSync(new URL('./document-values.json', import.meta.url), 'utf8'));
const origin = process.argv[2];

const browser = await chromium.launch();
try {
  const page = await browser.newPage();
  for (const mode of ['buffered', 'streamed']) {
    for (const template of ['empty-root', 'outlet']) {
      const name = `${mode} ${template}`;
      const response = await page.goto(`${origin}/${mode}?template=${template}`);
      assert.equal(response.status(), 200, name);
      const headers = await response.allHeaders();
      assert.equal(headers['content-security-policy'], "default-src 'none'", name);
      assert.match(headers['content-type'], /^text\/html; charset=utf-8$/i, name);
      if (mode === 'streamed') assert.equal(headers['transfer-encoding'], 'chunked', name);

      const actual = await page.evaluate((bootstrapId) => ({
        doctype: document.doctype?.name,
        title: document.title,
        // Compare every element and attribute, including inert nodes and empty attributes.
        elements: Array.from(document.querySelectorAll('*'), (element) => [
          element.localName,
          element.parentElement?.localName ?? null,
          Object.fromEntries(Array.from(element.attributes, ({ name, value }) => [name, value])),
        ]),
        paragraphs: Array.from(document.querySelectorAll('main p'), (p) => p.textContent),
        footer: document.querySelector('footer')?.textContent,
        bootstrap: document.getElementById(bootstrapId)?.textContent,
      }), values.bootstrapId);
      const script = ['script', 'body', { id: values.bootstrapId, type: 'application/json' }];
      const footer = ['footer', 'body', {}];
      assert.deepEqual(actual.elements, [
        ['html', null, { lang: 'en' }],
        ['head', 'html', {}],
        ['meta', 'head', { charset: 'utf-8' }],
        ['title', 'head', {}],
        ['body', 'html', {}],
        ['div', 'body', { id: template === 'outlet' ? 'outlet-root' : values.rootId }],
        ['main', 'div', {}],
        ['p', 'main', {}],
        ['p', 'main', {}],
        ...(template === 'outlet' ? [footer, script] : [script, footer]),
      ], name);
      assert.equal(actual.doctype, 'html', name);
      assert.equal(actual.title, 'Document fixture', name);
      assert.deepEqual(actual.paragraphs, ['First chunk', 'Second chunk'], name);
      assert.equal(actual.footer, 'End of fixture', name);
      assert.deepEqual(JSON.parse(actual.bootstrap), values.bootstrap, name);
      console.log(`PASS: ${name} document in Chromium ${browser.version()}`);
    }
  }
} finally {
  await browser.close();
}
