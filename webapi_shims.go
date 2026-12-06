package pbssr

import "github.com/dop251/goja"

var compiledWebAPIShims = goja.MustCompile("pbssr-webapi-shims.js", jsWebAPIShims, false)

const jsWebAPIShims = `
if (typeof queueMicrotask !== 'function') {
  globalThis.queueMicrotask = function queueMicrotask(fn) {
    Promise.resolve().then(fn);
  };
}

if (typeof DOMException === 'undefined') {
  const DOM_EXCEPTION_CODES = {
    IndexSizeError: 1,
    HierarchyRequestError: 3,
    WrongDocumentError: 4,
    InvalidCharacterError: 5,
    NoModificationAllowedError: 7,
    NotFoundError: 8,
    NotSupportedError: 9,
    InvalidStateError: 11,
    SyntaxError: 12,
    InvalidModificationError: 13,
    NamespaceError: 14,
    InvalidAccessError: 15,
    TypeMismatchError: 17,
    SecurityError: 18,
    NetworkError: 19,
    AbortError: 20,
    URLMismatchError: 21,
    QuotaExceededError: 22,
    TimeoutError: 23,
    InvalidNodeTypeError: 24,
    DataCloneError: 25,
  };
  class DOMException extends Error {
    constructor(message = '', name = 'Error') {
      const msg = message === undefined ? '' : String(message);
      super(msg);
      this.name = name === undefined ? 'Error' : String(name);
      this.message = msg;
      this.code = DOM_EXCEPTION_CODES[this.name] || 0;
    }
  }
  globalThis.DOMException = DOMException;
}

if (typeof Event === 'undefined') {
  class Event {
    constructor(type, eventInitDict = {}) {
      const init = eventInitDict || {};
      this.type = String(type);
      this.bubbles = Boolean(init.bubbles);
      this.cancelable = Boolean(init.cancelable);
      this.composed = Boolean(init.composed);
      this.defaultPrevented = false;
      this.target = null;
      this.currentTarget = null;
      this.timeStamp = typeof performance !== 'undefined' ? performance.now() : 0;
      this._stopped = false;
      this._stoppedImmediate = false;
    }
    preventDefault() {
      if (this.cancelable) this.defaultPrevented = true;
    }
    stopPropagation() {
      this._stopped = true;
    }
    stopImmediatePropagation() {
      this._stopped = true;
      this._stoppedImmediate = true;
    }
  }
  class CustomEvent extends Event {
    constructor(type, eventInitDict = {}) {
      super(type, eventInitDict);
      this.detail = eventInitDict && eventInitDict.detail !== undefined ? eventInitDict.detail : null;
    }
  }
  class EventTarget {
    constructor() {
      this._etListeners = new Map();
    }
    addEventListener(type, listener, options) {
      if (listener == null || (typeof listener !== 'function' && typeof listener.handleEvent !== 'function')) {
        return;
      }
      const key = String(type);
      let list = this._etListeners.get(key);
      if (!list) {
        list = [];
        this._etListeners.set(key, list);
      }
      for (let i = 0; i < list.length; i++) {
        if (list[i].listener === listener) return;
      }
      const once = Boolean(options && typeof options === 'object' ? options.once : false);
      list.push({ listener, once });
    }
    removeEventListener(type, listener) {
      const key = String(type);
      const list = this._etListeners.get(key);
      if (!list) return;
      const filtered = list.filter((entry) => entry.listener !== listener);
      if (filtered.length === 0) {
        this._etListeners.delete(key);
      } else {
        this._etListeners.set(key, filtered);
      }
    }
    dispatchEvent(event) {
      if (!(event instanceof Event)) {
        throw new TypeError('EventTarget.dispatchEvent: argument must be an Event');
      }
      event.target = this;
      event.currentTarget = this;
      const list = this._etListeners.get(event.type);
      if (!list || list.length === 0) {
        return !event.defaultPrevented;
      }
      const snapshot = list.slice();
      for (let i = 0; i < snapshot.length; i++) {
        const entry = snapshot[i];
        if (entry.once) {
          this.removeEventListener(event.type, entry.listener);
        }
        if (typeof entry.listener === 'function') {
          entry.listener.call(this, event);
        } else {
          entry.listener.handleEvent(event);
        }
        if (event._stoppedImmediate) break;
      }
      return !event.defaultPrevented;
    }
  }
  globalThis.Event = Event;
  globalThis.CustomEvent = CustomEvent;
  globalThis.EventTarget = EventTarget;
}

if (typeof structuredClone !== 'function') {
  const cloneImpl = (value, seen) => {
    if (value === null || value === undefined) return value;
    const t = typeof value;
    if (t === 'boolean' || t === 'number' || t === 'string' || t === 'bigint') return value;
    if (t === 'function' || t === 'symbol') {
      throw new DOMException('Value could not be cloned', 'DataCloneError');
    }
    if (seen.has(value)) return seen.get(value);

    if (value instanceof Date) {
      const d = new Date(value.getTime());
      seen.set(value, d);
      return d;
    }
    if (value instanceof RegExp) {
      const r = new RegExp(value.source, value.flags);
      seen.set(value, r);
      return r;
    }
    if (value instanceof ArrayBuffer) {
      const ab = value.slice(0);
      seen.set(value, ab);
      return ab;
    }
    if (ArrayBuffer.isView(value)) {
      const buf = cloneImpl(value.buffer, seen);
      let view;
      if (value instanceof DataView) {
        view = new DataView(buf, value.byteOffset, value.byteLength);
      } else {
        view = new value.constructor(buf, value.byteOffset, value.length);
      }
      seen.set(value, view);
      return view;
    }
    if (value instanceof Map) {
      const m = new Map();
      seen.set(value, m);
      value.forEach((v, k) => {
        m.set(cloneImpl(k, seen), cloneImpl(v, seen));
      });
      return m;
    }
    if (value instanceof Set) {
      const s = new Set();
      seen.set(value, s);
      value.forEach((v) => {
        s.add(cloneImpl(v, seen));
      });
      return s;
    }
    if (value instanceof Error) {
      const e = value instanceof DOMException
        ? new DOMException(value.message, value.name)
        : new value.constructor(value.message);
      e.name = value.name;
      if (value.stack !== undefined) e.stack = value.stack;
      seen.set(value, e);
      return e;
    }
    if (Array.isArray(value)) {
      const arr = new Array(value.length);
      seen.set(value, arr);
      for (let i = 0; i < value.length; i++) {
        if (i in value) {
          arr[i] = cloneImpl(value[i], seen);
        }
      }
      return arr;
    }
    const out = {};
    seen.set(value, out);
    const keys = Object.keys(value);
    for (let i = 0; i < keys.length; i++) {
      const k = keys[i];
      out[k] = cloneImpl(value[k], seen);
    }
    return out;
  };
  globalThis.structuredClone = function structuredClone(value) {
    return cloneImpl(value, new WeakMap());
  };
}

if (typeof AbortSignal === 'undefined') {
  class AbortSignal extends EventTarget {
    constructor() {
      super();
      this.aborted = false;
      this.reason = undefined;
      this.onabort = null;
    }
    throwIfAborted() {
      if (this.aborted) throw this.reason;
    }
    _abort(reason) {
      if (this.aborted) return;
      this.aborted = true;
      this.reason = reason !== undefined ? reason : new DOMException('The operation was aborted.', 'AbortError');
      const evt = new Event('abort');
      evt.target = this;
      evt.currentTarget = this;
      if (typeof this.onabort === 'function') this.onabort(evt);
      this.dispatchEvent(evt);
    }
    static abort(reason) {
      const s = new AbortSignal();
      s._abort(reason);
      return s;
    }
    static timeout(ms) {
      const s = new AbortSignal();
      const delay = Number(ms);
      const err = new DOMException('The operation timed out.', 'TimeoutError');
      setTimeout(() => s._abort(err), Number.isFinite(delay) && delay > 0 ? delay : 0);
      return s;
    }
    static any(signals) {
      const out = new AbortSignal();
      const list = Array.from(signals || []);
      for (let i = 0; i < list.length; i++) {
        const sig = list[i];
        if (sig && sig.aborted) {
          out._abort(sig.reason);
          return out;
        }
      }
      for (let i = 0; i < list.length; i++) {
        const sig = list[i];
        if (sig && typeof sig.addEventListener === 'function') {
          sig.addEventListener('abort', () => out._abort(sig.reason), { once: true });
        }
      }
      return out;
    }
  }
  class AbortController {
    constructor() {
      this.signal = new AbortSignal();
    }
    abort(reason) {
      this.signal._abort(reason);
    }
  }
  globalThis.AbortSignal = AbortSignal;
  globalThis.AbortController = AbortController;
}

if (typeof Headers === 'undefined') {
  const HEADER_NAME_RE = /^[!#$%&'*+\-.^_` + "`" + `|~0-9A-Za-z]+$/;
  const HTTP_WS_RE = /^[ \t\r\n]+|[ \t\r\n]+$/g;
  class Headers {
    constructor(init) {
      this._map = new Map();
      this._cookies = [];
      if (init) {
        if (Array.isArray(init)) {
          for (const pair of init) {
            if (!Array.isArray(pair) || pair.length !== 2) {
              throw new TypeError('Headers: invalid sequence initializer');
            }
            this.append(pair[0], pair[1]);
          }
        } else if (init instanceof Headers) {
          init.forEach((v, k) => this.append(k, v));
        } else if (typeof init.forEach === 'function') {
          init.forEach((v, k) => {
            if (k !== 'set-cookie' || typeof init.getSetCookie !== 'function') this.append(k, v);
          });
          if (typeof init.getSetCookie === 'function') {
            for (const value of init.getSetCookie()) this.append('set-cookie', value);
          }
        } else if (typeof init === 'object') {
          for (const k of Object.keys(init)) this.append(k, init[k]);
        }
      }
    }
    _norm(name) {
      const s = String(name);
      if (!HEADER_NAME_RE.test(s)) {
        throw new TypeError('Headers: invalid header name: ' + s);
      }
      return s.toLowerCase();
    }
    _normVal(value) {
      return String(value).replace(HTTP_WS_RE, '');
    }
    append(name, value) {
      const key = this._norm(name);
      const val = this._normVal(value);
      if (key === 'set-cookie') {
        this._cookies.push(val);
        const prev = this._map.get(key);
        this._map.set(key, prev !== undefined ? prev + ', ' + val : val);
        return;
      }
      const prev = this._map.get(key);
      this._map.set(key, prev !== undefined ? prev + ', ' + val : val);
    }
    delete(name) {
      const key = this._norm(name);
      if (key === 'set-cookie') this._cookies = [];
      this._map.delete(key);
    }
    get(name) {
      const key = this._norm(name);
      if (key === 'set-cookie') {
        return this._cookies.length > 0 ? this._cookies.join(', ') : null;
      }
      const v = this._map.get(key);
      return v === undefined ? null : v;
    }
    has(name) {
      return this._map.has(this._norm(name));
    }
    set(name, value) {
      const key = this._norm(name);
      const val = this._normVal(value);
      if (key === 'set-cookie') {
        this._cookies = [val];
        this._map.set(key, val);
        return;
      }
      this._map.set(key, val);
    }
    getSetCookie() {
      return this._cookies.slice();
    }
    _sortedEntries() {
      const keys = Array.from(this._map.keys()).sort();
      const out = [];
      for (let i = 0; i < keys.length; i++) {
        const k = keys[i];
        if (k === 'set-cookie') {
          for (let j = 0; j < this._cookies.length; j++) {
            out.push([k, this._cookies[j]]);
          }
        } else {
          out.push([k, this._map.get(k)]);
        }
      }
      return out;
    }
    forEach(cb, thisArg) {
      const list = this._sortedEntries();
      for (let i = 0; i < list.length; i++) {
        cb.call(thisArg, list[i][1], list[i][0], this);
      }
    }
    entries() { return this._sortedEntries()[Symbol.iterator](); }
    keys() { return this._sortedEntries().map(([k]) => k)[Symbol.iterator](); }
    values() { return this._sortedEntries().map(([, v]) => v)[Symbol.iterator](); }
    [Symbol.iterator]() { return this.entries(); }
  }
  globalThis.Headers = Headers;
}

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

if (typeof Blob === 'undefined') {
  class Blob {
    constructor(blobParts = [], options = {}) {
      const parts = blobParts === undefined || blobParts === null ? [] : Array.from(blobParts);
      const chunks = [];
      let total = 0;
      const encoder = new TextEncoder();
      for (let i = 0; i < parts.length; i++) {
        const part = parts[i];
        let u8;
        if (part instanceof Blob) {
          u8 = part._bytes;
        } else if (part instanceof ArrayBuffer) {
          u8 = new Uint8Array(part);
        } else if (ArrayBuffer.isView(part)) {
          u8 = new Uint8Array(part.buffer, part.byteOffset, part.byteLength);
        } else {
          u8 = encoder.encode(String(part));
        }
        chunks.push(u8);
        total += u8.byteLength;
      }
      const merged = new Uint8Array(total);
      let offset = 0;
      for (let i = 0; i < chunks.length; i++) {
        merged.set(chunks[i], offset);
        offset += chunks[i].byteLength;
      }
      this._bytes = merged;
      this.size = total;
      this.type = options && options.type !== undefined ? String(options.type).toLowerCase() : '';
    }
    async text() {
      return new TextDecoder().decode(this._bytes);
    }
    async arrayBuffer() {
      return this._bytes.slice(0).buffer;
    }
    async bytes() {
      return this._bytes.slice(0);
    }
    slice(start = 0, end = this.size, contentType = '') {
      const sliced = this._bytes.slice(start, end);
      return new Blob([sliced], { type: contentType });
    }
    stream() {
      const bytes = this._bytes.slice(0);
      return new ReadableStream({
        start(controller) {
          if (bytes.byteLength > 0) controller.enqueue(bytes);
          controller.close();
        },
      });
    }
  }
  class File extends Blob {
    constructor(fileBits, fileName, options = {}) {
      super(fileBits, options);
      this.name = String(fileName);
      this.lastModified = options && options.lastModified !== undefined ? Number(options.lastModified) : Date.now();
    }
  }
  globalThis.Blob = Blob;
  globalThis.File = File;
}

if (typeof FormData === 'undefined') {
  class FormData {
    constructor() { this._entries = []; }
    _normalizeValue(v, filename) {
      if (v instanceof Blob) {
        if (filename !== undefined) {
          return new File([v], String(filename), { type: v.type });
        }
        return v;
      }
      return String(v);
    }
    append(k, v, filename) {
      this._entries.push([String(k), this._normalizeValue(v, filename)]);
    }
    set(k, v, filename) {
      const key = String(k);
      this._entries = this._entries.filter(([ek]) => ek !== key);
      this._entries.push([key, this._normalizeValue(v, filename)]);
    }
    get(k) {
      const key = String(k);
      const hit = this._entries.find(([ek]) => ek === key);
      return hit ? hit[1] : null;
    }
    getAll(k) {
      const key = String(k);
      return this._entries.filter(([ek]) => ek === key).map(([, v]) => v);
    }
    has(k) { return this._entries.some(([ek]) => ek === String(k)); }
    delete(k) { this._entries = this._entries.filter(([ek]) => ek !== String(k)); }
    entries() { return this._entries[Symbol.iterator](); }
    keys() { return this._entries.map(([k]) => k)[Symbol.iterator](); }
    values() { return this._entries.map(([, v]) => v)[Symbol.iterator](); }
    forEach(cb, thisArg) {
      for (const [k, v] of this._entries) cb.call(thisArg, v, k, this);
    }
    [Symbol.iterator]() { return this.entries(); }
  }
  globalThis.FormData = FormData;
}

(() => {
  const concatUint8Arrays = (chunks) => {
    let total = 0;
    for (let i = 0; i < chunks.length; i++) total += chunks[i].byteLength;
    const out = new Uint8Array(total);
    let offset = 0;
    for (let i = 0; i < chunks.length; i++) {
      out.set(chunks[i], offset);
      offset += chunks[i].byteLength;
    }
    return out;
  };

  const toUint8 = (chunk) => {
    if (chunk instanceof Uint8Array) return chunk;
    if (chunk instanceof ArrayBuffer) return new Uint8Array(chunk);
    if (ArrayBuffer.isView(chunk)) return new Uint8Array(chunk.buffer, chunk.byteOffset, chunk.byteLength);
    return new TextEncoder().encode(String(chunk));
  };

  const drainStream = async (stream) => {
    const reader = stream.getReader();
    const chunks = [];
    while (true) {
      const { done, value } = await reader.read();
      if (done) break;
      if (value !== undefined && value !== null) chunks.push(toUint8(value));
    }
    return concatUint8Arrays(chunks);
  };

  const initBody = (body, headers) => {
    if (body === null || body === undefined) {
      return { text: null, bytes: null, stream: null, formData: null };
    }
    if (body instanceof ReadableStream) {
      return { text: null, bytes: null, stream: body, formData: null };
    }
    if (typeof body === 'string') {
      if (!headers.has('content-type')) headers.set('content-type', 'text/plain;charset=UTF-8');
      return { text: body, bytes: new TextEncoder().encode(body), stream: null, formData: null };
    }
    if (body instanceof URLSearchParams) {
      if (!headers.has('content-type')) headers.set('content-type', 'application/x-www-form-urlencoded;charset=UTF-8');
      const s = body.toString();
      return { text: s, bytes: new TextEncoder().encode(s), stream: null, formData: null };
    }
    if (body instanceof Blob) {
      if (body.type && !headers.has('content-type')) headers.set('content-type', body.type);
      return { text: null, bytes: body._bytes.slice(0), stream: null, formData: null };
    }
    if (body instanceof ArrayBuffer) {
      return { text: null, bytes: new Uint8Array(body.slice(0)), stream: null, formData: null };
    }
    if (ArrayBuffer.isView(body)) {
      const u8 = new Uint8Array(body.buffer.slice(body.byteOffset, body.byteOffset + body.byteLength));
      return { text: null, bytes: u8, stream: null, formData: null };
    }
    if (body instanceof FormData) {
      const pairs = [];
      for (const [k, v] of body.entries()) {
        pairs.push(encodeURIComponent(k) + '=' + encodeURIComponent(v instanceof Blob ? v.name || 'blob' : String(v)));
      }
      const s = pairs.join('&');
      if (!headers.has('content-type')) headers.set('content-type', 'application/x-www-form-urlencoded;charset=UTF-8');
      return { text: s, bytes: new TextEncoder().encode(s), stream: null, formData: body };
    }
    const s = String(body);
    if (!headers.has('content-type')) headers.set('content-type', 'text/plain;charset=UTF-8');
    return { text: s, bytes: new TextEncoder().encode(s), stream: null, formData: null };
  };

  if (typeof Request === 'undefined') {
    class Request {
      constructor(input, init = {}) {
        const opts = init || {};
        const previous = input instanceof Request ? input : null;
        this.url = new URL(previous ? previous.url : String(input), location.href).href;
        this.method = String(opts.method !== undefined ? opts.method : (previous ? previous.method : 'GET')).toUpperCase();
        this.headers = new Headers(opts.headers !== undefined ? opts.headers : (previous ? previous.headers : undefined));
        this.signal = opts.signal !== undefined ? opts.signal : (previous ? previous.signal : new AbortController().signal);
        this.redirect = opts.redirect !== undefined ? String(opts.redirect) : (previous ? previous.redirect : 'follow');
        this._bodyUsed = false;

        const hasInitBody = opts.body !== undefined && opts.body !== null;
        if (hasInitBody && (this.method === 'GET' || this.method === 'HEAD')) {
          throw new TypeError('Request with GET/HEAD method cannot have body');
        }
        if (hasInitBody) {
          const parsed = initBody(opts.body, this.headers);
          this._bodyText = parsed.text;
          this._bytes = parsed.bytes;
          this._stream = parsed.stream;
          this._formData = parsed.formData;
        } else if (previous && this.method !== 'GET' && this.method !== 'HEAD') {
          if (previous.bodyUsed) throw new TypeError('Cannot clone a Request whose body is already used');
          this._bodyText = previous._bodyText;
          this._bytes = previous._bytes ? previous._bytes.slice(0) : null;
          this._formData = previous._formData;
          if (previous._stream) {
            const [s1, s2] = previous._stream.tee();
            previous._stream = s1;
            this._stream = s2;
          } else {
            this._stream = null;
          }
        } else {
          this._bodyText = null;
          this._bytes = null;
          this._stream = null;
          this._formData = null;
        }
      }
      get bodyUsed() {
        return this._bodyUsed || Boolean(this._stream && this._stream._disturbed);
      }
      set bodyUsed(v) {
        this._bodyUsed = Boolean(v);
      }
      get body() {
        if (this._stream) return this._stream;
        if (this._bytes === null && this._bodyText === null) return null;
        const bytes = this._bytes || new TextEncoder().encode(this._bodyText || '');
        this._stream = new ReadableStream({
          start(c) {
            if (bytes.byteLength > 0) c.enqueue(bytes.slice(0));
            c.close();
          },
        });
        return this._stream;
      }
      async _readBytes() {
        if (this.bodyUsed) throw new TypeError('Request body has already been read');
        if (this._stream) {
          this.bodyUsed = true;
          return drainStream(this._stream);
        }
        if (this._bytes !== null) {
          this.bodyUsed = true;
          return this._bytes instanceof ArrayBuffer ? new Uint8Array(this._bytes) : this._bytes;
        }
        if (this._bodyText !== null) {
          this.bodyUsed = true;
          return new TextEncoder().encode(this._bodyText);
        }
        return new Uint8Array(0);
      }
      async arrayBuffer() {
        const u8 = await this._readBytes();
        return u8.slice(0).buffer;
      }
      async bytes() {
        const u8 = await this._readBytes();
        return u8.slice(0);
      }
      async text() {
        const u8 = await this._readBytes();
        return new TextDecoder().decode(u8);
      }
      async json() {
        return JSON.parse(await this.text());
      }
      async blob() {
        const u8 = await this._readBytes();
        return new Blob([u8], { type: this.headers.get('content-type') || '' });
      }
      async formData() {
        if (this.bodyUsed) throw new TypeError('Body has already been read');
        if (this._formData) {
          this.bodyUsed = true;
          return this._formData;
        }
        const type = this.headers.get('content-type') || '';
        const mediaType = type.split(';')[0].trim().toLowerCase();
        const bytes = await this._readBytes();
        if (mediaType === 'multipart/form-data') {
          return __pbssrParseMultipart(bytes, type);
        }
        if (mediaType !== 'application/x-www-form-urlencoded') {
          throw new TypeError('formData: unsupported Content-Type');
        }
        const fd = new FormData();
        new URLSearchParams(new TextDecoder().decode(bytes)).forEach((v, k) => fd.append(k, v));
        return fd;
      }
      clone() {
        if (this.bodyUsed) throw new TypeError('Request body has already been read');
        return new Request(this);
      }
    }
    globalThis.Request = Request;
  }

  if (typeof Response === 'undefined') {
    class Response {
      constructor(body = null, init = {}) {
        const opts = init || {};
        this.status = opts.status !== undefined ? Number(opts.status) : 200;
        this.statusText = opts.statusText !== undefined ? String(opts.statusText) : '';
        this.ok = this.status >= 200 && this.status < 300;
        this.headers = new Headers(opts.headers);
        this.type = 'default';
        this.url = '';
        this.redirected = false;
        this._bodyUsed = false;

        const parsed = initBody(body, this.headers);
        this._body = parsed.text;
        this._bytes = parsed.bytes;
        this._stream = parsed.stream;
        this._formData = parsed.formData;
      }
      get bodyUsed() {
        return this._bodyUsed || Boolean(this._stream && this._stream._disturbed);
      }
      set bodyUsed(v) {
        this._bodyUsed = Boolean(v);
      }
      get body() {
        if (this._stream) return this._stream;
        if (this._bytes === null && this._body === null) return null;
        const bytes = this._bytes instanceof ArrayBuffer
          ? new Uint8Array(this._bytes)
          : (this._bytes || new TextEncoder().encode(this._body || ''));
        this._stream = new ReadableStream({
          start(c) {
            if (bytes.byteLength > 0) c.enqueue(bytes.slice(0));
            c.close();
          },
        });
        return this._stream;
      }
      async _readBytes() {
        if (this.bodyUsed) throw new TypeError('Response body has already been read');
        if (this._stream) {
          this.bodyUsed = true;
          return drainStream(this._stream);
        }
        if (this._bytes !== null && this._bytes !== undefined) {
          this.bodyUsed = true;
          return this._bytes instanceof ArrayBuffer ? new Uint8Array(this._bytes) : this._bytes;
        }
        if (this._body !== null && this._body !== undefined) {
          this.bodyUsed = true;
          return new TextEncoder().encode(this._body);
        }
        return new Uint8Array(0);
      }
      async text() {
        const u8 = await this._readBytes();
        return new TextDecoder().decode(u8);
      }
      async json() {
        return JSON.parse(await this.text());
      }
      async arrayBuffer() {
        const u8 = await this._readBytes();
        return u8.slice(0).buffer;
      }
      async bytes() {
        const u8 = await this._readBytes();
        return u8.slice(0);
      }
      async blob() {
        const u8 = await this._readBytes();
        return new Blob([u8], { type: this.headers.get('content-type') || '' });
      }
      async formData() {
        if (this.bodyUsed) throw new TypeError('Body has already been read');
        if (this._formData) {
          this.bodyUsed = true;
          return this._formData;
        }
        const type = this.headers.get('content-type') || '';
        const mediaType = type.split(';')[0].trim().toLowerCase();
        const bytes = await this._readBytes();
        if (mediaType === 'multipart/form-data') {
          return __pbssrParseMultipart(bytes, type);
        }
        if (mediaType !== 'application/x-www-form-urlencoded') {
          throw new TypeError('formData: unsupported Content-Type');
        }
        const fd = new FormData();
        new URLSearchParams(new TextDecoder().decode(bytes)).forEach((v, k) => fd.append(k, v));
        return fd;
      }
      clone() {
        if (this.bodyUsed) throw new TypeError('Response body has already been read');
        let bodyArg = this._body;
        if (this._stream) {
          const [s1, s2] = this._stream.tee();
          this._stream = s1;
          bodyArg = s2;
        } else if (this._bytes !== null && this._bytes !== undefined) {
          bodyArg = this._bytes instanceof ArrayBuffer
            ? new Uint8Array(this._bytes.slice(0))
            : this._bytes.slice(0);
        }
        const copy = new Response(bodyArg, {
          status: this.status,
          statusText: this.statusText,
          headers: this.headers,
        });
        copy.url = this.url;
        copy.type = this.type;
        copy.redirected = this.redirected;
        copy._formData = this._formData;
        return copy;
      }
      static redirect(url, status = 302) {
        return new Response(null, { status, headers: { Location: String(url) } });
      }
      static json(data, init = {}) {
        const headers = new Headers(init && init.headers);
        if (!headers.has('content-type')) headers.set('content-type', 'application/json');
        return new Response(JSON.stringify(data), { ...init, headers });
      }
      static error() {
        const r = new Response(null, { status: 0, statusText: '' });
        r.type = 'error';
        r.ok = false;
        return r;
      }
    }
    globalThis.Response = Response;
  }
})();

if (typeof MessageChannel === 'undefined') {
  class MessagePort {
    constructor() {
      this._peer = null;
      this.onmessage = null;
      this._listeners = new Set();
    }
    postMessage(data) {
      const peer = this._peer;
      if (!peer) return;
      setTimeout(() => {
        const evt = { data };
        if (typeof peer.onmessage === 'function') peer.onmessage(evt);
        for (const fn of peer._listeners) fn(evt);
      }, 0);
    }
    addEventListener(type, fn) {
      if (type === 'message' && typeof fn === 'function') this._listeners.add(fn);
    }
    removeEventListener(type, fn) {
      if (type === 'message') this._listeners.delete(fn);
    }
    start() {}
    close() {
      this._peer = null;
      this._listeners.clear();
    }
  }
  class MessageChannel {
    constructor() {
      this.port1 = new MessagePort();
      this.port2 = new MessagePort();
      this.port1._peer = this.port2;
      this.port2._peer = this.port1;
    }
  }
  globalThis.MessagePort = MessagePort;
  globalThis.MessageChannel = MessageChannel;
}

if (typeof Intl === 'undefined') {
  const MONTHS_SHORT = ['Jan', 'Feb', 'Mar', 'Apr', 'May', 'Jun', 'Jul', 'Aug', 'Sep', 'Oct', 'Nov', 'Dec'];
  const MONTHS_LONG = ['January', 'February', 'March', 'April', 'May', 'June', 'July', 'August', 'September', 'October', 'November', 'December'];
  const WEEKDAYS_SHORT = ['Sun', 'Mon', 'Tue', 'Wed', 'Thu', 'Fri', 'Sat'];
  const WEEKDAYS_LONG = ['Sunday', 'Monday', 'Tuesday', 'Wednesday', 'Thursday', 'Friday', 'Saturday'];
  const normLocale = (loc) => {
    if (Array.isArray(loc)) return loc[0] || 'en-US';
    return typeof loc === 'string' && loc ? loc : 'en-US';
  };
  class DateTimeFormat {
    constructor(locale, options) {
      this._locale = normLocale(locale);
      this._options = options || {};
    }
    format(date) {
      const d = date instanceof Date ? date : new Date(date === undefined ? Date.now() : date);
      if (Number.isNaN(d.getTime())) return 'Invalid Date';
      const opts = this._options;
      if (opts.hour !== undefined || opts.minute !== undefined) {
        let h = d.getHours();
        const m = String(d.getMinutes()).padStart(2, '0');
        const ampm = h >= 12 ? 'PM' : 'AM';
        h = h % 12 || 12;
        return h + ':' + m + ' ' + ampm;
      }
      const parts = [];
      if (opts.weekday) {
        parts.push((opts.weekday === 'short' ? WEEKDAYS_SHORT : WEEKDAYS_LONG)[d.getDay()]);
      }
      if (opts.month) {
        const idx = d.getMonth();
        const m = opts.month === 'short' ? MONTHS_SHORT[idx] : opts.month === 'long' ? MONTHS_LONG[idx] : String(idx + 1);
        const day = opts.day !== undefined ? ' ' + d.getDate() : '';
        parts.push(m + day);
      } else if (opts.day !== undefined) {
        parts.push(String(d.getDate()));
      }
      if (opts.year !== undefined) {
        parts.push(String(d.getFullYear()));
      }
      if (parts.length > 0) return parts.join(', ');
      return MONTHS_SHORT[d.getMonth()] + ' ' + d.getDate() + ', ' + d.getFullYear();
    }
    formatToParts(date) {
      return [{ type: 'literal', value: this.format(date) }];
    }
    resolvedOptions() {
      return { locale: this._locale, calendar: 'gregory', numberingSystem: 'latn', timeZone: 'UTC', ...this._options };
    }
    static supportedLocalesOf(locales) {
      return Array.isArray(locales) ? locales : locales ? [locales] : [];
    }
  }
  class NumberFormat {
    constructor(locale, options) {
      this._locale = normLocale(locale);
      this._options = options || {};
    }
    format(n) {
      const num = Number(n);
      if (!Number.isFinite(num)) return String(num);
      if (this._options.style === 'percent') return Math.round(num * 100) + '%';
      return String(num);
    }
    formatToParts(n) {
      return [{ type: 'integer', value: this.format(n) }];
    }
    resolvedOptions() {
      return { locale: this._locale, numberingSystem: 'latn', style: 'decimal', ...this._options };
    }
    static supportedLocalesOf(locales) {
      return Array.isArray(locales) ? locales : locales ? [locales] : [];
    }
  }
  class Collator {
    constructor(locale, options) {
      this._locale = normLocale(locale);
      this._options = options || {};
    }
    compare(a, b) {
      const sa = String(a);
      const sb = String(b);
      return sa < sb ? -1 : sa > sb ? 1 : 0;
    }
    resolvedOptions() {
      return { locale: this._locale, usage: 'sort', sensitivity: 'variant', ...this._options };
    }
    static supportedLocalesOf(locales) {
      return Array.isArray(locales) ? locales : locales ? [locales] : [];
    }
  }
  class PluralRules {
    constructor(locale, options) {
      this._locale = normLocale(locale);
      this._options = options || {};
    }
    select(n) {
      return Number(n) === 1 ? 'one' : 'other';
    }
    resolvedOptions() {
      return { locale: this._locale, type: 'cardinal', pluralCategories: ['one', 'other'], ...this._options };
    }
    static supportedLocalesOf(locales) {
      return Array.isArray(locales) ? locales : locales ? [locales] : [];
    }
  }
  class ListFormat {
    constructor(locale, options) {
      this._locale = normLocale(locale);
      this._options = options || {};
    }
    format(list) {
      const arr = Array.from(list || [], String);
      if (arr.length <= 1) return arr[0] || '';
      if (arr.length === 2) return arr[0] + ' and ' + arr[1];
      return arr.slice(0, -1).join(', ') + ', and ' + arr[arr.length - 1];
    }
    resolvedOptions() {
      return { locale: this._locale, type: 'conjunction', style: 'long', ...this._options };
    }
    static supportedLocalesOf(locales) {
      return Array.isArray(locales) ? locales : locales ? [locales] : [];
    }
  }
  class Locale {
    constructor(tag) {
      this.baseName = normLocale(tag);
      const [lang, region] = this.baseName.split('-');
      this.language = lang || 'en';
      this.script = undefined;
      this.region = region;
    }
    maximize() {
      return this;
    }
    minimize() {
      return this;
    }
    getTextInfo() {
      return { direction: 'ltr' };
    }
    toString() {
      return this.baseName;
    }
  }
  globalThis.Intl = {
    DateTimeFormat,
    NumberFormat,
    Collator,
    PluralRules,
    ListFormat,
    Locale,
    getCanonicalLocales(locales) {
      return Array.isArray(locales) ? locales.map(String) : locales ? [String(locales)] : [];
    },
  };
}
`
