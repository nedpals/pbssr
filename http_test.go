package pbssr

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"github.com/nedpals/playground/pbssr/fetch"
	"github.com/nedpals/playground/pbssr/runtime"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestFetchDocument(t *testing.T) {
	bundle := filepath.Join(t.TempDir(), "entry.js")
	js := `globalThis.__PB_SSR__ = {
  default: {
    async fetch(request, context) {
      if (!(request instanceof Request) || request.headers.has('cookie')) throw new Error('unexpected request');
      if (request.method === 'HEAD') return new Response('hidden body', {
        headers: { 'x-method': request.method, 'content-length': '11' },
      });
      if (new URL(request.url).pathname !== '//path%3Fpart' || location.pathname !== '//path%3Fpart') {
        throw new Error('path escaping changed');
      }
      const aborted = new Request('/aborted', { signal: AbortSignal.abort(new Error('aborted request')) });
      if (await fetch(aborted).then(() => false, e => e.message === 'aborted request') !== true) {
        throw new Error('request signal was ignored');
      }
      if (!(await fetch('/data', { method: 'invalid method' }).then(() => false, e => e instanceof TypeError))) {
        throw new Error('invalid request did not reject');
      }
      const data = await fetch(new Request('/data', { headers: { 'x-original': 'old' } }), {
        headers: [['x-override', 'new']],
      });
      const clone = data.clone();
      if (new TextDecoder().decode(await clone.arrayBuffer()) !== 'data' ||
          !await clone.text().then(() => false, e => e instanceof TypeError)) {
        throw new Error('cloned response body semantics changed');
      }
      const headers = new Headers([['content-type', 'text/plain'], ['set-cookie', 'first=1'], ['set-cookie', 'second=2']]);
      return new Response([request.url, request.headers.get('x-request'), context.label, await data.text()].join('|'), {
        status: 201, headers,
      });
    },
  },
};`
	if err := os.WriteFile(bundle, []byte(js), 0600); err != nil {
		t.Fatal(err)
	}
	r := New(Config{
		Runtime: runtime.Config{
			Bundle: runtime.BundleFile(bundle).WithDevReload(),
		},
		Fetch: fetch.Config{
			AllowFetch: allowFixtureRoutes("GET /data"),
			Handler: http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if req.URL.Path != "/data" || req.Header.Get("Cookie") != "safe=1" ||
					req.Header.Get("X-Request") != "" || req.Header.Get("X-Original") != "" ||
					req.Header.Get("X-Override") != "new" || !IsSubrequest(req) {
					t.Errorf("unexpected subrequest: %s", req.URL)
				}
				_, _ = io.WriteString(w, "data")
			}),
		},
	})

	req := httptest.NewRequest(http.MethodGet, "https://untrusted.test//path%3Fpart?x=%26", nil)
	req.Header.Set("Cookie", "unfiltered=1")
	res, err := r.Fetch(req, FetchOptions{
		Origin:            "https://example.com",
		Context:           map[string]string{"label": "app"},
		RequestHeaders:    http.Header{"X-Request": {"forwarded"}},
		SubrequestHeaders: http.Header{"Cookie": {"safe=1"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	if want := "https://example.com//path%3Fpart?x=%26|forwarded|app|data"; string(body) != want || res.StatusCode != 201 ||
		res.Header.Get("Content-Type") != "text/plain" || res.ContentLength != int64(len(want)) {
		t.Fatalf("unexpected response: status %d, headers %v, body %q", res.StatusCode, res.Header, body)
	}
	if want := []string{"first=1", "second=2"}; !reflect.DeepEqual(res.Header.Values("Set-Cookie"), want) {
		t.Fatalf("Set-Cookie = %v, want %v", res.Header.Values("Set-Cookie"), want)
	}

	head, err := r.Fetch(httptest.NewRequest(http.MethodHead, "/", nil), FetchOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if head.Header.Get("X-Method") != "HEAD" || head.Body != http.NoBody || head.ContentLength != 11 {
		t.Fatalf("unexpected HEAD response: %v", head)
	}
	if _, err := r.Fetch(req, FetchOptions{Origin: "https://example.com/subpath"}); err == nil {
		t.Fatal("Fetch accepted a public origin with a path")
	}
}

func TestFetchNamedExportWithUnrelatedDefault(t *testing.T) {
	bundle := filepath.Join(t.TempDir(), "entry.js")
	const js = `globalThis.__PB_SSR__ = {
	  default: {},
	  fetch(request) {
	    return new Response(new Request(request, null).method);
	  },
	};`
	if err := os.WriteFile(bundle, []byte(js), 0600); err != nil {
		t.Fatal(err)
	}
	res, err := New(Config{
		Runtime: runtime.Config{
			Bundle: runtime.BundleFile(bundle).WithDevReload(),
		},
	}).Fetch(httptest.NewRequest(http.MethodGet, "/", nil), FetchOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil || string(body) != "GET" {
		t.Fatalf("got %q, %v", body, err)
	}
}

func TestFetchPostBodiesAndRequestBodyTooLarge(t *testing.T) {
	r := New(Config{
		Runtime: runtime.Config{
			Bundle: runtime.BundleBytes("", []byte(`
globalThis.__PB_SSR__ = {
  async fetch(request) {
    if (request.method === 'POST') {
      const txt = await request.text();
      return new Response(request.method + ':' + request.headers.get('content-type') + ':' + txt, { status: 200 });
    }
    return new Response('method:' + request.method, { status: 200 });
  }
};`)).WithDevReload(),
		},
		MaxRequestBodyBytes: 32,
	})

	// JSON POST
	reqJSON := httptest.NewRequest(http.MethodPost, "/submit", strings.NewReader(`{"ok":true}`))
	resJSON, err := r.Fetch(reqJSON, FetchOptions{
		RequestHeaders: http.Header{"Content-Type": {"application/json"}},
	})
	if err != nil {
		t.Fatalf("POST JSON: %v", err)
	}
	defer resJSON.Body.Close()
	bJSON, _ := io.ReadAll(resJSON.Body)
	if string(bJSON) != `POST:application/json:{"ok":true}` {
		t.Fatalf("POST JSON body = %q", bJSON)
	}

	// Form POST
	reqForm := httptest.NewRequest(http.MethodPost, "/form", strings.NewReader(`a=1&b=2`))
	resForm, err := r.Fetch(reqForm, FetchOptions{
		RequestHeaders: http.Header{"Content-Type": {"application/x-www-form-urlencoded"}},
	})
	if err != nil {
		t.Fatalf("POST form: %v", err)
	}
	defer resForm.Body.Close()
	bForm, _ := io.ReadAll(resForm.Body)
	if string(bForm) != "POST:application/x-www-form-urlencoded:a=1&b=2" {
		t.Fatalf("POST form body = %q", bForm)
	}

	// Exceeding MaxRequestBodyBytes
	reqLarge := httptest.NewRequest(http.MethodPost, "/large", strings.NewReader(strings.Repeat("x", 33)))
	if _, err := r.Fetch(reqLarge, FetchOptions{}); !errors.Is(err, ErrRequestBodyTooLarge) {
		t.Fatalf("expected ErrRequestBodyTooLarge, got %v", err)
	}

	// PUT, PATCH, DELETE, OPTIONS supported; invalid rejected
	for _, m := range []string{http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodOptions} {
		resM, err := r.Fetch(httptest.NewRequest(m, "/", nil), FetchOptions{})
		if err != nil {
			t.Fatalf("%s: %v", m, err)
		}
		bM, _ := io.ReadAll(resM.Body)
		_ = resM.Body.Close()
		if string(bM) != "method:"+m {
			t.Fatalf("%s body = %q", m, bM)
		}
	}
	if _, err := r.Fetch(httptest.NewRequest("BREW", "/", nil), FetchOptions{}); err == nil {
		t.Fatal("expected error for unsupported method BREW")
	}
}

func TestFetchBinaryStreamingRedirectAndLimits(t *testing.T) {
	r := New(Config{
		Runtime: runtime.Config{
			Bundle: runtime.BundleBytes("", []byte(`
globalThis.__PB_SSR__ = {
  async fetch(request) {
    const path = new URL(request.url).pathname;
    if (path === '/binary') {
      return new Response(new Uint8Array([0x89, 0x50, 0x4E, 0x47, 0xFF, 0x00]), {
        status: 200,
        headers: { 'content-type': 'image/png' },
      });
    }
    if (path === '/stream') {
      const stream = new ReadableStream({
        start(controller) {
          const enc = new TextEncoder();
          controller.enqueue(enc.encode('chunk1-'));
          const ch = new MessageChannel();
          ch.port1.onmessage = () => {
            controller.enqueue(enc.encode('chunk2'));
            setTimeout(() => controller.close(), 0);
          };
          ch.port2.postMessage('go');
        }
      });
      return new Response(stream, { status: 200 });
    }
    if (path === '/redirect') {
      return Response.redirect('/login', 302);
    }
    if (path === '/handler-override') {
      const sub = await globalThis.fetch('/sub');
      return new Response(await sub.text(), { status: 200 });
    }
    if (path === '/too-large') {
      return new Response('12345678901234567890', { status: 200 });
    }
    return new Response('not-found', { status: 404 });
  }
};`)).WithDevReload(),
		},
		Fetch: fetch.Config{
			AllowFetch: allowFixtureRoutes("GET /sub"),
			Handler: http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				_, _ = io.WriteString(w, "default")
			}),
		},
		MaxResponseBodyBytes: 16,
	})

	// Binary response preserved byte-for-byte
	resBin, err := r.Fetch(httptest.NewRequest(http.MethodGet, "/binary", nil), FetchOptions{})
	if err != nil {
		t.Fatalf("binary: %v", err)
	}
	defer resBin.Body.Close()
	gotBin, _ := io.ReadAll(resBin.Body)
	wantBin := []byte{0x89, 0x50, 0x4E, 0x47, 0xFF, 0x00}
	if !bytes.Equal(gotBin, wantBin) || resBin.ContentLength != int64(len(wantBin)) {
		t.Fatalf("binary = %x (len %d), want %x", gotBin, resBin.ContentLength, wantBin)
	}

	// ReadableStream with MessageChannel + setTimeout(..., 0)
	resStream, err := r.Fetch(httptest.NewRequest(http.MethodGet, "/stream", nil), FetchOptions{})
	if err != nil {
		t.Fatalf("stream: %v", err)
	}
	defer resStream.Body.Close()
	gotStream, _ := io.ReadAll(resStream.Body)
	if string(gotStream) != "chunk1-chunk2" {
		t.Fatalf("stream = %q, want %q", gotStream, "chunk1-chunk2")
	}

	// Null-body 302 redirect
	resRedir, err := r.Fetch(httptest.NewRequest(http.MethodGet, "/redirect", nil), FetchOptions{})
	if err != nil {
		t.Fatalf("redirect: %v", err)
	}
	defer resRedir.Body.Close()
	gotRedir, _ := io.ReadAll(resRedir.Body)
	if resRedir.StatusCode != 302 || resRedir.Header.Get("Location") != "/login" || len(gotRedir) != 0 || resRedir.ContentLength != 0 {
		t.Fatalf("redirect = status %d loc %q body %q len %d", resRedir.StatusCode, resRedir.Header.Get("Location"), gotRedir, resRedir.ContentLength)
	}

	// FetchOptions.Handler override
	resOverride, err := r.Fetch(httptest.NewRequest(http.MethodGet, "/handler-override", nil), FetchOptions{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			_, _ = io.WriteString(w, "override")
		}),
	})
	if err != nil {
		t.Fatalf("handler override: %v", err)
	}
	defer resOverride.Body.Close()
	gotOverride, _ := io.ReadAll(resOverride.Body)
	if string(gotOverride) != "override" {
		t.Fatalf("override = %q, want %q", gotOverride, "override")
	}

	// MaxResponseBodyBytes enforcement
	if _, err := r.Fetch(httptest.NewRequest(http.MethodGet, "/too-large", nil), FetchOptions{}); !errors.Is(err, ErrResponseBodyTooLarge) {
		t.Fatalf("expected ErrResponseBodyTooLarge, got %v", err)
	}
}

type recordingResponseWriter struct {
	mu      sync.Mutex
	header  http.Header
	status  int
	buf     bytes.Buffer
	flushes int
	onFlush func(total string, flushes int)
}

func newRecordingResponseWriter(onFlush func(string, int)) *recordingResponseWriter {
	return &recordingResponseWriter{
		header:  make(http.Header),
		onFlush: onFlush,
	}
}

func (w *recordingResponseWriter) Header() http.Header {
	return w.header
}

func (w *recordingResponseWriter) WriteHeader(statusCode int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.status == 0 {
		w.status = statusCode
	}
}

func (w *recordingResponseWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.buf.Write(p)
}

func (w *recordingResponseWriter) Flush() {
	w.mu.Lock()
	w.flushes++
	total := w.buf.String()
	flushes := w.flushes
	cb := w.onFlush
	w.mu.Unlock()
	if cb != nil {
		cb(total, flushes)
	}
}

func TestServeFetchIncrementalStreaming(t *testing.T) {
	gateEntered := make(chan struct{})
	gateRelease := make(chan struct{})

	r := New(Config{
		Runtime: runtime.Config{
			Bundle: runtime.BundleBytes("", []byte(`
globalThis.__PB_SSR__ = {
  async fetch() {
    const stream = new ReadableStream({
      async start(controller) {
        const enc = new TextEncoder();
        controller.enqueue(enc.encode('shell-'));
        const res = await globalThis.fetch('/gate');
        controller.enqueue(enc.encode(await res.text()));
        controller.close();
      }
    });
    return new Response(stream, {
      status: 200,
      headers: {
        'content-type': 'text/html; charset=utf-8',
        'cache-control': 'public, max-age=60',
        'set-cookie': 'a=1',
        'vary': 'Accept-Language',
      }
    });
  }
};`)).WithDevReload(),
			RenderTimeout: 2 * time.Second,
		},
		Fetch: fetch.Config{
			AllowFetch: allowFixtureRoutes("GET /gate"),
			Handler: http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if req.URL.Path == "/gate" {
					close(gateEntered)
					select {
					case <-gateRelease:
						_, _ = io.WriteString(w, "resolved")
					case <-req.Context().Done():
						http.Error(w, "canceled", http.StatusRequestTimeout)
					}
				}
			}),
		},
	})
	defer r.Close()

	firstFlush := make(chan string, 4)
	rw := newRecordingResponseWriter(func(total string, flushes int) {
		firstFlush <- total
	})

	rw.Header().Set("Cache-Control", "no-store")
	rw.Header().Add("Vary", "Cookie")
	rw.Header().Add("Set-Cookie", "host=1")

	serveErr := make(chan error, 1)
	go func() {
		serveErr <- r.ServeFetch(rw, httptest.NewRequest(http.MethodGet, "/", nil), FetchOptions{})
	}()

	// Chunk 1 must be written and flushed BEFORE /gate is released.
	select {
	case got := <-firstFlush:
		if got != "shell-" {
			t.Fatalf("first flushed body = %q, want %q", got, "shell-")
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for first flushed chunk")
	}

	select {
	case <-gateEntered:
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for /gate subrequest")
	}

	close(gateRelease)

	if err := <-serveErr; err != nil {
		t.Fatalf("ServeFetch: %v", err)
	}

	rw.mu.Lock()
	defer rw.mu.Unlock()
	if rw.status != http.StatusOK {
		t.Fatalf("status = %d, want 200", rw.status)
	}
	if rw.buf.String() != "shell-resolved" {
		t.Fatalf("final body = %q, want %q", rw.buf.String(), "shell-resolved")
	}
	if got := rw.Header().Get("Cache-Control"); got != "private, no-store" {
		t.Fatalf("Cache-Control = %q, want private, no-store", got)
	}
	if got := rw.Header().Values("Vary"); !reflect.DeepEqual(got, []string{"Cookie", "Accept-Language"}) {
		t.Fatalf("unexpected Vary values %v", got)
	}
	if rw.flushes < 2 {
		t.Fatalf("flushes = %d, want >= 2", rw.flushes)
	}
	if rw.header.Get("Content-Type") != "text/html; charset=utf-8" || !reflect.DeepEqual(rw.header.Values("Set-Cookie"), []string{"host=1", "a=1"}) {
		t.Fatalf("unexpected headers: %v", rw.header)
	}
}

