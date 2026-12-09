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
