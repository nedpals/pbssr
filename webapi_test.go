package pbssr

import (
	"github.com/nedpals/playground/pbssr/fetch"
	"github.com/nedpals/playground/pbssr/runtime"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/dop251/goja"
)

func runWebAPIScript(t *testing.T, exposeWindow bool, js string, logger func(string, ...any)) {
	t.Helper()
	bundlePath := filepath.Join(t.TempDir(), "webapi-test.js")
	bundle := `globalThis.__PB_SSR__ = {
  async fetch() {
` + js + `
    return new Response('ok', { status: 200 });
  }
};`
	if err := os.WriteFile(bundlePath, []byte(bundle), 0o600); err != nil {
		t.Fatal(err)
	}
	r := New(Config{
		Runtime: runtime.Config{
			Bundle:       runtime.BundleFile(bundlePath).WithDevReload(),
			ExposeWindow: exposeWindow,
			Logger:       logger,
		},
	})
	defer r.Close()
	res, err := r.Fetch(httptest.NewRequest(http.MethodGet, "/", nil), FetchOptions{})
	if err != nil {
		t.Fatalf("fetch failed: %v", err)
	}
	body, _ := io.ReadAll(res.Body)
	_ = res.Body.Close()
	if string(body) != "ok" {
		t.Fatalf("unexpected html: %q", string(body))
	}
}

func TestWebAPIInstanceofAndURL(t *testing.T) {
	runWebAPIScript(t, false, `
    const u = new URL('https://example.com');
    if (!(u instanceof URL)) throw new Error('URL instanceof failed');
    if (u.href !== 'https://example.com/' || u.toString() !== 'https://example.com/' || u.toJSON() !== 'https://example.com/') {
      throw new Error('URL normalization failed: ' + u.href);
    }
    if (!(u.searchParams instanceof URLSearchParams)) throw new Error('url.searchParams instanceof failed');

    const sp = new URLSearchParams('a=1&b=2');
    if (!(sp instanceof URLSearchParams)) throw new Error('URLSearchParams instanceof failed');

    const live = u.searchParams;
    u.href = 'https://example.com/?x=~%20';
    if (u.searchParams !== live || live.size !== 1 || [...live][0][1] !== '~ ' || u.search !== '?x=~%20') {
      throw new Error('URLSearchParams read changed the URL or lost its link: ' + u.href);
    }
    live.append('x', '*');
    if (u.search !== '?x=%7E+&x=*') throw new Error('URLSearchParams update failed: ' + u.href);

    const u2 = new URL('https://example.com//path%3Fpart?x=%26');
    if (u2.pathname !== '//path%3Fpart') throw new Error('escaped pathname changed: ' + u2.pathname);

    const parsed = URL.parse('/foo?bar=1', 'https://example.com');
    if (!(parsed instanceof URL) || parsed.href !== 'https://example.com/foo?bar=1') {
      throw new Error('URL.parse valid failed');
    }
    if (URL.parse(':::not-a-url') !== null) throw new Error('URL.parse invalid should return null');

    const te = new TextEncoder();
    const td = new TextDecoder();
    if (!(te instanceof TextEncoder)) throw new Error('TextEncoder instanceof failed');
    if (!(td instanceof TextDecoder)) throw new Error('TextDecoder instanceof failed');
    if (!(new Headers() instanceof Headers)) throw new Error('Headers instanceof failed');
    if (!(new Request('https://example.com') instanceof Request)) throw new Error('Request instanceof failed');
    if (!(new Response('hi') instanceof Response)) throw new Error('Response instanceof failed');
    if (!(new Blob(['a']) instanceof Blob)) throw new Error('Blob instanceof failed');
    if (!(new File(['a'], 'a.txt') instanceof File)) throw new Error('File instanceof failed');
    if (!(new FormData() instanceof FormData)) throw new Error('FormData instanceof failed');
    if (!(new ReadableStream() instanceof ReadableStream)) throw new Error('ReadableStream instanceof failed');
    if (!(new WritableStream() instanceof WritableStream)) throw new Error('WritableStream instanceof failed');
    if (!(new TransformStream() instanceof TransformStream)) throw new Error('TransformStream instanceof failed');
    if (!(new AbortController() instanceof AbortController)) throw new Error('AbortController instanceof failed');
    if (!(new AbortController().signal instanceof AbortSignal)) throw new Error('AbortSignal instanceof failed');
    if (!(new DOMException('x', 'AbortError') instanceof DOMException)) throw new Error('DOMException instanceof failed');
    if (!(new EventTarget() instanceof EventTarget)) throw new Error('EventTarget instanceof failed');
    if (!(new Event('x') instanceof Event)) throw new Error('Event instanceof failed');
    if (!(new CustomEvent('x') instanceof CustomEvent)) throw new Error('CustomEvent instanceof failed');
`, nil)
}

