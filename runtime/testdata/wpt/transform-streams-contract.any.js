// PBSSR contract tests for TransformStream, WritableStream, piping, and text streams.
'use strict';

async function collectStream(readable) {
  const reader = readable.getReader();
  const out = [];
  while (true) {
    const { done, value } = await reader.read();
    if (done) break;
    out.push(value);
  }
  return out;
}

promise_test(async () => {
  const ts = new TransformStream({
    transform(chunk, controller) {
      controller.enqueue(chunk.toUpperCase());
    },
    flush(controller) {
      controller.enqueue('DONE');
    },
  });
  const writer = ts.writable.getWriter();
  const reading = collectStream(ts.readable);
  await writer.write('alpha');
  await writer.write('beta');
  await writer.close();
  assert_array_equals(await reading, ['ALPHA', 'BETA', 'DONE']);
}, 'TransformStream transforms chunks in order and runs flush on close');

promise_test(async () => {
  const source = new ReadableStream({
    start(controller) {
      controller.enqueue(1);
      controller.enqueue(2);
      controller.enqueue(3);
      controller.close();
    },
  });
  const doubled = new TransformStream({
    transform(chunk, controller) {
      controller.enqueue(chunk * 2);
    },
  });
  const formatted = new TransformStream({
    transform(chunk, controller) {
      controller.enqueue(`n=${chunk}`);
    },
  });
  const result = await collectStream(source.pipeThrough(doubled).pipeThrough(formatted));
  assert_array_equals(result, ['n=2', 'n=4', 'n=6']);
}, 'ReadableStream.pipeThrough chains multiple TransformStreams');

promise_test(async () => {
  const received = [];
  let closed = false;
  const source = new ReadableStream({
    start(controller) {
      controller.enqueue('x');
      controller.enqueue('y');
      controller.close();
    },
  });
  const sink = new WritableStream({
    write(chunk) {
      received.push(chunk);
    },
    close() {
      closed = true;
    },
  });
  await source.pipeTo(sink);
  assert_array_equals(received, ['x', 'y']);
  assert_true(closed);
}, 'ReadableStream.pipeTo delivers all chunks and closes WritableStream');

promise_test(async () => {
  const source = new ReadableStream({
    start(controller) {
      controller.enqueue('first');
      controller.enqueue('second');
      controller.close();
    },
  });
  const [branchA, branchB] = source.tee();
  const [a, b] = await Promise.all([collectStream(branchA), collectStream(branchB)]);
  assert_array_equals(a, ['first', 'second']);
  assert_array_equals(b, ['first', 'second']);
}, 'ReadableStream.tee splits chunks to two independent branches');

promise_test(async (t) => {
  const boom = new Error('transform failure');
  const ts = new TransformStream({
    transform(chunk) {
      if (chunk === 'bad') throw boom;
    },
  });
  const writer = ts.writable.getWriter();
  const reader = ts.readable.getReader();
  const readPromise = reader.read();
  const writePromise = writer.write('bad');
  await Promise.all([
    promise_rejects_exactly(t, boom, writePromise),
    promise_rejects_exactly(t, boom, readPromise),
  ]);
}, 'TransformStream propagates transform errors to both readable and writable sides');

promise_test(async () => {
  const encoderStream = new TextEncoderStream();
  assert_equals(encoderStream.encoding, 'utf-8');
  const writer = encoderStream.writable.getWriter();
  const reading = collectStream(encoderStream.readable);

  // Split U+1F600 (GRINNING FACE) across two chunks as high + low surrogate.
  await writer.write('hi\uD83D');
  await writer.write('\uDE00!');
  // Trailing lone high surrogate must flush as U+FFFD (EF BF BD).
  await writer.write('\uD83D');
  await writer.close();

  const chunks = await reading;
  const totalLen = chunks.reduce((n, c) => n + c.byteLength, 0);
  const merged = new Uint8Array(totalLen);
  let off = 0;
  for (const c of chunks) {
    merged.set(c, off);
    off += c.byteLength;
  }
  const decoded = new TextDecoder().decode(merged);
  assert_equals(decoded, 'hi\u{1F600}!\uFFFD');
}, 'TextEncoderStream preserves split surrogate pairs and flushes lone high surrogate as U+FFFD');

promise_test(async () => {
  const decoderStream = new TextDecoderStream('utf-8');
  assert_equals(decoderStream.encoding, 'utf-8');
  assert_false(decoderStream.fatal);
  assert_false(decoderStream.ignoreBOM);

  const writer = decoderStream.writable.getWriter();
  const reading = collectStream(decoderStream.readable);
  // UTF-8 bytes for "A😀B": 0x41, 0xF0 0x9F 0x98 0x80, 0x42 split mid-sequence.
  await writer.write(new Uint8Array([0x41, 0xF0, 0x9F]));
  await writer.write(new Uint8Array([0x98, 0x80, 0x42]));
  await writer.close();

  const text = (await reading).join('');
  assert_equals(text, 'A\u{1F600}B');
}, 'TextDecoderStream reassembles multi-byte UTF-8 sequences across chunk boundaries');

promise_test(async (t) => {
  const fatalDecoder = new TextDecoderStream('utf-8', { fatal: true });
  assert_true(fatalDecoder.fatal);
  const writer = fatalDecoder.writable.getWriter();
  const reader = fatalDecoder.readable.getReader();
  const readPromise = reader.read();
  const writePromise = writer.write(new Uint8Array([0xFF, 0xFE]));
  await Promise.all([
    promise_rejects_js(t, TypeError, writePromise),
    promise_rejects_js(t, TypeError, readPromise),
  ]);
}, 'TextDecoderStream with fatal: true rejects invalid UTF-8 bytes with TypeError');

promise_test(async (t) => {
  const ac = new AbortController();
  let sinkAbortedReason;
  let sourceCancelReason;
  const source = new ReadableStream({
    start() {},
    cancel(reason) {
      sourceCancelReason = reason;
    },
  });
  const sink = new WritableStream({
    abort(reason) {
      sinkAbortedReason = reason;
    },
  });
  const reason = new Error('pipe cancelled');
  const piping = source.pipeTo(sink, { signal: ac.signal });
  ac.abort(reason);
  await promise_rejects_exactly(t, reason, piping);
  assert_equals(sinkAbortedReason, reason);
  assert_equals(sourceCancelReason, reason);
}, 'ReadableStream.pipeTo aborts when AbortSignal fires');
