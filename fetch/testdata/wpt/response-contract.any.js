// PBSSR contract tests for Response (pbssr/fetch surface).
'use strict';

test(() => {
  const def = new Response();
  assert_equals(def.status, 200);
  assert_equals(def.statusText, '');
  assert_true(def.ok);
  assert_equals(def.type, 'default');
  assert_false(def.redirected);
  assert_false(def.bodyUsed);
  assert_equals(def.body, null);

  assert_true(new Response(null, { status: 201 }).ok);
  assert_true(new Response(null, { status: 299 }).ok);
  assert_false(new Response(null, { status: 302 }).ok);
  assert_false(new Response(null, { status: 404 }).ok);
  assert_false(new Response(null, { status: 500 }).ok);
}, 'Response sets status, ok, headers, and default metadata');

promise_test(async () => {
  const j = Response.json({ hello: 'world' }, { status: 201, headers: { 'x-tag': 'json' } });
  assert_equals(j.status, 201);
  assert_equals(j.headers.get('content-type'), 'application/json');
  assert_equals(j.headers.get('x-tag'), 'json');
  assert_equals((await j.json()).hello, 'world');

  const redir = Response.redirect('/login', 307);
  assert_equals(redir.status, 307);
  assert_equals(redir.headers.get('location'), '/login');
  assert_false(redir.ok);

  const err = Response.error();
  assert_equals(err.type, 'error');
  assert_equals(err.status, 0);
  assert_false(err.ok);
}, 'Response static helpers json, redirect, and error construct expected responses');

promise_test(async (t) => {
  const rText = new Response('plain text');
  assert_equals(rText.headers.get('content-type'), 'text/plain;charset=UTF-8');
  assert_equals(await rText.text(), 'plain text');
  assert_true(rText.bodyUsed);
  await promise_rejects_js(t, TypeError, rText.text());

  const rBin = new Response(new Uint8Array([10, 20, 30]));
  assert_array_equals(Array.from(await rBin.bytes()), [10, 20, 30]);

  const rAb = new Response(new Uint8Array([65, 66, 67]).buffer);
  assert_equals(new TextDecoder().decode(await rAb.arrayBuffer()), 'ABC');

  const rBlob = new Response(new Blob(['hello-blob'], { type: 'application/x-test' }));
  assert_equals(rBlob.headers.get('content-type'), 'application/x-test');
  const b = await rBlob.blob();
  assert_equals(b.type, 'application/x-test');
  assert_equals(await b.text(), 'hello-blob');
}, 'Response body consumers handle text, bytes, arrayBuffer, and blob with bodyUsed locking');

promise_test(async () => {
  const orig = new Response('clone-body', { status: 202, statusText: 'Accepted', headers: { 'x-a': '1' } });
  const copy = orig.clone();
  assert_equals(copy.status, 202);
  assert_equals(copy.statusText, 'Accepted');
  assert_equals(copy.headers.get('x-a'), '1');
  assert_equals(await orig.text(), 'clone-body');
  assert_equals(await copy.text(), 'clone-body');
  assert_throws_js(TypeError, () => orig.clone());
}, 'Response.clone duplicates unread buffered responses and rejects after read');

promise_test(async () => {
  const stream = new ReadableStream({
    start(c) {
      c.enqueue(new TextEncoder().encode('hello '));
      c.enqueue(new TextEncoder().encode('stream'));
      c.close();
    },
  });
  const orig = new Response(stream, { headers: { 'content-type': 'text/plain' } });
  const copy = orig.clone();
  const [a, b] = await Promise.all([orig.text(), copy.text()]);
  assert_equals(a, 'hello stream');
  assert_equals(b, 'hello stream');
}, 'Response.clone tees ReadableStream bodies cleanly');

promise_test(async (t) => {
  const params = new URLSearchParams([['k', 'v1'], ['k', 'v2']]);
  const res = new Response(params);
  assert_equals(res.headers.get('content-type'), 'application/x-www-form-urlencoded;charset=UTF-8');
  const fd = await res.formData();
  assert_array_equals(fd.getAll('k'), ['v1', 'v2']);

  const unsupported = new Response('raw', { headers: { 'content-type': 'application/octet-stream' } });
  await promise_rejects_js(t, TypeError, unsupported.formData());
}, 'Response.formData parses urlencoded bodies and rejects unsupported media types');
