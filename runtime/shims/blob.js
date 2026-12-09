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