func TestWebAPIWindowGlobalsNavigatorPerformanceConsoleImmediate(t *testing.T) {
	var logs []string
	runWebAPIScript(t, false, `
    if (typeof window !== 'undefined') throw new Error('window should be undefined when ExposeWindow is false');
    if (globalThis !== self) throw new Error('globalThis !== self');
    if (navigator.userAgent !== 'pbssr/goja' || navigator.language !== 'en-US' || navigator.languages[0] !== 'en-US') {
      throw new Error('navigator mismatch');
    }
    if (typeof performance.now() !== 'number' || typeof performance.timeOrigin !== 'number' || performance.timeOrigin <= 0) {
      throw new Error('performance mismatch');
    }
    console.trace('t1');
    console.dir({ a: 1 });

    let cancelled = false;
    const cid = setImmediate(() => { cancelled = true; });
    clearImmediate(cid);
    const ran = await new Promise((resolve) => {
      setImmediate((x, y) => resolve(x + ':' + y), 'a', 2);
    });
    if (cancelled || ran !== 'a:2') throw new Error('setImmediate failed: ' + ran);
`, func(level string, args ...any) {
		logs = append(logs, level)
	})
	if len(logs) != 2 || logs[0] != "trace" || logs[1] != "dir" {
		t.Fatalf("console logs = %v, want [trace dir]", logs)
	}

	runWebAPIScript(t, true, `
    if (window !== globalThis) throw new Error('window !== globalThis when ExposeWindow is true');
`, nil)
}

func TestWebAPITextEncoderDecoderAtobCryptoStorage(t *testing.T) {
	runWebAPIScript(t, false, `
    // TextEncoder.encodeInto with BMP + supplementary emoji + boundary
    const enc = new TextEncoder();
    const buf = new Uint8Array(5);
    // 'a' (1B, 1u), '€' (3B, 1u), '😀' (4B, 2u) -> 'a€' fits in 4B, '😀' does not
    const r1 = enc.encodeInto('a€😀', buf);
    if (r1.read !== 2 || r1.written !== 4) throw new Error('encodeInto boundary mismatch: ' + JSON.stringify(r1));
    if (new TextDecoder().decode(buf.subarray(0, 4)) !== 'a€') throw new Error('encodeInto decoded mismatch');

    const fullBuf = new Uint8Array(8);
    const r2 = enc.encodeInto('a€😀', fullBuf);
    if (r2.read !== 4 || r2.written !== 8) throw new Error('encodeInto full mismatch: ' + JSON.stringify(r2));

    // TextDecoder labels
    if (new TextDecoder('UTF8').encoding !== 'utf-8') throw new Error('utf8 label failed');
    if (new TextDecoder('ISO-8859-1').decode(new Uint8Array([0xe9])) !== 'é') throw new Error('latin1 decode failed');
    let rangeErr = false;
    try { new TextDecoder('bogus-encoding'); } catch (e) { rangeErr = e instanceof RangeError; }
    if (!rangeErr) throw new Error('unsupported encoding did not throw RangeError');

    // BOM stripping & ignoreBOM
    const bomBytes = new Uint8Array([0xef, 0xbb, 0xbf, 0x68, 0x69]);
    if (new TextDecoder().decode(bomBytes) !== 'hi') throw new Error('BOM was not stripped');
    if (new TextDecoder('utf-8', { ignoreBOM: true }).decode(bomBytes) !== '\ufeffhi') {
      throw new Error('ignoreBOM: true did not preserve BOM');
    }

    // fatal: true
    let fatalErr = false;
    try { new TextDecoder('utf-8', { fatal: true }).decode(new Uint8Array([0xff, 0xfe])); }
    catch (e) { fatalErr = e instanceof TypeError; }
    if (!fatalErr) throw new Error('fatal: true did not throw TypeError');

    // streaming split multi-byte UTF-8 (emoji U+1F600 = F0 9F 98 80) + split BOM
    const dec = new TextDecoder('utf-8', { fatal: true });
    let out = '';
    out += dec.decode(new Uint8Array([0xef, 0xbb]), { stream: true });
    out += dec.decode(new Uint8Array([0xbf, 0xf0, 0x9f]), { stream: true });
    out += dec.decode(new Uint8Array([0x98, 0x80]), { stream: true });
    out += dec.decode();
    if (out !== '😀') throw new Error('streaming decode mismatch: ' + out);

    // atob whitespace stripping
    if (atob(' a G V \t s b \n G 8 = \r\f ') !== 'hello') throw new Error('atob whitespace failed');

    // crypto.getRandomValues validation
    const rv = crypto.getRandomValues(new Uint8Array(16));
    if (rv.length !== 16) throw new Error('getRandomValues failed');
    let cryptoErr = false;
    try { crypto.getRandomValues({}); } catch (e) { cryptoErr = e instanceof TypeError; }
    if (!cryptoErr) throw new Error('getRandomValues should throw TypeError on non-TypedArray');

    // localStorage vs sessionStorage isolation & key(index)
    localStorage.setItem('b', '2');
    localStorage.setItem('a', '1');
    sessionStorage.setItem('s', '9');
    if (localStorage.getItem('s') !== null || sessionStorage.getItem('a') !== null) {
      throw new Error('storage isolation failed');
    }
    if (localStorage.length !== 2 || localStorage.key(0) !== 'a' || localStorage.key(1) !== 'b' || localStorage.key(2) !== null) {
      throw new Error('localStorage.key failed');
    }
`, nil)
}

