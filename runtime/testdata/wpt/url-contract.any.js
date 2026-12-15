// PBSSR contract tests for URL and URLSearchParams (pbssr/runtime surface).
'use strict';

test(() => {
  assert_true(URL.canParse('https://example.test/path?a=1#frag'));
  assert_true(URL.canParse('/relative/path', 'https://example.test/base/'));
  assert_false(URL.canParse('not a url'));
  assert_false(URL.canParse('/relative/path', 'not-a-base'));
}, 'URL.canParse validates absolute and relative URLs');

test(() => {
  const ok = URL.parse('/items/42?sort=asc', 'https://example.test/root/');
  assert_true(ok instanceof URL);
  assert_equals(ok.href, 'https://example.test/items/42?sort=asc');
  assert_equals(URL.parse('http://[::1'), null);
  assert_equals(URL.parse('/rel', ':::bad'), null);
}, 'URL.parse returns URL instance on valid input and null on failure');

test(() => {
  const u = new URL('https://user:pass@example.test:8443/a/b?x=1#top');
  u.protocol = 'http:';
  assert_equals(u.protocol, 'http:');
  u.username = 'alice';
  u.password = 'secret';
  u.hostname = 'sub.example.test';
  u.port = '8080';
  u.pathname = '/next/page';
  u.search = '?k=v';
  u.hash = '#section';
  assert_equals(u.href, 'http://alice:secret@sub.example.test:8080/next/page?k=v#section');
  assert_equals(u.toString(), u.href);
  assert_equals(u.toJSON(), u.href);
  assert_equals(JSON.stringify({ url: u }), JSON.stringify({ url: u.href }));
}, 'URL component setters and toString/toJSON stay synchronized');

test(() => {
  const u = new URL('https://example.test/search?a=1&b=2');
  const sp = u.searchParams;
  assert_equals(sp.size, 2);
  sp.append('a', '3');
  assert_equals(u.search, '?a=1&b=2&a=3');
  assert_array_equals(sp.getAll('a'), ['1', '3']);
  assert_equals(sp.size, 3);

  u.search = '?c=hello+world&d=4';
  assert_equals(sp.get('a'), null);
  assert_equals(sp.get('c'), 'hello world');
  assert_equals(sp.size, 2);

  u.href = 'https://other.test/path?z=9';
  assert_equals(u.origin, 'https://other.test');
  assert_equals(sp.get('c'), null);
  assert_equals(sp.get('z'), '9');
  assert_equals(sp.size, 1);

  assert_throws_js(TypeError, () => { u.href = ':::invalid'; });
  assert_equals(u.href, 'https://other.test/path?z=9');
}, 'URL.searchParams stays live across mutations and URL.href updates');

test(() => {
  const fromSeq = new URLSearchParams([['a', '1'], ['b', '2'], ['a', '3']]);
  assert_equals(fromSeq.size, 3);
  assert_array_equals(fromSeq.getAll('a'), ['1', '3']);
  assert_array_equals(Array.from(fromSeq.keys()), ['a', 'b', 'a']);
  assert_array_equals(Array.from(fromSeq.values()), ['1', '2', '3']);
  assert_array_equals(Array.from(fromSeq.entries()).map(([k, v]) => `${k}=${v}`), ['a=1', 'b=2', 'a=3']);

  const fromRecord = new URLSearchParams({ first: 'one', second: 'two' });
  assert_equals(fromRecord.get('first'), 'one');
  assert_equals(fromRecord.get('second'), 'two');

  const copy = new URLSearchParams(fromSeq);
  copy.set('a', '99');
  assert_array_equals(copy.getAll('a'), ['99']);
  assert_array_equals(fromSeq.getAll('a'), ['1', '3']);
}, 'URLSearchParams constructs from sequences, records, and existing instances');

test(() => {
  assert_throws_js(TypeError, () => new URLSearchParams([['only-one']]));
  assert_throws_js(TypeError, () => new URLSearchParams([['a', 'b', 'c']]));
  assert_throws_js(TypeError, () => new URLSearchParams([123]));
}, 'URLSearchParams rejects malformed sequence pairs with TypeError');

test(() => {
  const httpDefault = new URL('http://example.test:80/p');
  assert_equals(httpDefault.port, '');
  assert_equals(httpDefault.host, 'example.test');
  assert_equals(httpDefault.origin, 'http://example.test');

  const httpsDefault = new URL('https://example.test:443/p');
  assert_equals(httpsDefault.port, '');
  assert_equals(httpsDefault.origin, 'https://example.test');

  const wsDefault = new URL('ws://example.test:80/socket');
  assert_equals(wsDefault.origin, 'ws://example.test');

  const dataUrl = new URL('data:text/plain;base64,SGVsbG8=');
  assert_equals(dataUrl.origin, 'null');
}, 'URL default port normalization and origin serialization');

test(() => {
  assert_equals(new URL('child', 'https://example.test/dir/page').href, 'https://example.test/dir/child');
  assert_equals(new URL('../up', 'https://example.test/a/b/c').href, 'https://example.test/a/up');
  assert_equals(new URL('//cdn.example.test/lib.js', 'https://example.test/app').href, 'https://cdn.example.test/lib.js');
  assert_equals(new URL('?q=2', 'https://example.test/search?q=1#old').href, 'https://example.test/search?q=2');
  assert_equals(new URL('#new', 'https://example.test/search?q=1#old').href, 'https://example.test/search?q=1#new');
}, 'URL relative reference resolution');
