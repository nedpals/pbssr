if (typeof Headers === 'undefined') {
  const HEADER_NAME_RE = /^[!#$%&'*+\-.^_`|~0-9A-Za-z]+$/;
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
    _forEachRaw(cb) {
      for (const [k, v] of this._map) {
        if (k === 'set-cookie') {
          for (const cookie of this._cookies) cb(cookie, k);
        } else {
          cb(v, k);
        }
      }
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