func TestWebAPIStructuredCloneEventsAbortAndHeaders(t *testing.T) {
	runWebAPIScript(t, false, `
    // structuredClone
    const circ = { a: 1, u: undefined, n: NaN, neg0: -0, inf: Infinity };
    circ.self = circ;
    circ.date = new Date(1700000000000);
    circ.re = /abc/gi;
    circ.map = new Map([['k', { v: 2 }]]);
    circ.set = new Set([1, 2]);
    circ.u8 = new Uint8Array([1, 2, 3]);
    circ.ab = new ArrayBuffer(4);
    circ.err = new DOMException('aborted', 'AbortError');
    const cloned = structuredClone(circ);
    if (cloned === circ || cloned.self !== cloned) throw new Error('circular clone failed');
    if (!('u' in cloned) || cloned.u !== undefined || !Number.isNaN(cloned.n) || !Object.is(cloned.neg0, -0)) {
      throw new Error('primitive clone failed');
    }
    if (!(cloned.date instanceof Date) || cloned.date.getTime() !== 1700000000000) throw new Error('Date clone failed');
    if (!(cloned.re instanceof RegExp) || cloned.re.source !== 'abc' || cloned.re.flags !== 'gi') throw new Error('RegExp clone failed');
    if (!(cloned.map instanceof Map) || cloned.map.get('k').v !== 2) throw new Error('Map clone failed');
    if (!(cloned.set instanceof Set) || !cloned.set.has(2)) throw new Error('Set clone failed');
    if (!(cloned.u8 instanceof Uint8Array) || cloned.u8.buffer === circ.u8.buffer || cloned.u8[2] !== 3) {
      throw new Error('Uint8Array clone failed');
    }
    if (!(cloned.ab instanceof ArrayBuffer) || cloned.ab === circ.ab) throw new Error('ArrayBuffer clone failed');
    if (!(cloned.err instanceof DOMException) || cloned.err.name !== 'AbortError') throw new Error('DOMException clone failed');

    let cloneErr = null;
    try { structuredClone(() => {}); } catch (e) { cloneErr = e; }
    if (!(cloneErr instanceof DOMException) || cloneErr.name !== 'DataCloneError' || cloneErr.code !== 25) {
      throw new Error('DataCloneError failed');
    }

    // EventTarget { once: true } & CustomEvent
    const et = new EventTarget();
    let count = 0;
    et.addEventListener('ping', (e) => { count += e.detail; }, { once: true });
    et.dispatchEvent(new CustomEvent('ping', { detail: 5 }));
    et.dispatchEvent(new CustomEvent('ping', { detail: 5 }));
    if (count !== 5) throw new Error('EventTarget once failed: ' + count);

    // AbortSignal.any
    const c1 = new AbortController();
    const c2 = new AbortController();
    const combined = AbortSignal.any([c1.signal, c2.signal]);
    if (combined.aborted) throw new Error('combined signal should not be aborted yet');
    c2.abort('stop');
    if (!combined.aborted || combined.reason !== 'stop') throw new Error('AbortSignal.any did not abort');
    const preAborted = AbortSignal.any([c1.signal, AbortSignal.abort('already')]);
    if (!preAborted.aborted || preAborted.reason !== 'already') throw new Error('AbortSignal.any pre-aborted failed');

    // Headers sorted iteration, set-cookie, trimming, invalid name
    const h = new Headers([['z-key', '  val1  '], ['set-cookie', 'a=1'], ['a-key', 'val0'], ['set-cookie', 'b=2']]);
    if (h.get('z-key') !== 'val1') throw new Error('header trimming failed');
    if (h.get('set-cookie') !== 'a=1, b=2') throw new Error('get set-cookie failed');
    if (h.getSetCookie().length !== 2) throw new Error('getSetCookie failed');
    const entries = Array.from(h.entries());
    if (entries.length !== 4 || entries[0][0] !== 'a-key' || entries[1][0] !== 'set-cookie' || entries[1][1] !== 'a=1' ||
        entries[2][0] !== 'set-cookie' || entries[2][1] !== 'b=2' || entries[3][0] !== 'z-key') {
      throw new Error('Headers sorted/set-cookie iteration failed: ' + JSON.stringify(entries));
    }
    let badHeader = false;
    try { new Headers({ 'bad header': '1' }); } catch (e) { badHeader = e instanceof TypeError; }
    if (!badHeader) throw new Error('invalid header name should throw TypeError');
`, nil)
}