func TestFetchIncomingMultipartFormData(t *testing.T) {
	r := New(Config{
		Runtime: runtime.Config{
			Bundle: runtime.BundleBytes("", []byte(`globalThis.__PB_SSR__={async fetch(req){
 const fd=await req.formData();
 if (fd.getAll('title').join('|')!=='first|second') throw new Error('repeated fields lost');
 const file=fd.get('upload');
 if (!(file instanceof File) || file.name!=='test.bin' || file.type!=='application/octet-stream') throw new Error('file metadata lost');
 if (Array.from(new Uint8Array(await file.arrayBuffer())).join(',')!=='0,255,13,10') throw new Error('binary file corrupted');
 if (!await req.formData().then(()=>false,e=>e instanceof TypeError)) throw new Error('body reused');
 const response=new Response(await new Request('/copy',{method:'POST',body:'name=one&name=two',headers:{'content-type':'application/x-www-form-urlencoded'}}).text(),{headers:{'content-type':'application/x-www-form-urlencoded'}});
 if ((await response.formData()).getAll('name').join('|')!=='one|two') throw new Error('response formData failed');
 return new Response('ok');
}};`)).WithDevReload(),
		},
	})
	defer r.Close()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	mw.WriteField("title", "first")
	mw.WriteField("title", "second")
	part, err := mw.CreateFormFile("upload", "test.bin")
	if err != nil {
		t.Fatal(err)
	}
	part.Write([]byte{0, 255, 13, 10})
	mw.Close()
	req := httptest.NewRequest("POST", "/", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	res, err := r.Fetch(req, FetchOptions{RequestHeaders: req.Header})
	if err != nil {
		t.Fatal(err)
	}
	if got := readBodyString(t, res); got != "ok" {
		t.Fatal(got)
	}
}

func TestFormDataRejectsInvalidContentTypes(t *testing.T) {
	r := New(Config{
		Runtime: runtime.Config{
			Bundle: runtime.BundleBytes("", []byte(`globalThis.__PB_SSR__={async fetch(){
 for(const type of ['multipart/form-data','application/json','multipart/form-data; boundary=x']) {
  const r=new Response('--broken',{headers:{'content-type':type}});
  if(!await r.formData().then(()=>false,e=>e instanceof TypeError)) throw new Error('invalid form accepted: '+type);
 }
 return new Response('ok');}};`)).WithDevReload(),
		},
	})
	defer r.Close()
	res, err := r.Fetch(httptest.NewRequest("GET", "/", nil), FetchOptions{})
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
}

func TestFetchAbortCancelsActiveHandler(t *testing.T) {
	started, canceled := make(chan struct{}), make(chan struct{})
	r := New(Config{
		Runtime: runtime.Config{
			Bundle: runtime.BundleBytes("", []byte(`globalThis.__PB_SSR__={async fetch(){
 const controller=new AbortController();
 const pending=fetch('/slow',{signal:controller.signal});
 await fetch('/started');
 controller.abort(new Error('stop now'));
 const message=await pending.then(()=> 'not aborted',e=>e.message);
 return new Response(message);
}};`)).WithDevReload(),
			RenderTimeout: time.Second,
		},
		Fetch: fetch.Config{
			AllowFetch: allowFixtureRoutes("GET /slow", "GET /started"),
			Handler: http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if req.URL.Path == "/started" {
					select {
					case <-started:
					case <-req.Context().Done():
					}
					return
				}
				close(started)
				<-req.Context().Done()
				close(canceled)
			}),
		},
	})
	defer r.Close()
	res, err := r.Fetch(httptest.NewRequest("GET", "/", nil), FetchOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if got := readBodyString(t, res); got != "stop now" {
		t.Fatal(got)
	}
	select {
	case <-canceled:
	case <-time.After(time.Second):
		t.Fatal("handler not canceled")
	}
}

