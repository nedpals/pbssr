globalThis.fetch = function fetch(input, init) {
  const sig = (init && init.signal) || (typeof Request !== 'undefined' && input instanceof Request ? input.signal : null);
  if (sig && sig.aborted) {
    return Promise.reject(sig.reason !== undefined ? sig.reason : new DOMException('The operation was aborted.', 'AbortError'));
  }
  const hasInitBody = init != null && init.body !== undefined && init.body !== null;
  const isRS = (v) => typeof ReadableStream !== 'undefined' && v instanceof ReadableStream;
  if (hasInitBody && isRS(init.body)) {
    return __pbssrDrainStream(init.body).then((bytes) => {
      const nextInit = Object.assign({}, init, { body: bytes });
      return __pbssrFetch(input, nextInit);
    });
  }
  if (!hasInitBody && typeof Request !== 'undefined' && input instanceof Request && input._stream) {
    if (input.bodyUsed) {
      return Promise.reject(new TypeError('fetch: invalid request body: request body has already been read'));
    }
    input._bodyUsed = true;
    return __pbssrDrainStream(input._stream).then((bytes) => {
      input._stream = null;
      input._bytes = bytes;
      const nextInit = Object.assign({}, init, { body: bytes });
      return __pbssrFetch(input, nextInit);
    });
  }
  return __pbssrFetch(input, init);
};

async function __pbssrDrainStream(stream) {
  const maxBytes = typeof __pbssrMaxRequestBodyBytes === 'number' ? __pbssrMaxRequestBodyBytes : 0;
  const reader = stream.getReader();
  const chunks = [];
  let total = 0;
  try {
    while (true) {
      const { done, value } = await reader.read();
      if (done) break;
      if (value === undefined || value === null) continue;
      let u8;
      if (value instanceof Uint8Array) u8 = value;
      else if (value instanceof ArrayBuffer) u8 = new Uint8Array(value);
      else if (ArrayBuffer.isView(value)) u8 = new Uint8Array(value.buffer, value.byteOffset, value.byteLength);
      else u8 = new TextEncoder().encode(String(value));
      total += u8.byteLength;
      if (maxBytes > 0 && total > maxBytes) {
        try { await reader.cancel(); } catch (_) {}
        throw new TypeError('fetch: invalid request body: pbssr: request body too large');
      }
      chunks.push(u8);
    }
  } finally {
    try { reader.releaseLock(); } catch (_) {}
  }
  const merged = new Uint8Array(total);
  let offset = 0;
  for (let i = 0; i < chunks.length; i++) {
    merged.set(chunks[i], offset);
    offset += chunks[i].byteLength;
  }
  return merged;
}