func TestWebAPIStreamsBlobRequestAndResponse(t *testing.T) {
	runWebAPIScript(t, false, `
    // ReadableStream pull + tee + pipeThrough(TransformStream) + pipeTo(WritableStream) + asyncIterator
    let n = 0;
    const rs = new ReadableStream({
      pull(controller) {
        if (n < 3) {
          controller.enqueue('c' + n);
          n++;
        } else {
          controller.close();
        }
      }
    });
    const [b1, b2] = rs.tee();
    const collected = [];
    for await (const chunk of b1) {
      collected.push(chunk);
    }
    if (collected.join(',') !== 'c0,c1,c2') throw new Error('tee/asyncIterator failed: ' + collected);

    const upper = new TransformStream({
      transform(chunk, controller) {
        controller.enqueue(chunk.toUpperCase());
      }
    });
    const outChunks = [];
    const ws = new WritableStream({
      write(chunk) { outChunks.push(chunk); }
    });
    await b2.pipeThrough(upper).pipeTo(ws);
    if (outChunks.join(',') !== 'C0,C1,C2') throw new Error('pipeThrough/pipeTo failed: ' + outChunks);

    // Blob & File
    const blob = new Blob(['hello ', new Uint8Array([119, 111, 114, 108, 100])], { type: 'text/plain' });
    if (blob.size !== 11 || await blob.text() !== 'hello world') throw new Error('Blob failed');
    if (await blob.slice(0, 5).text() !== 'hello') throw new Error('Blob.slice failed');
    const file = new File(['abc'], 'test.txt', { type: 'text/plain', lastModified: 1234 });
    if (file.name !== 'test.txt' || file.lastModified !== 1234 || (await file.bytes()).length !== 3) {
      throw new Error('File failed');
    }

    // Response with various body types
    const rStream = new Response(new ReadableStream({
      start(c) {
        c.enqueue(new TextEncoder().encode('stream-'));
        c.enqueue(new TextEncoder().encode('body'));
        c.close();
      }
    }));
    const rClone = rStream.clone();
    if (await rStream.text() !== 'stream-body') throw new Error('Response ReadableStream text failed');
    if ((await rClone.bytes()).length !== 11) throw new Error('Response clone bytes failed');

    const rParams = new Response(new URLSearchParams([['a', '*~'], ['a', '2']]));
    if (!rParams.headers.get('content-type').includes('application/x-www-form-urlencoded') || await rParams.text() !== 'a=*%7E&a=2') {
      throw new Error('Response URLSearchParams failed');
    }
    const rBlob = new Response(new Blob(['blob-ok'], { type: 'text/custom' }));
    if (rBlob.headers.get('content-type') !== 'text/custom' || await (await rBlob.blob()).text() !== 'blob-ok') {
      throw new Error('Response Blob failed');
    }

    // Request with POST body & GET rejection
    let getBodyErr = false;
    try { new Request('https://example.com', { method: 'GET', body: 'nope' }); }
    catch (e) { getBodyErr = e instanceof TypeError; }
    if (!getBodyErr) throw new Error('GET with body should throw TypeError');

    const reqPost = new Request('https://example.com/submit', {
      method: 'POST',
      body: new URLSearchParams({ x: '1' }),
    });
    const reqClone = reqPost.clone();
    if (await reqPost.text() !== 'x=1' || await reqClone.text() !== 'x=1') {
      throw new Error('Request POST/clone failed');
    }
`, nil)
}

