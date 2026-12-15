// PBSSR contract tests for AbortController and AbortSignal.
'use strict';

test(() => {
  const controller = new AbortController();
  const signal = controller.signal;
  assert_true(signal instanceof AbortSignal);
  assert_true(signal instanceof EventTarget);
  assert_false(signal.aborted);
  assert_equals(signal.reason, undefined);
  signal.throwIfAborted();

  controller.abort();
  assert_true(signal.aborted);
  assert_true(signal.reason instanceof DOMException);
  assert_equals(signal.reason.name, 'AbortError');
  assert_equals(signal.reason.code, 20);
  assert_throws_exactly(signal.reason, () => signal.throwIfAborted());
}, 'AbortController default abort sets AbortError DOMException and throwIfAborted throws it');

test(() => {
  for (const reason of ['custom-string', 0, false, null, { code: 'STOP' }]) {
    const controller = new AbortController();
    controller.abort(reason);
    assert_true(controller.signal.aborted);
    assert_equals(controller.signal.reason, reason);
    assert_throws_exactly(reason, () => controller.signal.throwIfAborted());
  }
}, 'AbortController.abort preserves custom reasons including falsy values');

test(() => {
  const controller = new AbortController();
  const events = [];
  controller.signal.onabort = (evt) => {
    events.push(`onabort:${evt.type}`);
  };
  controller.signal.addEventListener('abort', (evt) => {
    events.push(`listener:${evt.target === controller.signal}`);
  });
  const firstReason = new Error('first');
  controller.abort(firstReason);
  controller.abort(new Error('second'));
  assert_equals(controller.signal.reason, firstReason);
  assert_array_equals(events, ['onabort:abort', 'listener:true']);
}, 'AbortController.abort is idempotent and dispatches onabort + listeners once');

test(() => {
  const controller = new AbortController();
  const calls = [];
  const removed = () => calls.push('removed');
  const onceFn = () => calls.push('once');
  const objListener = { handleEvent() { calls.push('handleEvent'); } };

  controller.signal.addEventListener('abort', removed);
  controller.signal.removeEventListener('abort', removed);
  controller.signal.addEventListener('abort', onceFn, { once: true });
  controller.signal.addEventListener('abort', objListener);
  controller.abort('done');
  assert_array_equals(calls, ['once', 'handleEvent']);
}, 'AbortSignal supports removeEventListener, once option, and EventListener objects');

test(() => {
  const preDefault = AbortSignal.abort();
  assert_true(preDefault.aborted);
  assert_true(preDefault.reason instanceof DOMException);
  assert_equals(preDefault.reason.name, 'AbortError');

  const preCustom = AbortSignal.abort('already-stopped');
  assert_true(preCustom.aborted);
  assert_equals(preCustom.reason, 'already-stopped');
}, 'AbortSignal.abort returns an already-aborted signal');

test(() => {
  const c1 = new AbortController();
  const c2 = new AbortController();
  const combined = AbortSignal.any([c1.signal, c2.signal]);
  assert_false(combined.aborted);

  let fired = 0;
  combined.addEventListener('abort', () => { fired++; });

  const reason = new Error('second aborted');
  c2.abort(reason);
  assert_true(combined.aborted);
  assert_equals(combined.reason, reason);
  assert_equals(fired, 1);

  c1.abort(new Error('first aborted later'));
  assert_equals(combined.reason, reason);
  assert_equals(fired, 1);
}, 'AbortSignal.any aborts on first input signal and ignores subsequent aborts');

test(() => {
  const pre = AbortSignal.abort('pre-reason');
  const live = new AbortController();
  const combined = AbortSignal.any([live.signal, pre]);
  assert_true(combined.aborted);
  assert_equals(combined.reason, 'pre-reason');
}, 'AbortSignal.any returns immediately aborted signal if any input is already aborted');

promise_test(async () => {
  const sig = AbortSignal.timeout(0);
  assert_false(sig.aborted);
  await new Promise((resolve) => sig.addEventListener('abort', resolve, { once: true }));
  assert_true(sig.aborted);
  assert_true(sig.reason instanceof DOMException);
  assert_equals(sig.reason.name, 'TimeoutError');
  assert_equals(sig.reason.code, 23);
}, 'AbortSignal.timeout(0) aborts with TimeoutError DOMException on zero-delay timer');
