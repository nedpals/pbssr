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