func TestFetchCustomURLSearchParamsBodyContentType(t *testing.T) {
	var gotCT, gotBody string
	r := New(Config{
		Runtime: runtime.Config{
			Bundle: runtime.BundleBytes("", []byte(`
			globalThis.__PB_SSR__ = {
				async fetch() {
					const params = new URLSearchParams();
					const res = await fetch('/submit', { method: 'POST', body: params });
					return new Response(await res.text(), { status: res.status });
				}
			};
		`)).WithDevReload(),
			OnInitVM: func(vm *goja.Runtime) error {

				_, err := vm.RunString(`
				globalThis.URLSearchParams = class CustomURLSearchParams {
					toString() { return 'hello=world&n=1'; }
				};
			`)
				return err
			},
		},
		Fetch: fetch.Config{
			AllowFetch: allowFixtureRoutes("POST /submit"),
			Handler: http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				gotCT = req.Header.Get("Content-Type")
				b, _ := io.ReadAll(req.Body)
				gotBody = string(b)
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte("ok"))
			}),
		},
	})

	res, err := r.Fetch(httptest.NewRequest(http.MethodGet, "/", nil), FetchOptions{})
	if err != nil {
		t.Fatalf("Fetch failed: %v", err)
	}
	body, _ := io.ReadAll(res.Body)
	_ = res.Body.Close()
	if string(body) != "ok" {
		t.Fatalf("HTML = %q, want ok", string(body))
	}
	if gotCT != "application/x-www-form-urlencoded;charset=UTF-8" {
		t.Fatalf("Content-Type = %q, want application/x-www-form-urlencoded;charset=UTF-8", gotCT)
	}
	if gotBody != "hello=world&n=1" {
		t.Fatalf("body = %q, want hello=world&n=1", gotBody)
	}
}

