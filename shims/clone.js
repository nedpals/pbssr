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
