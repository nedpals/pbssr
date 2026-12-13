(begin => {
  async function upload(op, input, init, stream, signal) {
    let reader, expired = false;
    const cancel = () => {
      // A source's cancel promise can remain pending indefinitely.
      try { reader.cancel().catch(() => {}); } catch (_) {}
    };
    try {
      reader = stream.getReader();
      op.startUpload(() => { expired = true; cancel(); });
      if (signal) signal.addEventListener("abort", cancel);
      while (true) {
        const { done, value } = await reader.read();
        // Run cleanup cancels the reader without publishing a late result.
        if (expired) return new Promise(() => {});
        if (signal && signal.aborted) throw signal.reason;
        if (done) break;
        if (value == null) continue;
        if (value instanceof ArrayBuffer || ArrayBuffer.isView(value)) op.write(value);
        else op.write(String(value));
      }
      return op.dispatch(input, init);
    } catch (error) {
      if (expired) return new Promise(() => {});
      if (reader) cancel();
      throw error;
    } finally {
      op.release();
      if (reader) reader.releaseLock();
      if (signal && signal.removeEventListener) signal.removeEventListener("abort", cancel);
    }
  }

  globalThis.fetch = function fetch(input, init) {
    let op;
    try {
      op = begin();
      const request = input instanceof Request ? input : null;
      const signal = (init && init.signal) || (request && request.signal);
      if (signal && signal.aborted) {
        throw signal.reason !== undefined ? signal.reason : new DOMException("The operation was aborted.", "AbortError");
      }
      const body = init && init.body;
      if (body instanceof ReadableStream) return upload(op, input, init, body, signal);
      if (body == null && request && request._stream) {
        if (request.bodyUsed) throw new TypeError("fetch: invalid request body: request body has already been read");
        request.bodyUsed = true;
        return upload(op, input, init, request._stream, signal);
      }
      const result = op.dispatch(input, init, body);
      op.release();
      return result;
    } catch (error) {
      if (op) op.release();
      return Promise.reject(error);
    }
  };
})
