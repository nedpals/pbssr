if (typeof ReadableStream === 'undefined') {
  class ReadableStreamDefaultReader {
    constructor(stream) {
      if (!(stream instanceof ReadableStream)) {
        throw new TypeError('ReadableStreamDefaultReader requires a ReadableStream');
      }
      if (stream.locked) {
        throw new TypeError('ReadableStream is already locked');
      }
      this._stream = stream;
      stream._reader = this;
      this.closed = stream._closedPromise;
    }
    read() {
      if (!this._stream) {
        return Promise.reject(new TypeError('Reader has been released'));
      }
      return this._stream._read();
    }
    releaseLock() {
      if (!this._stream) return;
      this._stream._reader = null;
      this._stream = null;
    }
    cancel(reason) {
      if (!this._stream) {
        return Promise.reject(new TypeError('Reader has been released'));
      }
      return this._stream._cancel(reason);
    }
  }

  class ReadableStreamDefaultController {
    constructor(stream, highWaterMark) {
      this._stream = stream;
      this._highWaterMark = highWaterMark;
    }
    get desiredSize() {
      const s = this._stream;
      if (s._state === 'errored') return null;
      if (s._state === 'closed' || s._closeRequested) return 0;
      return Math.max(0, this._highWaterMark - s._queue.length);
    }
    enqueue(chunk) {
      const s = this._stream;
      if (s._state !== 'readable' || s._closeRequested) {
        throw new TypeError('Cannot enqueue into a closed or errored ReadableStream');
      }
      if (s._readRequests.length > 0) {
        const req = s._readRequests.shift();
        req.resolve({ value: chunk, done: false });
        if (s._readRequests.length === 0 && s._closeRequested) {
          s._finishClose();
        }
        return;
      }
      s._queue.push(chunk);
    }
    close() {
      const s = this._stream;
      if (s._state !== 'readable' || s._closeRequested) {
        throw new TypeError('Cannot close an already closed or errored ReadableStream');
      }
      s._closeRequested = true;
      if (s._queue.length === 0) {
        s._finishClose();
      }
    }
    error(e) {
      this._stream._error(e);
    }
  }

  class ReadableStream {
    constructor(underlyingSource = {}, strategy = {}) {
      const src = underlyingSource || {};
      const hwm = strategy && strategy.highWaterMark !== undefined ? Number(strategy.highWaterMark) : 1;
      this._source = src;
      this._state = 'readable';
      this._disturbed = false;
      this._queue = [];
      this._readRequests = [];
      this._reader = null;
      this._started = false;
      this._pulling = false;
      this._pullAgain = false;
      this._closeRequested = false;
      this._storedError = undefined;
      this._closedPromise = new Promise((resolve, reject) => {
        this._resolveClosed = resolve;
        this._rejectClosed = reject;
      });
      // Prevent unhandled rejection if nobody awaits reader.closed
      this._closedPromise.catch(() => {});

      this._controller = new ReadableStreamDefaultController(this, Number.isFinite(hwm) ? hwm : 1);
      let startResult;
      try {
        if (typeof src.start === 'function') {
          startResult = src.start(this._controller);
        }
      } catch (e) {
        this._error(e);
        return;
      }
      Promise.resolve(startResult).then(() => {
        this._started = true;
        this._callPullIfNeeded();
      }, (e) => {
        this._error(e);
      });
    }
    get locked() {
      return this._reader !== null;
    }
    _finishClose() {
      if (this._state !== 'readable') return;
      this._state = 'closed';
      while (this._readRequests.length > 0) {
        this._readRequests.shift().resolve({ value: undefined, done: true });
      }
      this._resolveClosed(undefined);
    }
    _error(e) {
      if (this._state !== 'readable') return;
      this._state = 'errored';
      this._storedError = e;
      this._queue = [];
      while (this._readRequests.length > 0) {
        this._readRequests.shift().reject(e);
      }
      this._rejectClosed(e);
    }
    _callPullIfNeeded() {
      if (this._state !== 'readable' || this._closeRequested || !this._started) return;
      if (typeof this._source.pull !== 'function') return;
      const shouldPull = this._readRequests.length > 0 || this._controller.desiredSize > 0;
      if (!shouldPull) return;
      if (this._pulling) {
        this._pullAgain = true;
        return;
      }
      this._pulling = true;
      let pullRes;
      try {
        pullRes = this._source.pull(this._controller);
      } catch (e) {
        this._pulling = false;
        this._error(e);
        return;
      }
      Promise.resolve(pullRes).then(() => {
        this._pulling = false;
        if (this._pullAgain) {
          this._pullAgain = false;
          this._callPullIfNeeded();
        }
      }, (e) => {
        this._pulling = false;
        this._error(e);
      });
    }
    _read() {
      this._disturbed = true;
      if (this._queue.length > 0) {
        const chunk = this._queue.shift();
        if (this._queue.length === 0 && this._closeRequested) {
          this._finishClose();
        } else {
          this._callPullIfNeeded();
        }
        return Promise.resolve({ value: chunk, done: false });
      }
      if (this._state === 'closed') {
        return Promise.resolve({ value: undefined, done: true });
      }
      if (this._state === 'errored') {
        return Promise.reject(this._storedError);
      }
      return new Promise((resolve, reject) => {
        this._readRequests.push({ resolve, reject });
        this._callPullIfNeeded();
      });
    }
    _cancel(reason) {
      this._disturbed = true;
      if (this._state === 'closed') return Promise.resolve(undefined);
      if (this._state === 'errored') return Promise.reject(this._storedError);
      this._queue = [];
      this._closeRequested = true;
      this._finishClose();
      if (typeof this._source.cancel === 'function') {
        try {
          return Promise.resolve(this._source.cancel(reason)).then(() => undefined);
        } catch (e) {
          return Promise.reject(e);
        }
      }
      return Promise.resolve(undefined);
    }
    getReader() {
      return new ReadableStreamDefaultReader(this);
    }
    cancel(reason) {
      if (this.locked) {
        return Promise.reject(new TypeError('Cannot cancel a locked ReadableStream'));
      }
      return this._cancel(reason);
    }
    tee() {
      const reader = this.getReader();
      let c1, c2;
      let reading = false;
      let canceled1 = false;
      let canceled2 = false;
      let reason1, reason2;
      const pull = () => {
        if (reading) return;
        reading = true;
        reader.read().then(({ done, value }) => {
          reading = false;
          if (done) {
            if (!canceled1) try { c1.close(); } catch (_) {}
            if (!canceled2) try { c2.close(); } catch (_) {}
            return;
          }
          if (!canceled1) c1.enqueue(value);
          if (!canceled2) c2.enqueue(value);
        }, (err) => {
          reading = false;
          try { c1.error(err); } catch (_) {}
          try { c2.error(err); } catch (_) {}
        });
      };
      const cancelBranch = (which, reason) => {
        if (which === 1) { canceled1 = true; reason1 = reason; }
        else { canceled2 = true; reason2 = reason; }
        if (canceled1 && canceled2) {
          return reader.cancel([reason1, reason2]);
        }
        return Promise.resolve(undefined);
      };
      const s1 = new ReadableStream({
        start(c) { c1 = c; },
        pull() { return pull(); },
        cancel(r) { return cancelBranch(1, r); },
      });
      const s2 = new ReadableStream({
        start(c) { c2 = c; },
        pull() { return pull(); },
        cancel(r) { return cancelBranch(2, r); },
      });
      return [s1, s2];
    }
    pipeTo(dest) {
      const reader = this.getReader();
      const writer = dest.getWriter();
      const pump = () => reader.read().then(({ done, value }) => {
        if (done) {
          return writer.close().then(() => {
            reader.releaseLock();
            writer.releaseLock();
          });
        }
        return writer.write(value).then(pump);
      });
      return pump().catch((err) => {
        try { reader.releaseLock(); } catch (_) {}
        return writer.abort(err).catch(() => {}).then(() => {
          try { writer.releaseLock(); } catch (_) {}
          throw err;
        });
      });
    }
    pipeThrough(transform) {
      this.pipeTo(transform.writable).catch(() => {});
      return transform.readable;
    }
    values(options = {}) {
      const preventCancel = Boolean(options && options.preventCancel);
      const reader = this.getReader();
      let finished = false;
      const cleanup = () => {
        if (!finished) {
          finished = true;
          try { reader.releaseLock(); } catch (_) {}
        }
      };
      return {
        next() {
          if (finished) return Promise.resolve({ value: undefined, done: true });
          return reader.read().then((res) => {
            if (res.done) cleanup();
            return res;
          }, (err) => {
            cleanup();
            throw err;
          });
        },
        return(value) {
          if (finished) return Promise.resolve({ value, done: true });
          if (preventCancel) {
            cleanup();
            return Promise.resolve({ value, done: true });
          }
          return reader.cancel(value).then(() => {
            cleanup();
            return { value, done: true };
          }, (err) => {
            cleanup();
            throw err;
          });
        },
        [Symbol.asyncIterator]() { return this; },
      };
    }
    [Symbol.asyncIterator]() {
      return this.values();
    }
    static from(asyncIterable) {
      if (asyncIterable === null || asyncIterable === undefined ||
          (typeof asyncIterable !== 'object' && typeof asyncIterable !== 'function')) {
        throw new TypeError('ReadableStream.from requires an iterable or async iterable');
      }
      let iteratorMethod = asyncIterable[Symbol.asyncIterator];
      let iterator;
      if (typeof iteratorMethod === 'function') {
        iterator = iteratorMethod.call(asyncIterable);
      } else {
        iteratorMethod = asyncIterable[Symbol.iterator];
        if (typeof iteratorMethod !== 'function') {
          throw new TypeError('ReadableStream.from requires an iterable or async iterable');
        }
        const syncIter = iteratorMethod.call(asyncIterable);
        iterator = {
          next() {
            try {
              return Promise.resolve(syncIter.next());
            } catch (e) {
              return Promise.reject(e);
            }
          },
          return(v) {
            try {
              if (typeof syncIter.return === 'function') {
                return Promise.resolve(syncIter.return(v));
              }
              return Promise.resolve({ value: v, done: true });
            } catch (e) {
              return Promise.reject(e);
            }
          },
        };
      }
      return new ReadableStream({
        pull(controller) {
          return Promise.resolve(iterator.next()).then((res) => {
            if (res && res.done) {
              controller.close();
              return;
            }
            controller.enqueue(res ? res.value : undefined);
          });
        },
        cancel(reason) {
          if (typeof iterator.return === 'function') {
            return Promise.resolve(iterator.return(reason)).then(() => undefined);
          }
        },
      });
    }
  }

  class WritableStreamDefaultWriter {
    constructor(stream) {
      if (!(stream instanceof WritableStream)) {
        throw new TypeError('WritableStreamDefaultWriter requires a WritableStream');
      }
      if (stream.locked) {
        throw new TypeError('WritableStream is already locked');
      }
      this._stream = stream;
      stream._writer = this;
      this.closed = stream._closedPromise;
      this.ready = Promise.resolve(undefined);
    }
    write(chunk) {
      if (!this._stream) return Promise.reject(new TypeError('Writer has been released'));
      return this._stream._write(chunk);
    }
    close() {
      if (!this._stream) return Promise.reject(new TypeError('Writer has been released'));
      return this._stream._close();
    }
    abort(reason) {
      if (!this._stream) return Promise.reject(new TypeError('Writer has been released'));
      return this._stream._abort(reason);
    }
    releaseLock() {
      if (!this._stream) return;
      this._stream._writer = null;
      this._stream = null;
    }
  }

  class WritableStream {
    constructor(underlyingSink = {}) {
      const sink = underlyingSink || {};
      this._sink = sink;
      this._state = 'writable';
      this._writer = null;
      this._storedError = undefined;
      this._closedPromise = new Promise((resolve, reject) => {
        this._resolveClosed = resolve;
        this._rejectClosed = reject;
      });
      this._closedPromise.catch(() => {});
      this._controller = {
        error: (e) => this._error(e),
      };
      this._readyPromise = Promise.resolve(
        typeof sink.start === 'function' ? sink.start(this._controller) : undefined
      ).catch((e) => {
        this._error(e);
        throw e;
      });
    }
    get locked() {
      return this._writer !== null;
    }
    _error(e) {
      if (this._state !== 'writable') return;
      this._state = 'errored';
      this._storedError = e;
      this._rejectClosed(e);
    }
    _write(chunk) {
      if (this._state === 'errored') return Promise.reject(this._storedError);
      if (this._state !== 'writable') return Promise.reject(new TypeError('WritableStream is closed'));
      return this._readyPromise.then(() => {
        if (typeof this._sink.write === 'function') {
          return this._sink.write(chunk, this._controller);
        }
      }).catch((e) => {
        this._error(e);
        throw e;
      });
    }
    _close() {
      if (this._state === 'errored') return Promise.reject(this._storedError);
      if (this._state === 'closed') return Promise.resolve(undefined);
      this._state = 'closed';
      return this._readyPromise.then(() => {
        if (typeof this._sink.close === 'function') {
          return this._sink.close();
        }
      }).then(() => {
        this._resolveClosed(undefined);
      }, (e) => {
        this._rejectClosed(e);
        throw e;
      });
    }
    _abort(reason) {
      if (this._state === 'closed') return Promise.resolve(undefined);
      if (this._state === 'errored') return Promise.reject(this._storedError);
      this._state = 'errored';
      this._storedError = reason;
      const p = typeof this._sink.abort === 'function'
        ? Promise.resolve().then(() => this._sink.abort(reason))
        : Promise.resolve(undefined);
      this._rejectClosed(reason);
      return p;
    }
    getWriter() {
      return new WritableStreamDefaultWriter(this);
    }
    close() {
      if (this.locked) return Promise.reject(new TypeError('WritableStream is locked'));
      return this._close();
    }
    abort(reason) {
      if (this.locked) return Promise.reject(new TypeError('WritableStream is locked'));
      return this._abort(reason);
    }
  }

  class TransformStream {
    constructor(transformer = {}) {
      const tf = transformer || {};
      let readableController;
      this.readable = new ReadableStream({
        start(c) {
          readableController = c;
        },
      });
      const tfController = {
        get desiredSize() { return readableController.desiredSize; },
        enqueue(chunk) { readableController.enqueue(chunk); },
        error(e) { readableController.error(e); },
        terminate() { readableController.close(); },
      };
      this.writable = new WritableStream({
        start() {
          if (typeof tf.start === 'function') return tf.start(tfController);
        },
        write(chunk) {
          if (typeof tf.transform === 'function') {
            return tf.transform(chunk, tfController);
          }
          readableController.enqueue(chunk);
        },
        close() {
          if (typeof tf.flush === 'function') {
            return Promise.resolve(tf.flush(tfController)).then(() => {
              try { readableController.close(); } catch (_) {}
            });
          }
          try { readableController.close(); } catch (_) {}
        },
        abort(reason) {
          readableController.error(reason);
        },
      });
    }
  }

  globalThis.ReadableStream = ReadableStream;
  globalThis.WritableStream = WritableStream;
  globalThis.TransformStream = TransformStream;
}

