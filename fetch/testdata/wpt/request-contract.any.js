// PBSSR contract tests for Request (pbssr/fetch surface).
'use strict';

test(() => {
  const req = new Request('/items?page=2');
  assert_equals(req.url, new URL('/items?page=2', location.href).href);
  assert_equals(req.method, 'GET');
  assert_equals(req.redirect, 'follow');
  assert_false(req.bodyUsed);
  assert_equals(req.body, null);
  assert_true(req.headers instanceof Headers);
  assert_true(req.signal instanceof AbortSignal);
}, 'Request resolves relative URLs against location.href with standard defaults');

test(() => {
  const post = new Request('/submit', { method: 'post', body: 'hello' });
  assert_equals(post.method, 'POST');
  assert_equals(post.headers.get('content-type'), 'text/plain;charset=UTF-8');

  assert_throws_js(TypeError, () => new Request('/get', { method: 'GET', body: 'nope' }));
  assert_throws_js(TypeError, () => new Request('/head', { method: 'head', body: 'nope' }));
}, 'Request normalizes method case and rejects GET/HEAD with a body');

promise_test(async (t) => {
  const rText = new Request('/a', { method: 'POST', body: 'hello world' });
  assert_equals(await rText.text(), 'hello world');
  assert_true(rText.bodyUsed);
  await promise_rejects_js(t, TypeError, rText.text());

  const rJson = new Request('/b', { method: 'POST', body: JSON.stringify({ n: 7 }) });
  assert_equals((await rJson.json()).n, 7);

  const rParams = new Request('/c', { method: 'POST', body: new URLSearchParams({ a: '1', b: 'two words' }) });
  assert_equals(rParams.headers.get('content-type'), 'application/x-www-form-urlencoded;charset=UTF-8');
  const fd = await rParams.formData();
  assert_equals(fd.get('a'), '1');
  assert_equals(fd.get('b'), 'two words');

  const rBin = new Request('/d', { method: 'POST', body: new Uint8Array([1, 2, 3, 4]) });
  const bytes = await rBin.bytes();
  assert_array_equals(Array.from(bytes), [1, 2, 3, 4]);

  const rBlob = new Request('/e', { method: 'POST', body: new Blob(['blob-data'], { type: 'text/custom' }) });
  assert_equals(rBlob.headers.get('content-type'), 'text/custom');
  const ab = await rBlob.arrayBuffer();
  assert_equals(new TextDecoder().decode(ab), 'blob-data');
}, 'Request supports text, json, URLSearchParams, binary, and Blob bodies with single-read bodyUsed');

promise_test(async () => {
  const orig = new Request('/clone', {
    method: 'POST',
    headers: { 'x-origin': 'yes' },
    body: 'payload',
  });
  const copy = orig.clone();
  assert_equals(copy.url, orig.url);
  assert_equals(copy.method, 'POST');
  assert_equals(copy.headers.get('x-origin'), 'yes');
  assert_equals(await orig.text(), 'payload');
  assert_equals(await copy.text(), 'payload');
  assert_throws_js(TypeError, () => orig.clone());
}, 'Request.clone duplicates unread buffered body and throws once bodyUsed is true');

promise_test(async () => {
  const stream = new ReadableStream({
    start(c) {
      c.enqueue(new TextEncoder().encode('part1-'));
      c.enqueue(new TextEncoder().encode('part2'));
      c.close();
    },
  });
  const req = new Request('/stream', { method: 'POST', body: stream });
  const copy = req.clone();
  const [a, b] = await Promise.all([req.text(), copy.text()]);
  assert_equals(a, 'part1-part2');
  assert_equals(b, 'part1-part2');
}, 'Request.clone tees ReadableStream bodies for independent consumption');

promise_test(async () => {
  const ac = new AbortController();
  const base = new Request('/base', {
    method: 'POST',
    headers: { 'x-keep': '1' },
    signal: ac.signal,
    redirect: 'manual',
    body: 'initial',
  });
  const derived = new Request(base, { headers: { 'x-override': '2' } });
  assert_equals(derived.method, 'POST');
  assert_equals(derived.redirect, 'manual');
  assert_equals(derived.signal, ac.signal);
  assert_equals(derived.headers.get('x-keep'), null);
  assert_equals(derived.headers.get('x-override'), '2');
  assert_equals(await derived.text(), 'initial');
}, 'Request constructor copies properties from an existing Request and applies init overrides');
