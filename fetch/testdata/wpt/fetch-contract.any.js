// PBSSR contract tests for fetch() against pbssr/fetch in-process dispatch.
'use strict';

promise_test(async () => {
  const res = await fetch('/api/echo?alpha=1&beta=two', {
    headers: { 'x-custom': 'value' },
  });
  assert_equals(res.status, 200);
  assert_true(res.ok);
  assert_false(res.redirected);
  assert_equals(res.url, 'https://wpt.example.test/api/echo?alpha=1&beta=two');
  assert_equals(res.headers.get('x-server'), 'pbssr-wpt');
  const data = await res.json();
  assert_equals(data.method, 'GET');
  assert_equals(data.query, 'alpha=1&beta=two');
  assert_equals(data.custom, 'value');
}, 'fetch GET resolves relative URLs, forwards allowed headers, and decodes JSON');

promise_test(async () => {
  const res = await fetch('/api/echo', {
    method: 'POST',
    headers: { 'content-type': 'application/json' },
    body: JSON.stringify({ greeting: 'hello' }),
  });
  assert_equals(res.status, 200);
  const data = await res.json();
  assert_equals(data.method, 'POST');
  assert_equals(data.body, '{"greeting":"hello"}');
  assert_equals(data.contentType, 'application/json');
}, 'fetch POST sends string request body and content-type');

promise_test(async () => {
  const stream = new ReadableStream({
    start(c) {
      c.enqueue(new TextEncoder().encode('stream-'));
      c.enqueue(new TextEncoder().encode('upload'));
      c.close();
    },
  });
  const res = await fetch('/api/echo', {
    method: 'POST',
    headers: { 'content-type': 'text/plain' },
    body: stream,
  });
  const data = await res.json();
  assert_equals(data.body, 'stream-upload');
}, 'fetch POST uploads ReadableStream request body');

promise_test(async () => {
  const res = await fetch('/api/cookies');
  assert_equals(res.status, 200);
  assert_equals(res.headers.get('set-cookie'), null);
  assert_array_equals(res.headers.getSetCookie(), []);
  assert_equals(res.headers.get('x-multi'), 'one, two');
}, 'fetch strips forbidden Set-Cookie response headers while preserving multi-value headers');

promise_test(async () => {
  const notFound = await fetch('/api/status?code=404');
  assert_equals(notFound.status, 404);
  assert_false(notFound.ok);

  const noContent = await fetch('/api/status?code=204');
  assert_equals(noContent.status, 204);
  assert_true(noContent.ok);
  assert_equals(await noContent.text(), '');
}, 'fetch surfaces non-2xx and 204 status codes without rejecting');

promise_test(async (t) => {
  const followed = await fetch('/api/redirect');
  assert_equals(followed.status, 200);
  assert_true(followed.redirected);
  assert_equals(followed.url, 'https://wpt.example.test/api/target');
  assert_equals(await followed.text(), 'landed');

  const manual = await fetch('/api/redirect', { redirect: 'manual' });
  assert_equals(manual.status, 302);
  assert_equals(manual.headers.get('location'), '/api/target');

  await promise_rejects_js(t, TypeError, fetch('/api/redirect', { redirect: 'error' }));
}, 'fetch supports follow, manual, and error redirect modes');

promise_test(async () => {
  const preAborted = AbortSignal.abort(new DOMException('stopped early', 'AbortError'));
  try {
    await fetch('/api/echo', { signal: preAborted });
    assert_unreached('expected fetch with pre-aborted signal to reject');
  } catch (err) {
    assert_equals(err.name, 'AbortError');
    assert_equals(err.message, 'stopped early');
  }
}, 'fetch rejects immediately when AbortSignal is already aborted');

promise_test(async () => {
  const ac = new AbortController();
  const pending = fetch('/api/slow', { signal: ac.signal });
  setTimeout(() => ac.abort(new DOMException('cancelled in flight', 'AbortError')), 0);
  try {
    await pending;
    assert_unreached('expected in-flight aborted fetch to reject');
  } catch (err) {
    assert_equals(err.name, 'AbortError');
  }
}, 'fetch rejects when AbortController aborts an in-flight request');

promise_test(async (t) => {
  await promise_rejects_js(t, TypeError, fetch('/api/forbidden'));
}, 'fetch rejects routes denied by AllowFetch policy');

promise_test(async () => {
  const res = await fetch('/api/binary');
  assert_equals(res.status, 200);
  const bytes = await res.bytes();
  assert_array_equals(Array.from(bytes), [0, 1, 2, 127, 128, 255]);
}, 'fetch round-trips arbitrary binary response payloads');
