// PBSSR contract tests for Headers (pbssr/fetch surface).
'use strict';

test(() => {
  const fromObj = new Headers({ 'X-First': ' 1 ', 'x-second': '\t2\t' });
  assert_equals(fromObj.get('x-first'), '1');
  assert_equals(fromObj.get('X-SECOND'), '2');
  assert_true(fromObj.has('X-First'));
  assert_false(fromObj.has('x-missing'));
  assert_equals(fromObj.get('x-missing'), null);

  const fromSeq = new Headers([['x-tag', 'a'], ['X-Tag', 'b'], ['accept', 'text/html']]);
  assert_equals(fromSeq.get('x-tag'), 'a, b');

  const cloned = new Headers(fromSeq);
  cloned.append('x-tag', 'c');
  assert_equals(cloned.get('x-tag'), 'a, b, c');
  assert_equals(fromSeq.get('x-tag'), 'a, b');
}, 'Headers constructs from records, sequences, and existing Headers instances');

test(() => {
  assert_throws_js(TypeError, () => new Headers([['only-one']]));
  assert_throws_js(TypeError, () => new Headers([['a', 'b', 'c']]));
  assert_throws_js(TypeError, () => new Headers({ 'bad name': 'value' }));
  assert_throws_js(TypeError, () => new Headers({ 'bad:name': 'value' }));
  assert_throws_js(TypeError, () => new Headers().set('', 'value'));
  assert_throws_js(TypeError, () => new Headers().get('invalid name'));
  assert_throws_js(TypeError, () => new Headers().has('invalid\r\nname'));
  assert_throws_js(TypeError, () => new Headers().delete('bad/name'));
}, 'Headers validates header names and sequence pair arity with TypeError');

test(() => {
  const h = new Headers();
  h.append('x-list', 'one');
  h.append('X-List', 'two');
  assert_equals(h.get('x-list'), 'one, two');
  h.set('x-list', 'replaced');
  assert_equals(h.get('X-LIST'), 'replaced');
  h.delete('X-List');
  assert_false(h.has('x-list'));
  assert_equals(h.get('x-list'), null);
}, 'Headers append, set, get, has, and delete are case-insensitive');

test(() => {
  const h = new Headers();
  h.append('Set-Cookie', 'a=1; Path=/');
  h.append('set-cookie', 'b=2; HttpOnly');
  assert_array_equals(h.getSetCookie(), ['a=1; Path=/', 'b=2; HttpOnly']);
  assert_equals(h.get('set-cookie'), 'a=1; Path=/, b=2; HttpOnly');

  const copy = new Headers(h);
  assert_array_equals(copy.getSetCookie(), ['a=1; Path=/', 'b=2; HttpOnly']);

  h.set('Set-Cookie', 'c=3');
  assert_array_equals(h.getSetCookie(), ['c=3']);

  h.delete('set-cookie');
  assert_array_equals(h.getSetCookie(), []);
  assert_equals(h.get('set-cookie'), null);
}, 'Headers preserves multiple Set-Cookie entries via getSetCookie and copying');

test(() => {
  const h = new Headers([
    ['x-zebra', 'z'],
    ['accept', 'text/plain'],
    ['set-cookie', 's1=a'],
    ['set-cookie', 's2=b'],
    ['content-type', 'application/json'],
  ]);
  assert_array_equals(
    Array.from(h.entries()).map(([k, v]) => `${k}:${v}`),
    [
      'accept:text/plain',
      'content-type:application/json',
      'set-cookie:s1=a',
      'set-cookie:s2=b',
      'x-zebra:z',
    ],
  );
  assert_array_equals(Array.from(h.keys()), ['accept', 'content-type', 'set-cookie', 'set-cookie', 'x-zebra']);
  assert_array_equals(Array.from(h.values()), ['text/plain', 'application/json', 's1=a', 's2=b', 'z']);
  assert_array_equals(Array.from(h).map(([k]) => k), ['accept', 'content-type', 'set-cookie', 'set-cookie', 'x-zebra']);

  const seen = [];
  const receiver = { tag: 'ctx' };
  h.forEach(function (v, k, inst) {
    assert_equals(this, receiver);
    assert_equals(inst, h);
    seen.push(`${k}=${v}`);
  }, receiver);
  assert_equals(seen.length, 5);
  assert_equals(seen[0], 'accept=text/plain');
  assert_equals(seen[4], 'x-zebra=z');
}, 'Headers iterators and forEach yield lexicographically sorted entries with separate Set-Cookie items');

test(() => {
  const h = new Headers();
  h.set('x-trim', ' \t\r\nhello world \t\r\n');
  assert_equals(h.get('x-trim'), 'hello world');
  h.set('x-num', 42);
  assert_equals(h.get('x-num'), '42');
}, 'Headers trims HTTP whitespace and stringifies values');
