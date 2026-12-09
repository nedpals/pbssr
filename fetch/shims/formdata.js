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
