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