func TestFetchAbortDoesNotWaitForUncooperativeHandler(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	r := New(Config{
		Runtime: runtime.Config{
			Bundle: runtime.BundleBytes("", []byte(`globalThis.__PB_SSR__={async fetch(){
 const c=new AbortController();const pending=fetch('/slow',{signal:c.signal});
 c.abort();await pending.catch(()=>{});return new Response('done');
}};`)).WithDevReload(),
			RenderTimeout: 2 * time.Second,
		},
		Fetch: fetch.Config{
			AllowFetch: allowFixtureRoutes("GET /slow"),
			Handler:    http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-release }),
		},
	})
	defer r.Close()
	result := make(chan error, 1)
	go func() {
		res, err := r.Fetch(httptest.NewRequest("GET", "/", nil), FetchOptions{})
		if err == nil {
			res.Body.Close()
		}
		result <- err
	}()
	select {
	case err := <-result:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("abort waited for handler completion")
	}
}

func TestFetchAcceptsPortableFunctionEntries(t *testing.T) {
	for _, source := range []string{
		`globalThis.__PB_SSR__={default:async function(request,context){return new Response(context.message+':'+new URL(request.url).pathname)}};`,
		`globalThis.__PB_SSR__=function(request,context){return Promise.resolve(new Response(context.message+':'+new URL(request.url).pathname))};`,
	} {
		r := New(Config{
			Runtime: runtime.Config{
				Bundle: runtime.BundleBytes("", []byte(source)).WithDevReload(),
			},
		})
		res, err := r.Fetch(httptest.NewRequest("GET", "/portable", nil), FetchOptions{Context: map[string]string{"message": "hello"}})
		r.Close()
		if err != nil {
			t.Fatal(err)
		}
		if got := readBodyString(t, res); got != "hello:/portable" {
			t.Fatal(got)
		}
	}
}