if (typeof TextEncoderStream === 'undefined') {
  class TextEncoderStream {
    constructor() {
      const encoder = new TextEncoder();
      let pendingHighSurrogate = '';
      const ts = new TransformStream({
        transform(chunk, controller) {
          const str = String(chunk);
          if (str.length === 0) return;
          let input = pendingHighSurrogate + str;
          pendingHighSurrogate = '';
          const last = input.charCodeAt(input.length - 1);
          if (last >= 0xD800 && last <= 0xDBFF) {
            pendingHighSurrogate = input.slice(-1);
            input = input.slice(0, -1);
          }
          if (input.length > 0) {
            const encoded = encoder.encode(input);
            if (encoded.byteLength > 0) {
              controller.enqueue(encoded);
            }
          }
        },
        flush(controller) {
          if (pendingHighSurrogate !== '') {
            pendingHighSurrogate = '';
            controller.enqueue(new Uint8Array([0xEF, 0xBF, 0xBD]));
          }
        },
      });
      this._encoding = 'utf-8';
      this._readable = ts.readable;
      this._writable = ts.writable;
    }
    get encoding() { return this._encoding; }
    get readable() { return this._readable; }
    get writable() { return this._writable; }
  }
  globalThis.TextEncoderStream = TextEncoderStream;
}

if (typeof TextDecoderStream === 'undefined') {
  class TextDecoderStream {
    constructor(label = 'utf-8', options = {}) {
      const decoder = new TextDecoder(label, options);
      this._decoder = decoder;
      const ts = new TransformStream({
        transform(chunk, controller) {
          if (chunk === undefined || chunk === null ||
              (!(chunk instanceof ArrayBuffer) && !ArrayBuffer.isView(chunk))) {
            throw new TypeError('TextDecoderStream: chunk must be an ArrayBuffer or ArrayBufferView');
          }
          const text = decoder.decode(chunk, { stream: true });
          if (text.length > 0) {
            controller.enqueue(text);
          }
        },
        flush(controller) {
          const text = decoder.decode();
          if (text.length > 0) {
            controller.enqueue(text);
          }
        },
      });
      this._readable = ts.readable;
      this._writable = ts.writable;
    }
    get encoding() { return this._decoder.encoding; }
    get fatal() { return this._decoder.fatal; }
    get ignoreBOM() { return this._decoder.ignoreBOM; }
    get readable() { return this._readable; }
    get writable() { return this._writable; }
  }
  globalThis.TextDecoderStream = TextDecoderStream;
}
