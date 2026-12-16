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
      if (this._timeoutID !== undefined && this._timeoutID !== null) {
        clearTimeout(this._timeoutID);
        this._timeoutID = null;
      }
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
      s._timeoutID = setTimeout(() => {
        s._timeoutID = null;
        s._abort(err);
      }, Number.isFinite(delay) && delay > 0 ? delay : 0);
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