func TestOutboundFetchSecurityAndFeatures(t *testing.T) {
	// 1. Default Transport blocks permitted loopback and link-local destinations at dial time
	extSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		_, _ = w.Write([]byte("external-ok"))
	}))
	defer extSrv.Close()

	rDefaultSSRF := New(Config{
		Runtime: runtime.Config{
			Bundle: runtime.BundleBytes("", []byte(fmt.Sprintf(`globalThis.__PB_SSR__={async fetch(){
			const results = [];
			for (const target of [%q, 'http://169.254.10.20/fixture']) {
				try {
					await fetch(target);
					results.push('unexpected-success');
				} catch (e) {
					results.push(e instanceof TypeError && e.message.includes('SSRF protection') ? 'ssrf-blocked' : ('wrong:' + e.message));
				}
			}
			return new Response(results.join(','));
		}};`, extSrv.URL))).WithDevReload(),
		},
		Fetch: fetch.Config{
			AllowOutboundFetch: func(r *http.Request) bool {
				return r.URL.String() == extSrv.URL+"/" || r.URL.String() == "http://169.254.10.20/fixture"
			},
		},
	})
	res, err := rDefaultSSRF.Fetch(httptest.NewRequest("GET", "/", nil), FetchOptions{})
	rDefaultSSRF.Close()
	if err != nil {
		t.Fatal(err)
	}
	if got := readBodyString(t, res); got != "ssrf-blocked,ssrf-blocked" {
		t.Fatalf("default SSRF protection got %q, want ssrf-blocked,ssrf-blocked", got)
	}

	// 2. DisableOutboundFetch: true rejects all cross-origin requests even before dialing (even with Transport set)
	dialed := false
	rDisabled := New(Config{
		Runtime: runtime.Config{
			Bundle: runtime.BundleBytes("", []byte(`globalThis.__PB_SSR__={async fetch(){
			try {
				await fetch('https://example.com/api');
				return new Response('unexpected-success');
			} catch (e) {
				return new Response(e instanceof TypeError ? 'disabled' : 'wrong-err');
			}
		}};`)).WithDevReload(),
		},
		Fetch: fetch.Config{
			DisableOutboundFetch: true,
			AllowOutboundFetch:   func(r *http.Request) bool { return r.URL.Host == "example.com" },
			Transport: roundTripperFunc(func(req *http.Request) (*http.Response, error) {
				dialed = true
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("nope"))}, nil
			}),
		},
	})
	res, err = rDisabled.Fetch(httptest.NewRequest("GET", "/", nil), FetchOptions{})
	rDisabled.Close()
	if err != nil {
		t.Fatal(err)
	}
	if got := readBodyString(t, res); got != "disabled" || dialed {
		t.Fatalf("DisableOutboundFetch got %q (dialed=%v), want disabled (dialed=false)", got, dialed)
	}

	// 3. Explicit permission and a custom transport reach the test server without Config.Handler;
	//    does not leak host SubrequestHeaders; allows JS Authorization header on outbound request.
	var seenHostSecret, seenCookie, seenAuth string
	apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		seenHostSecret = req.Header.Get("X-Host-Secret")
		seenCookie = req.Header.Get("Cookie")
		seenAuth = req.Header.Get("Authorization")
		_, _ = w.Write([]byte("from-api"))
	}))
	defer apiSrv.Close()

	rOutboundOnly := New(Config{
		Runtime: runtime.Config{
			Bundle: runtime.BundleBytes("", []byte(fmt.Sprintf(`globalThis.__PB_SSR__={async fetch(){
			const res = await fetch(%q, { headers: { Authorization: 'Bearer api-token' } });
			return new Response(await res.text());
		}};`, apiSrv.URL))).WithDevReload(),
		},
		Fetch: fetch.Config{
			Transport:          apiSrv.Client().Transport,
			AllowOutboundFetch: func(r *http.Request) bool { return r.URL.String() == apiSrv.URL+"/" },
		},
	})
	res, err = rOutboundOnly.Fetch(httptest.NewRequest("GET", "/", nil), FetchOptions{
		SubrequestHeaders: http.Header{
			"X-Host-Secret": {"top-secret"},
			"Cookie":        {"session=host"},
		},
	})
	rOutboundOnly.Close()
	if err != nil {
		t.Fatal(err)
	}
	if got := readBodyString(t, res); got != "from-api" {
		t.Fatalf("outbound-only got %q, want from-api", got)
	}
	if seenHostSecret != "" || seenCookie != "" {
		t.Fatalf("host headers leaked to outbound: secret=%q cookie=%q", seenHostSecret, seenCookie)
	}
	if seenAuth != "Bearer api-token" {
		t.Fatalf("expected JS Authorization header on outbound, got %q", seenAuth)
	}

	// 4. AllowOutboundFetch restricts cross-origin requests
	rAllowlist := New(Config{
		Runtime: runtime.Config{
			Bundle: runtime.BundleBytes("", []byte(fmt.Sprintf(`globalThis.__PB_SSR__={async fetch(){
			const okRes = await fetch(%q);
			let denied = false;
			try { await fetch(%q); } catch (e) { denied = e instanceof TypeError; }
			if (!denied) throw new Error('disallowed path should reject');
			return new Response(await okRes.text());
		}};`, extSrv.URL+"/allowed", extSrv.URL+"/denied"))).WithDevReload(),
		},
		Fetch: fetch.Config{
			Transport: extSrv.Client().Transport,
			AllowOutboundFetch: func(req *http.Request) bool {
				return req.URL.String() == extSrv.URL+"/allowed"
			},
		},
	})
	res, err = rAllowlist.Fetch(httptest.NewRequest("GET", "/", nil), FetchOptions{})
	rAllowlist.Close()
	if err != nil {
		t.Fatal(err)
	}
	if got := readBodyString(t, res); got != "external-ok" {
		t.Fatalf("allowlist got %q, want external-ok", got)
	}

	// 5. Cross-origin redirect strips Authorization and Cookie
	var hop2Auth, hop2Cookie string
	hop2Srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		hop2Auth = req.Header.Get("Authorization")
		hop2Cookie = req.Header.Get("Cookie")
		_, _ = w.Write([]byte("hop2"))
	}))
	defer hop2Srv.Close()
	hop1Srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		http.Redirect(w, req, hop2Srv.URL+"/final", http.StatusFound)
	}))
	defer hop1Srv.Close()

	rRedirectStrip := New(Config{
		Runtime: runtime.Config{
			Bundle: runtime.BundleBytes("", []byte(fmt.Sprintf(`globalThis.__PB_SSR__={async fetch(){
			const res = await fetch(%q, { headers: { Authorization: 'Bearer s3cr3t', Cookie: 'a=1' } });
			return new Response(await res.text());
		}};`, hop1Srv.URL+"/start"))).WithDevReload(),
		},
		Fetch: fetch.Config{
			Transport: hop1Srv.Client().Transport,
			AllowOutboundFetch: func(r *http.Request) bool {
				return r.URL.String() == hop1Srv.URL+"/start" || r.URL.String() == hop2Srv.URL+"/final"
			},
		},
	})
	res, err = rRedirectStrip.Fetch(httptest.NewRequest("GET", "/", nil), FetchOptions{})
	rRedirectStrip.Close()
	if err != nil {
		t.Fatal(err)
	}
	if got := readBodyString(t, res); got != "hop2" {
		t.Fatalf("redirect strip got %q, want hop2", got)
	}
	if hop2Auth != "" || hop2Cookie != "" {
		t.Fatalf("cross-origin redirect leaked credentials: auth=%q cookie=%q", hop2Auth, hop2Cookie)
	}

	// 6. Same-origin -> blocked external host redirect is rejected
	rSameToExt := New(Config{
		Runtime: runtime.Config{
			Bundle: runtime.BundleBytes("", []byte(`globalThis.__PB_SSR__={async fetch(){
			try {
				await fetch('/go-external');
				return new Response('should-have-failed');
			} catch (e) {
				return new Response(e instanceof TypeError ? 'blocked-redirect' : 'wrong');
			}
		}};`)).WithDevReload(),
		},
		Fetch: fetch.Config{
			AllowFetch:         allowFixtureRoutes("GET /go-external"),
			AllowOutboundFetch: func(req *http.Request) bool { return false },
			Handler: http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				http.Redirect(w, req, extSrv.URL+"/blocked", http.StatusFound)
			}),
		},
	})
	res, err = rSameToExt.Fetch(httptest.NewRequest("GET", "/", nil), FetchOptions{})
	rSameToExt.Close()
	if err != nil {
		t.Fatal(err)
	}
	if got := readBodyString(t, res); got != "blocked-redirect" {
		t.Fatalf("same->ext redirect got %q, want blocked-redirect", got)
	}

	// 7. External -> same-origin redirect respects AllowFetch
	extToSameSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		http.Redirect(w, req, "http://127.0.0.1/internal-secret", http.StatusFound)
	}))
	defer extToSameSrv.Close()

	rExtToSame := New(Config{
		Runtime: runtime.Config{
			Bundle: runtime.BundleBytes("", []byte(fmt.Sprintf(`globalThis.__PB_SSR__={async fetch(){
			try {
				await fetch(%q);
				return new Response('should-have-failed');
			} catch (e) {
				return new Response(e instanceof TypeError ? 'ssrf-blocked' : 'wrong');
			}
		}};`, extToSameSrv.URL))).WithDevReload(),
		},
		Fetch: fetch.Config{
			Transport:          extToSameSrv.Client().Transport,
			AllowOutboundFetch: func(r *http.Request) bool { return r.URL.String() == extToSameSrv.URL+"/" },
			Handler: http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				_, _ = w.Write([]byte("internal"))
			}),
			AllowFetch: func(req *http.Request) bool {
				return req.URL.Path != "/internal-secret"
			},
		},
	})
	res, err = rExtToSame.Fetch(httptest.NewRequest("GET", "/", nil), FetchOptions{})
	rExtToSame.Close()
	if err != nil {
		t.Fatal(err)
	}
	if got := readBodyString(t, res); got != "ssrf-blocked" {
		t.Fatalf("ext->same SSRF redirect got %q, want ssrf-blocked", got)
	}

	// 8. MaxFetchResponseBytes enforced on outbound response
	bigSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		_, _ = w.Write(bytes.Repeat([]byte("x"), 64))
	}))
	defer bigSrv.Close()

	rMaxBytes := New(Config{
		Runtime: runtime.Config{
			Bundle: runtime.BundleBytes("", []byte(fmt.Sprintf(`globalThis.__PB_SSR__={async fetch(){
			try {
				await fetch(%q);
				return new Response('too-big-allowed');
			} catch (e) {
				return new Response(e instanceof TypeError ? 'limit-enforced' : 'wrong');
			}
		}};`, bigSrv.URL))).WithDevReload(),
		},
		Fetch: fetch.Config{
			Transport:             bigSrv.Client().Transport,
			AllowOutboundFetch:    func(r *http.Request) bool { return r.URL.String() == bigSrv.URL+"/" },
			MaxFetchResponseBytes: 16,
		},
	})
	res, err = rMaxBytes.Fetch(httptest.NewRequest("GET", "/", nil), FetchOptions{})
	rMaxBytes.Close()
	if err != nil {
		t.Fatal(err)
	}
	if got := readBodyString(t, res); got != "limit-enforced" {
		t.Fatalf("max bytes got %q, want limit-enforced", got)
	}

	// 9. AbortSignal / RenderTimeout cancels slow outbound request
	slowStarted := make(chan struct{})
	slowCanceled := make(chan struct{})
	slowSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		select {
		case <-slowStarted:
		default:
			close(slowStarted)
		}
		<-req.Context().Done()
		select {
		case <-slowCanceled:
		default:
			close(slowCanceled)
		}
	}))
	defer slowSrv.Close()

	rTimeout := New(Config{
		Runtime: runtime.Config{
			Bundle: runtime.BundleBytes("", []byte(fmt.Sprintf(`globalThis.__PB_SSR__={async fetch(){
			await fetch(%q);
			return new Response('ok');
		}};`, slowSrv.URL))).WithDevReload(),
			RenderTimeout: 150 * time.Millisecond,
		},
		Fetch: fetch.Config{
			Transport:          slowSrv.Client().Transport,
			AllowOutboundFetch: func(r *http.Request) bool { return r.URL.String() == slowSrv.URL+"/" },
		},
	})
	_, err = rTimeout.Fetch(httptest.NewRequest("GET", "/", nil), FetchOptions{})
	rTimeout.Close()
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected DeadlineExceeded, got %v", err)
	}
	select {
	case <-slowCanceled:
	case <-time.After(time.Second):
		t.Fatal("slow outbound request was not canceled on RenderTimeout")
	}
}

type roundTripperFunc func(*http.Request) (*http.Response, error)

func (f roundTripperFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}