func TestWebAPIStreamsEncodingAndAsyncIteration(t *testing.T) {
	runWebAPIScript(t, false, `
    // TextEncoderStream: encoding, normal text, split surrogate pair, unpaired surrogate, trailing lone surrogate
    const encStream = new TextEncoderStream();
    if (encStream.encoding !== 'utf-8') throw new Error('TextEncoderStream.encoding mismatch');
    const writer = encStream.writable.getWriter();
    const encChunks = [];
    const readEnc = (async () => {
      for await (const chunk of encStream.readable) {
        if (!(chunk instanceof Uint8Array)) throw new Error('expected Uint8Array from TextEncoderStream');
        encChunks.push(...chunk);
      }
    })();
    await writer.write('hi ');
    await writer.write('\uD83D');
    await writer.write('\uDE00');
    await writer.write('\uD83Da');
    await writer.write('\uD83D');
    await writer.close();
    await readEnc;
    const expectedBytes = [
      0x68, 0x69, 0x20,             // "hi "
      0xF0, 0x9F, 0x98, 0x80,       // U+1F600 (split surrogate pair)
      0xEF, 0xBF, 0xBD, 0x61,       // U+FFFD + "a"
      0xEF, 0xBF, 0xBD              // trailing lone high surrogate flushed as U+FFFD
    ];
    if (encChunks.length !== expectedBytes.length || encChunks.some((b, i) => b !== expectedBytes[i])) {
      throw new Error('TextEncoderStream bytes mismatch: ' + encChunks.join(','));
    }

    // TextDecoderStream: split multi-byte UTF-8 across chunks, ignoreBOM, fatal
    const decStream = new TextDecoderStream();
    if (decStream.encoding !== 'utf-8' || decStream.fatal !== false || decStream.ignoreBOM !== false) {
      throw new Error('TextDecoderStream defaults mismatch');
    }
    const decSource = ReadableStream.from([
      new Uint8Array([0xEF, 0xBB, 0xBF, 0xF0, 0x9F]),
      new Uint8Array([0x98, 0x80, 0x21]),
    ]);
    let decodedText = '';
    for await (const chunk of decSource.pipeThrough(decStream)) {
      decodedText += chunk;
    }
    if (decodedText !== '\u{1F600}!') {
      throw new Error('TextDecoderStream decoded mismatch: ' + decodedText);
    }

    // TextDecoderStream ignoreBOM: true
    const bomKeep = new TextDecoderStream('utf-8', { ignoreBOM: true });
    if (bomKeep.ignoreBOM !== true) throw new Error('ignoreBOM getter mismatch');
    const bomWriter = bomKeep.writable.getWriter();
    const bomRead = (async () => {
      let s = '';
      for await (const c of bomKeep.readable) s += c;
      return s;
    })();
    await bomWriter.write(new Uint8Array([0xEF, 0xBB, 0xBF, 0x41]));
    await bomWriter.close();
    if (await bomRead !== '\uFEFFA') throw new Error('ignoreBOM=true failed');

    // TextDecoderStream fatal: true rejects invalid UTF-8
    const fatalDec = new TextDecoderStream('utf-8', { fatal: true });
    if (fatalDec.fatal !== true) throw new Error('fatal getter mismatch');
    const fw = fatalDec.writable.getWriter();
    // A transform with default backpressure needs a pending read to start the write.
    const fr = fatalDec.readable.getReader();
    const fatalRead = fr.read().then(() => false, error => error instanceof TypeError);
    let fatalFailed = false;
    try {
      await fw.write(new Uint8Array([0xFF, 0xFE]));
    } catch (e) {
      fatalFailed = e instanceof TypeError;
    }
    if (!fatalFailed) throw new Error('fatal TextDecoderStream should fail on invalid UTF-8');
    if (!await fatalRead) throw new Error('fatal TextDecoderStream should error its readable side');

    // ReadableStream.from async iterable + early break releases lock + values({ preventCancel })
    const asyncIterable = {
      [Symbol.asyncIterator]() {
        const items = ['one', 'two', 'three'];
        let i = 0;
        return {
          next() {
            if (i < items.length) return Promise.resolve({ value: items[i++], done: false });
            return Promise.resolve({ value: undefined, done: true });
          },
          return() {
            return Promise.resolve({ value: undefined, done: true });
          },
        };
      },
    };
    const fromAsync = ReadableStream.from(asyncIterable);
    const collected = [];
    for await (const item of fromAsync) {
      collected.push(item);
      if (item === 'two') break;
    }
    if (collected.join(',') !== 'one,two') throw new Error('for-await early break mismatch');
    if (fromAsync.locked) throw new Error('lock not released after early break');

    const preventStream = ReadableStream.from(['a', 'b', 'c']);
    for await (const item of preventStream.values({ preventCancel: true })) {
      if (item === 'a') break;
    }
    if (preventStream.locked) throw new Error('lock not released after preventCancel break');
    const rest = [];
    for await (const item of preventStream) rest.push(item);
    if (rest.join(',') !== 'b,c') throw new Error('preventCancel should allow reading remaining chunks: ' + rest.join(','));
`, nil)
}

func TestWebAPIURLParseCanParseAndRequestRedirect(t *testing.T) {
	runWebAPIScript(t, false, `
    // URL.canParse & URL.parse
    if (!URL.canParse('https://example.com/path?a=1')) throw new Error('URL.canParse valid failed');
    if (!URL.canParse('/rel', 'https://example.com/base')) throw new Error('URL.canParse relative failed');
    if (URL.canParse('/rel')) throw new Error('URL.canParse relative without base should be false');
    if (URL.canParse('http://')) throw new Error('URL.canParse invalid should be false');

    const parsed = URL.parse('/rel?x=1', 'https://example.com/base');
    if (!(parsed instanceof URL) || parsed.href !== 'https://example.com/rel?x=1') {
      throw new Error('URL.parse valid failed');
    }
    if (URL.parse('not a url') !== null) throw new Error('URL.parse invalid should return null');

    // Request.redirect preservation across constructor and clone()
    const rDefault = new Request('https://example.com/a');
    if (rDefault.redirect !== 'follow') throw new Error('default Request.redirect should be follow');
    const rManual = new Request('https://example.com/b', { redirect: 'manual' });
    if (rManual.redirect !== 'manual') throw new Error('Request.redirect manual mismatch');
    const rCloned = rManual.clone();
    if (rCloned.redirect !== 'manual') throw new Error('cloned Request.redirect mismatch');

    // Request.bodyUsed accuracy when reading via body stream
    const rStream = new Request('https://example.com/c', { method: 'POST', body: 'hello' });
    if (rStream.bodyUsed) throw new Error('bodyUsed should start false');
    const reader = rStream.body.getReader();
    const { value } = await reader.read();
    if (new TextDecoder().decode(value) !== 'hello') throw new Error('stream read mismatch');
    if (!rStream.bodyUsed) throw new Error('bodyUsed should be true after reading body stream');
    let cloneThrew = false;
    try { rStream.clone(); } catch (e) { cloneThrew = e instanceof TypeError; }
    if (!cloneThrew) throw new Error('clone() after reading body stream should throw');
`, nil)
}

func TestFetchRequestRedirectManualAndReadableStreamBody(t *testing.T) {
	var gotBody string
	r := New(Config{
		Runtime: runtime.Config{
			Bundle: runtime.BundleBytes("", []byte(`
			globalThis.__PB_SSR__ = {
				async fetch() {
					// fetch(new Request(..., { redirect: 'manual' }))
					const manualReq = new Request('/redir', { redirect: 'manual' });
					const manualRes = await fetch(manualReq);
					if (manualRes.status !== 302) {
						throw new Error('expected 302 with redirect: manual, got ' + manualRes.status);
					}

					// fetch(url, { method: 'POST', body: ReadableStream })
					const streamBody = ReadableStream.from([
						new TextEncoder().encode('hello '),
						new TextEncoder().encode('stream'),
					]);
					const postRes = await fetch('/echo', { method: 'POST', body: streamBody });
					const text = await postRes.text();
					if (text !== 'hello stream') {
						throw new Error('echo mismatch: ' + text);
					}

					// fetch(new Request(url, { method: 'POST', body: ReadableStream }))
					const reqStreamBody = ReadableStream.from([
						new TextEncoder().encode('req '),
						new TextEncoder().encode('stream'),
					]);
					const streamReq = new Request('/echo', { method: 'POST', body: reqStreamBody });
					const reqPostRes = await fetch(streamReq);
					if (await reqPostRes.text() !== 'req stream') {
						throw new Error('Request stream echo mismatch');
					}
					if (!streamReq.bodyUsed) {
						throw new Error('streamReq.bodyUsed should be true after fetch(streamReq)');
					}

					// Exceeding MaxRequestBodyBytes on ReadableStream body
					const bigStream = ReadableStream.from([new Uint8Array(32)]);
					let tooLarge = false;
					try {
						await fetch('/echo', { method: 'POST', body: bigStream });
					} catch (e) {
						tooLarge = e instanceof TypeError;
					}
					if (!tooLarge) throw new Error('expected TypeError when ReadableStream body exceeds MaxRequestBodyBytes');

					return new Response('ok');
				}
			};
		`)).WithDevReload(),
		},
		Fetch: fetch.Config{
			AllowFetch: allowFixtureRoutes("GET /redir", "POST /echo"),
			Handler: http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				switch req.URL.Path {
				case "/redir":
					http.Redirect(w, req, "/target", http.StatusFound)
				case "/echo":
					b, _ := io.ReadAll(req.Body)
					gotBody = string(b)
					_, _ = w.Write(b)
				default:
					w.WriteHeader(http.StatusOK)
				}
			}),
		},
		MaxRequestBodyBytes: 16,
	})
	defer r.Close()

	res, err := r.Fetch(httptest.NewRequest(http.MethodGet, "/", nil), FetchOptions{})
	if err != nil {
		t.Fatalf("Fetch failed: %v", err)
	}
	b, _ := io.ReadAll(res.Body)
	_ = res.Body.Close()
	if string(b) != "ok" || gotBody != "req stream" {
		t.Fatalf("unexpected result: body=%q gotBody=%q", string(b), gotBody)
	}
}
