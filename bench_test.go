package pbssr

import (
	"context"
	"github.com/nedpals/playground/pbssr/fetch"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	goruntime "runtime"
	"testing"
	"time"

	"github.com/nedpals/playground/pbssr/runtime"
)

func BenchmarkRenderWarmPool(b *testing.B) {
	r := New(Config{
		Runtime: runtime.Config{
			Bundle: runtime.BundleBytes("", []byte(`
globalThis.__PB_SSR__ = {
  async fetch(request) {
    const url = new URL(request.url).pathname;
    return new Response('<main>' + url + '</main>', {
      status: 200,
      headers: { 'content-type': 'text/html; charset=utf-8' }
    });
  }
};`)).WithDevReload(),
			PoolSize: 4,
		},
	})
	defer r.Close()
	if err := r.Warmup(context.Background(), 4); err != nil {
		b.Fatal(err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		req := httptest.NewRequest(http.MethodGet, "/bench", nil)
		res, err := r.Fetch(req, FetchOptions{Policy: RenderPolicy{Visibility: Public, Isolation: IsolationAllowPooled}})
		if err != nil {
			b.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, res.Body)
		_ = res.Body.Close()
		if res.StatusCode != http.StatusOK {
			b.Fatalf("unexpected status %d", res.StatusCode)
		}
	}
}

func BenchmarkFetchDocumentWarmPool(b *testing.B) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/item", func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":42,"name":"pbssr"}`)
	})

	r := New(Config{
		Runtime: runtime.Config{
			Bundle: runtime.BundleBytes("", []byte(`
globalThis.__PB_SSR__ = {
  async fetch(request) {
    const resp = await globalThis.fetch('/api/item');
    const data = await resp.json();
    return new Response('<h1>' + data.name + '</h1>', {
      status: 200,
      headers: { 'content-type': 'text/html; charset=utf-8' }
    });
  }
};`)).WithDevReload(),
			PoolSize: 4,
		},
		Fetch: fetch.Config{
			AllowFetch: allowFixtureRoutes("GET /api/item"),
			Handler:    mux,
		},
	})
	defer r.Close()
	if err := r.Warmup(context.Background(), 4); err != nil {
		b.Fatal(err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		req := httptest.NewRequest(http.MethodGet, "/items/42", nil)
		res, err := r.Fetch(req, FetchOptions{Policy: RenderPolicy{Visibility: Public, Isolation: IsolationAllowPooled}})
		if err != nil {
			b.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, res.Body)
		_ = res.Body.Close()
	}
}

func BenchmarkFetchStreamingResponse(b *testing.B) {
	r := New(Config{
		Runtime: runtime.Config{
			Bundle: runtime.BundleBytes("", []byte(`
globalThis.__PB_SSR__ = {
  async fetch() {
    const stream = new ReadableStream({
      start(controller) {
        const enc = new TextEncoder();
        controller.enqueue(enc.encode('<!doctype html><html><body>'));
        setTimeout(() => {
          controller.enqueue(enc.encode('<div id="app">streamed</div>'));
          controller.enqueue(enc.encode('</body></html>'));
          controller.close();
        }, 0);
      }
    });
    return new Response(stream, {
      status: 200,
      headers: { 'content-type': 'text/html; charset=utf-8' }
    });
  }
};`)).WithDevReload(),
			PoolSize: 4,
		},
	})
	defer r.Close()
	if err := r.Warmup(context.Background(), 4); err != nil {
		b.Fatal(err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		req := httptest.NewRequest(http.MethodGet, "/stream", nil)
		res, err := r.Fetch(req, FetchOptions{Policy: RenderPolicy{Visibility: Public, Isolation: IsolationAllowPooled}})
		if err != nil {
			b.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, res.Body)
		_ = res.Body.Close()
	}
}

func BenchmarkColdVMInit(b *testing.B) {
	r := New(Config{
		Runtime: runtime.Config{
			Bundle: runtime.BundleBytes("", []byte(`
globalThis.__PB_SSR__ = {
  fetch(request) {
    return new Response(new URL(request.url).pathname, { status: 200 });
  }
};`)).WithDevReload(),
		},
	})
	defer r.Close()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		req := httptest.NewRequest(http.MethodGet, "/cold", nil)
		res, err := r.Fetch(req, FetchOptions{})
		if err != nil {
			b.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, res.Body)
		_ = res.Body.Close()
	}
}

func BenchmarkRenderParallel(b *testing.B) {
	r := New(Config{
		Runtime: runtime.Config{
			Bundle: runtime.BundleBytes("", []byte(`
globalThis.__PB_SSR__ = {
  async fetch(request) {
    return new Response('<p>' + new URL(request.url).pathname + '</p>', { status: 200 });
  }
};`)).WithDevReload(),
			PoolSize: 8,
		},
	})
	defer r.Close()
	if err := r.Warmup(context.Background(), 8); err != nil {
		b.Fatal(err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			req := httptest.NewRequest(http.MethodGet, "/parallel", nil)
			res, err := r.Fetch(req, FetchOptions{Policy: RenderPolicy{Visibility: Public, Isolation: IsolationAllowPooled}})
			if err != nil {
				b.Fatal(err)
			}
			_, _ = io.Copy(io.Discard, res.Body)
			_ = res.Body.Close()
			if res.StatusCode != http.StatusOK {
				b.Fatalf("unexpected status %d", res.StatusCode)
			}
		}
	})
}

func BenchmarkFetchParallelSubrequests(b *testing.B) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/a", func(w http.ResponseWriter, req *http.Request) {
		_, _ = io.WriteString(w, `{"v":"a"}`)
	})
	mux.HandleFunc("/api/b", func(w http.ResponseWriter, req *http.Request) {
		_, _ = io.WriteString(w, `{"v":"b"}`)
	})
	mux.HandleFunc("/api/c", func(w http.ResponseWriter, req *http.Request) {
		_, _ = io.WriteString(w, `{"v":"c"}`)
	})

	r := New(Config{
		Runtime: runtime.Config{
			Bundle: runtime.BundleBytes("", []byte(`
globalThis.__PB_SSR__ = {
  async fetch() {
    const resps = await Promise.all([
      fetch('/api/a'),
      fetch('/api/b'),
      fetch('/api/c'),
    ]);
    const items = await Promise.all(resps.map(r => r.json()));
    return new Response(items.map(i => i.v).join(','), { status: 200 });
  }
};`)).WithDevReload(),
			PoolSize: 4,
		},
		Fetch: fetch.Config{
			AllowFetch: allowFixtureRoutes("GET /api/a", "GET /api/b", "GET /api/c"),
			Handler:    mux,
		},
	})
	defer r.Close()
	if err := r.Warmup(context.Background(), 4); err != nil {
		b.Fatal(err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		res, err := r.Fetch(req, FetchOptions{Policy: RenderPolicy{Visibility: Public, Isolation: IsolationAllowPooled}})
		if err != nil {
			b.Fatal(err)
		}
		body, _ := io.ReadAll(res.Body)
		_ = res.Body.Close()
		if string(body) != "a,b,c" {
			b.Fatalf("unexpected html %q", string(body))
		}
	}
}

type discardFlushWriter struct {
	header http.Header
}

func (w *discardFlushWriter) Header() http.Header         { return w.header }
func (w *discardFlushWriter) WriteHeader(int)             {}
func (w *discardFlushWriter) Write(p []byte) (int, error) { return len(p), nil }
func (w *discardFlushWriter) Flush()                      {}

func BenchmarkServeFetchStreaming(b *testing.B) {
	r := New(Config{
		Runtime: runtime.Config{
			Bundle: runtime.BundleBytes("", []byte(`
globalThis.__PB_SSR__ = {
  async fetch() {
    const stream = new ReadableStream({
      start(controller) {
        const enc = new TextEncoder();
        controller.enqueue(enc.encode('<!doctype html><html><body>'));
        setTimeout(() => {
          controller.enqueue(enc.encode('<div id="app">streamed</div>'));
          controller.enqueue(enc.encode('</body></html>'));
          controller.close();
        }, 0);
      }
    });
    return new Response(stream, {
      status: 200,
      headers: { 'content-type': 'text/html; charset=utf-8' }
    });
  }
};`)).WithDevReload(),
			PoolSize: 4,
		},
	})
	defer r.Close()
	if err := r.Warmup(context.Background(), 4); err != nil {
		b.Fatal(err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		req := httptest.NewRequest(http.MethodGet, "/stream", nil)
		rw := &discardFlushWriter{header: make(http.Header)}
		if err := r.ServeFetch(rw, req, FetchOptions{Policy: RenderPolicy{Visibility: Public, Isolation: IsolationAllowPooled}}); err != nil {
			b.Fatal(err)
		}
	}
}

var matchedSSRBundle = []byte(`
globalThis.__PB_SSR__ = {
  async fetch(request) {
    const url = new URL(request.url);
    return new Response(
      '<!doctype html><html><body><div id="app">' + url.pathname + '</div></body></html>',
      {
        status: 200,
        headers: { 'content-type': 'text/html; charset=utf-8' }
      }
    );
  }
};`)

// BenchmarkColdCompileAndVMInit measures compiling the JS bundle from source,
// initializing a cold Goja VM, and serving one Fetch request end-to-end.
func BenchmarkColdCompileAndVMInit(b *testing.B) {
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		r := New(Config{
			Runtime: runtime.Config{
				Bundle: runtime.BundleBytes("", matchedSSRBundle).WithDevReload(),
			},
		})
		req := httptest.NewRequest(http.MethodGet, "/cold-compile", nil)
		res, err := r.Fetch(req, FetchOptions{Policy: RenderPolicy{Visibility: Public}})
		if err != nil {
			_ = r.Close()
			b.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, res.Body)
		_ = res.Body.Close()
		_ = r.Close()
		if res.StatusCode != http.StatusOK {
			b.Fatalf("unexpected status %d", res.StatusCode)
		}
	}
}

// BenchmarkSSRMatchedFresh measures fresh-VM SSR on matchedSSRBundle for an
// apples-to-apples comparison against BenchmarkSSRMatchedPooled.
func BenchmarkSSRMatchedFresh(b *testing.B) {
	r := New(Config{
		Runtime: runtime.Config{
			Bundle: runtime.BundleBytes("", matchedSSRBundle).WithDevReload(),
		},
	})
	defer r.Close()
	if err := r.Validate(context.Background()); err != nil {
		b.Fatal(err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		req := httptest.NewRequest(http.MethodGet, "/matched", nil)
		res, err := r.Fetch(req, FetchOptions{Policy: RenderPolicy{Visibility: Public}})
		if err != nil {
			b.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, res.Body)
		_ = res.Body.Close()
		if res.StatusCode != http.StatusOK {
			b.Fatalf("unexpected status %d", res.StatusCode)
		}
	}
}

// BenchmarkSSRMatchedFreshParallel measures concurrent fresh-VM SSR on
// matchedSSRBundle under production defaults.
func BenchmarkSSRMatchedFreshParallel(b *testing.B) {
	r := New(Config{
		Runtime: runtime.Config{
			Bundle: runtime.BundleBytes("", matchedSSRBundle).WithDevReload(),
		},
	})
	defer r.Close()
	if err := r.Validate(context.Background()); err != nil {
		b.Fatal(err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			req := httptest.NewRequest(http.MethodGet, "/matched", nil)
			res, err := r.Fetch(req, FetchOptions{Policy: RenderPolicy{Visibility: Public}})
			if err != nil {
				b.Fatal(err)
			}
			_, _ = io.Copy(io.Discard, res.Body)
			_ = res.Body.Close()
			if res.StatusCode != http.StatusOK {
				b.Fatalf("unexpected status %d", res.StatusCode)
			}
		}
	})
}

// BenchmarkFetchLargeUploadPooled measures an exact 1 MiB request body under
// the default Fetch request and aggregate byte budgets.
func BenchmarkFetchLargeUploadPooled(b *testing.B) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/upload", func(w http.ResponseWriter, req *http.Request) {
		n, err := io.Copy(io.Discard, req.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if n != 1<<20 {
			http.Error(w, "unexpected upload length", http.StatusInternalServerError)
			return
		}
		_, _ = io.WriteString(w, "ok")
	})

	r := New(Config{
		Runtime: runtime.Config{
			Bundle: runtime.BundleBytes("", []byte(`
globalThis.__PB_SSR__ = {
  async fetch() {
    const body = new Uint8Array(1048576);
    const response = await globalThis.fetch('/api/upload', { method: 'POST', body });
    return new Response(await response.text(), {
      status: 200,
      headers: { 'content-type': 'text/plain' }
    });
  }
};`)).WithDevReload(),
			PoolSize: 4,
		},
		Fetch: fetch.Config{
			AllowFetch: allowFixtureRoutes("POST /api/upload"),
			Handler:    mux,
		},
	})
	defer r.Close()
	if err := r.Warmup(context.Background(), 4); err != nil {
		b.Fatal(err)
	}

	b.SetBytes(1 << 20)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		req := httptest.NewRequest(http.MethodGet, "/upload", nil)
		res, err := r.Fetch(req, FetchOptions{Policy: RenderPolicy{Visibility: Public, Isolation: IsolationAllowPooled}})
		if err != nil {
			b.Fatal(err)
		}
		body, readErr := io.ReadAll(res.Body)
		_ = res.Body.Close()
		if readErr != nil || res.StatusCode != http.StatusOK || string(body) != "ok" {
			b.Fatalf("upload response: status=%d body=%q err=%v", res.StatusCode, body, readErr)
		}
	}
}

// BenchmarkSSRMaxResponsePooled measures an exact 8 MiB SSR response under the
// default output limit.
func BenchmarkSSRMaxResponsePooled(b *testing.B) {
	r := New(Config{
		Runtime: runtime.Config{
			Bundle: runtime.BundleBytes("", []byte(`
globalThis.__PB_SSR__ = {
  async fetch() {
    return new Response('x'.repeat(8388608), {
      status: 200,
      headers: { 'content-type': 'text/plain' }
    });
  }
};`)).WithDevReload(),
			PoolSize: 4,
		},
	})
	defer r.Close()
	if err := r.Warmup(context.Background(), 4); err != nil {
		b.Fatal(err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		req := httptest.NewRequest(http.MethodGet, "/max-response", nil)
		res, err := r.Fetch(req, FetchOptions{Policy: RenderPolicy{Visibility: Public, Isolation: IsolationAllowPooled}})
		if err != nil {
			b.Fatal(err)
		}
		n, copyErr := io.Copy(io.Discard, res.Body)
		_ = res.Body.Close()
		if copyErr != nil || res.StatusCode != http.StatusOK || n != 8<<20 {
			b.Fatalf("max response: status=%d bytes=%d err=%v", res.StatusCode, n, copyErr)
		}
	}
}

// BenchmarkSSRMatchedPooled measures warm-pool SSR on matchedSSRBundle for an
// apples-to-apples comparison against BenchmarkSSRMatchedFresh.
func BenchmarkSSRMatchedPooled(b *testing.B) {
	r := New(Config{
		Runtime: runtime.Config{
			Bundle:   runtime.BundleBytes("", matchedSSRBundle).WithDevReload(),
			PoolSize: 4,
		},
	})
	defer r.Close()
	if err := r.Warmup(context.Background(), 4); err != nil {
		b.Fatal(err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		req := httptest.NewRequest(http.MethodGet, "/matched", nil)
		res, err := r.Fetch(req, FetchOptions{Policy: RenderPolicy{Visibility: Public, Isolation: IsolationAllowPooled}})
		if err != nil {
			b.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, res.Body)
		_ = res.Body.Close()
		if res.StatusCode != http.StatusOK {
			b.Fatalf("unexpected status %d", res.StatusCode)
		}
	}
}

// BenchmarkServeFetchBuffered measures buffered ServeFetch on a response payload
// matched to BenchmarkServeFetchStreaming (both using warm pooled VMs).
func BenchmarkServeFetchBuffered(b *testing.B) {
	r := New(Config{
		Runtime: runtime.Config{
			Bundle: runtime.BundleBytes("", []byte(`
globalThis.__PB_SSR__ = {
  async fetch() {
    return new Response('<!doctype html><html><body><div id="app">streamed</div></body></html>', {
      status: 200,
      headers: { 'content-type': 'text/html; charset=utf-8' }
    });
  }
};`)).WithDevReload(),
			PoolSize: 4,
		},
	})
	defer r.Close()
	if err := r.Warmup(context.Background(), 4); err != nil {
		b.Fatal(err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		req := httptest.NewRequest(http.MethodGet, "/stream", nil)
		rw := &discardFlushWriter{header: make(http.Header)}
		if err := r.ServeFetch(rw, req, FetchOptions{Policy: RenderPolicy{Visibility: Public, Isolation: IsolationAllowPooled}}); err != nil {
			b.Fatal(err)
		}
	}
}

var requestScopedSSRBundle = []byte(`
const moduleDefinition = Object.freeze({ version: 1 });
function createStore(initial) {
  let state = { count: 0, locale: initial.locale || "en" };
  return {
    increment() { state.count += 1; },
    get(key) { return state[key]; },
    snapshot() { return { count: state.count, locale: state.locale }; },
  };
}
function createRouter(store, initial) {
  return {
    path: initial.path || "/bench",
    locate() { return this.path + ":" + store.get("locale"); },
  };
}
function createQueryClient() {
  const cache = new Map();
  return {
    set(key, value) { cache.set(key, value); },
    get(key) { return cache.get(key); },
  };
}
function createApp(initial) {
  const store = createStore(initial);
  const router = createRouter(store, initial);
  const query = createQueryClient();
  return { store, router, query };
}
globalThis.__PB_SSR__ = {
  async fetch(request, context) {
    const app = createApp(context);
    app.store.increment();
    app.query.set("route", app.router.locate());
    const url = new URL(request.url);
    if (url.pathname === "/serialize") {
      const payload = {
        version: moduleDefinition.version,
        route: app.query.get("route"),
        count: app.store.get("count"),
        locale: app.store.get("locale"),
        items: context.items || [],
      };
      const encoded = JSON.stringify(payload)
        .replace(/</g, "\\u003c")
        .replace(/>/g, "\\u003e")
        .replace(/&/g, "\\u0026");
      return new Response(encoded, {
        status: 200,
        headers: { "content-type": "text/html; charset=utf-8", "cache-control": "public, max-age=60" },
      });
    }
    const html = '<!doctype html><html><body><div id="app">' +
      app.router.locate() + ':' + app.store.get("count") + '</div></body></html>';
    return new Response(html, {
      status: 200,
      headers: { "content-type": "text/html; charset=utf-8", "cache-control": "public, max-age=60" },
    });
  },
};`)

func requestScopedBenchContext(withItems bool) map[string]any {
	initial := map[string]any{"locale": "en", "path": "/bench"}
	ctx := map[string]any{
		"locale":  "en",
		"path":    "/bench",
		"initial": initial,
	}
	if withItems {
		items := make([]map[string]any, 64)
		for i := range items {
			items[i] = map[string]any{"id": i + 1, "title": fmt.Sprintf("Item %03d", i+1), "tag": "fixture"}
		}
		ctx["items"] = items
	}
	return ctx
}

func runRequestScopedFetch(b *testing.B, r *Renderer, target string, opts FetchOptions) {
	b.Helper()
	for i := 0; i < b.N; i++ {
		req := httptest.NewRequest(http.MethodGet, target, nil)
		res, err := r.Fetch(req, opts)
		if err != nil {
			b.Fatal(err)
		}
		n, readErr := io.Copy(io.Discard, res.Body)
		closeErr := res.Body.Close()
		if readErr != nil || closeErr != nil || res.StatusCode != http.StatusOK || n == 0 {
			b.Fatalf("request-scoped fetch: status=%d bytes=%d readErr=%v closeErr=%v", res.StatusCode, n, readErr, closeErr)
		}
	}
}

func newRequestScopedBenchRenderer(isolation IsolationPolicy) *Renderer {
	r := New(Config{
		Runtime: runtime.Config{
			Bundle:   runtime.BundleBytes("", requestScopedSSRBundle).WithDevReload(),
			PoolSize: 4,
		},
	})
	if isolation == IsolationFresh {
		_ = r.Validate(context.Background())
	} else {
		_ = r.Warmup(context.Background(), 4)
	}
	return r
}

func BenchmarkRequestScopedFactoryFresh(b *testing.B) {
	r := newRequestScopedBenchRenderer(IsolationFresh)
	defer r.Close()
	opts := FetchOptions{
		Policy:          RenderPolicy{Visibility: Public, Isolation: IsolationFresh},
		Context:         requestScopedBenchContext(false),
		ContextIsPublic: true,
		CachePartition:  "request-scoped",
	}
	b.ReportAllocs()
	b.ResetTimer()
	runRequestScopedFetch(b, r, "/bench", opts)
}

func BenchmarkRequestScopedFactoryPooled(b *testing.B) {
	r := newRequestScopedBenchRenderer(IsolationAllowPooled)
	defer r.Close()
	opts := FetchOptions{
		Policy:          RenderPolicy{Visibility: Public, Isolation: IsolationAllowPooled},
		Context:         requestScopedBenchContext(false),
		ContextIsPublic: true,
		CachePartition:  "request-scoped",
	}
	b.ReportAllocs()
	b.ResetTimer()
	runRequestScopedFetch(b, r, "/bench", opts)
}

func BenchmarkRequestScopedSerializeFresh(b *testing.B) {
	r := newRequestScopedBenchRenderer(IsolationFresh)
	defer r.Close()
	opts := FetchOptions{
		Policy:          RenderPolicy{Visibility: Public, Isolation: IsolationFresh},
		Context:         requestScopedBenchContext(true),
		ContextIsPublic: true,
		CachePartition:  "request-scoped-serialization",
	}
	b.ReportAllocs()
	b.ResetTimer()
	runRequestScopedFetch(b, r, "/serialize", opts)
}

func BenchmarkRequestScopedSerializePooled(b *testing.B) {
	r := newRequestScopedBenchRenderer(IsolationAllowPooled)
	defer r.Close()
	opts := FetchOptions{
		Policy:          RenderPolicy{Visibility: Public, Isolation: IsolationAllowPooled},
		Context:         requestScopedBenchContext(true),
		ContextIsPublic: true,
		CachePartition:  "request-scoped-serialization",
	}
	b.ReportAllocs()
	b.ResetTimer()
	runRequestScopedFetch(b, r, "/serialize", opts)
}

func BenchmarkRequestScopedCacheHit(b *testing.B) {
	r := newRequestScopedBenchRenderer(IsolationFresh)
	defer r.Close()
	cache := NewResponseCache(r, CacheConfig{TTL: time.Hour})
	defer cache.Close()
	opts := FetchOptions{
		Policy:          RenderPolicy{Visibility: Public, Isolation: IsolationFresh, Cache: CachePolicyAuto},
		Context:         requestScopedBenchContext(false),
		ContextIsPublic: true,
		CachePartition:  "request-scoped-cache",
	}
	// Prime the shared entry outside the timed loop.
	res, status, err := cache.FetchWithStatus(httptest.NewRequest(http.MethodGet, "https://example.test/cache-hit", nil), opts)
	if err != nil || status != CacheMiss {
		b.Fatalf("prime cache: %s %v", status, err)
	}
	_, _ = io.Copy(io.Discard, res.Body)
	_ = res.Body.Close()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, status, err := cache.FetchWithStatus(httptest.NewRequest(http.MethodGet, "https://example.test/cache-hit", nil), opts)
		if err != nil || status != CacheHit {
			b.Fatalf("cache hit: %s %v", status, err)
		}
		n, readErr := io.Copy(io.Discard, res.Body)
		closeErr := res.Body.Close()
		if readErr != nil || closeErr != nil || n == 0 {
			b.Fatalf("cache hit read: bytes=%d readErr=%v closeErr=%v", n, readErr, closeErr)
		}
	}
}

func benchmarkRequestScopedCacheMiss(b *testing.B, isolation IsolationPolicy) {
	r := newRequestScopedBenchRenderer(isolation)
	defer r.Close()
	cache := NewResponseCache(r, CacheConfig{TTL: time.Hour, MaxEntries: 4096})
	defer cache.Close()
	opts := FetchOptions{
		Policy:          RenderPolicy{Visibility: Public, Isolation: isolation, Cache: CachePolicyAuto},
		Context:         requestScopedBenchContext(false),
		ContextIsPublic: true,
		CachePartition:  "request-scoped-miss",
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		target := fmt.Sprintf("https://example.test/cache-miss/%d", i)
		res, status, err := cache.FetchWithStatus(httptest.NewRequest(http.MethodGet, target, nil), opts)
		if err != nil || status != CacheMiss {
			b.Fatalf("cache miss: %s %v", status, err)
		}
		n, readErr := io.Copy(io.Discard, res.Body)
		closeErr := res.Body.Close()
		if readErr != nil || closeErr != nil || n == 0 {
			b.Fatalf("cache miss read: bytes=%d readErr=%v closeErr=%v", n, readErr, closeErr)
		}
	}
}

func BenchmarkRequestScopedCacheMissFresh(b *testing.B) {
	benchmarkRequestScopedCacheMiss(b, IsolationFresh)
}

func BenchmarkRequestScopedCacheMissPooled(b *testing.B) {
	benchmarkRequestScopedCacheMiss(b, IsolationAllowPooled)
}

// BenchmarkRequestScopedColdInit measures compiling the request-scoped bundle
// and initializing/evaluating a fresh VM without rendering a request.
func BenchmarkRequestScopedColdInit(b *testing.B) {
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		r := New(Config{
			Runtime: runtime.Config{
				Bundle: runtime.BundleBytes("", requestScopedSSRBundle).WithDevReload(),
			},
		})
		if err := r.Validate(context.Background()); err != nil {
			_ = r.Close()
			b.Fatal(err)
		}
		if err := r.Close(); err != nil {
			b.Fatal(err)
		}
	}
}

var nativeCallBenchBundle = []byte(`
const payloadBytes = new Uint8Array(256);
for (let i = 0; i < payloadBytes.length; i++) payloadBytes[i] = i & 0xff;
globalThis.__PB_SSR__ = {
  jsonEcho(input) {
    return { ok: true, id: input.id, tag: input.tag };
  },
  binarySlice(offset, length) {
    return payloadBytes.subarray(offset, offset + length);
  }
};`)

type benchCallPayload struct {
	ID  int    `json:"id"`
	Tag string `json:"tag"`
}

type benchCallResult struct {
	OK  bool   `json:"ok"`
	ID  int    `json:"id"`
	Tag string `json:"tag"`
}

// BenchmarkRuntimeCallPooled measures typed JSON runtime.Call on a warm pooled VM.
func BenchmarkRuntimeCallPooled(b *testing.B) {
	rt := runtime.New(runtime.Config{
		PoolSize: 4,
		Bundle:   runtime.BundleBytes("", nativeCallBenchBundle).WithDevReload(),
	})
	defer rt.Close()
	ctx := context.Background()
	if err := rt.Warmup(ctx, 4); err != nil {
		b.Fatal(err)
	}
	arg := benchCallPayload{ID: 42, Tag: "pbssr"}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		out, err := runtime.CallWithOptions[benchCallResult](rt, ctx, runtime.CallOptions{AllowPooledVM: true}, "jsonEcho", arg)
		if err != nil {
			b.Fatal(err)
		}
		if !out.OK || out.ID != arg.ID || out.Tag != arg.Tag {
			b.Fatalf("unexpected result %+v", out)
		}
	}
}

// BenchmarkRuntimeCallFresh measures typed JSON runtime.CallWithOptions (fresh default).
func BenchmarkRuntimeCallFresh(b *testing.B) {
	rt := runtime.New(runtime.Config{
		Bundle: runtime.BundleBytes("", nativeCallBenchBundle).WithDevReload(),
	})
	defer rt.Close()
	ctx := context.Background()
	if err := rt.Validate(ctx); err != nil {
		b.Fatal(err)
	}
	arg := benchCallPayload{ID: 42, Tag: "pbssr"}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		out, err := runtime.CallWithOptions[benchCallResult](rt, ctx, runtime.CallOptions{}, "jsonEcho", arg)
		if err != nil {
			b.Fatal(err)
		}
		if !out.OK || out.ID != arg.ID || out.Tag != arg.Tag {
			b.Fatalf("unexpected result %+v", out)
		}
	}
}

// BenchmarkRuntimeCallBytesPooled measures binary runtime.CallBytes on a warm pooled VM.
func BenchmarkRuntimeCallBytesPooled(b *testing.B) {
	rt := runtime.New(runtime.Config{
		PoolSize: 4,
		Bundle:   runtime.BundleBytes("", nativeCallBenchBundle).WithDevReload(),
	})
	defer rt.Close()
	ctx := context.Background()
	if err := rt.Warmup(ctx, 4); err != nil {
		b.Fatal(err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		raw, err := rt.CallBytesWithOptions(ctx, runtime.CallOptions{AllowPooledVM: true}, "binarySlice", 16, 128)
		if err != nil {
			b.Fatal(err)
		}
		if len(raw) != 128 || raw[0] != 16 || raw[len(raw)-1] != 143 {
			b.Fatalf("unexpected byte slice %v", raw)
		}
	}
}

// BenchmarkRuntimeCallBytesFresh measures binary runtime.CallBytesWithOptions (fresh default).
func BenchmarkRuntimeCallBytesFresh(b *testing.B) {
	rt := runtime.New(runtime.Config{
		Bundle: runtime.BundleBytes("", nativeCallBenchBundle).WithDevReload(),
	})
	defer rt.Close()
	ctx := context.Background()
	if err := rt.Validate(ctx); err != nil {
		b.Fatal(err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		raw, err := rt.CallBytesWithOptions(ctx, runtime.CallOptions{}, "binarySlice", 16, 128)
		if err != nil {
			b.Fatal(err)
		}
		if len(raw) != 128 || raw[0] != 16 || raw[len(raw)-1] != 143 {
			b.Fatalf("unexpected byte slice %v", raw)
		}
	}
}

func measureHeapAlloc() uint64 {
	goruntime.GC()
	goruntime.GC()
	var m goruntime.MemStats
	goruntime.ReadMemStats(&m)
	return m.HeapAlloc
}

// BenchmarkRetainedHeapPooled records post-GC heap retention across repeated pooled renders.
func BenchmarkRetainedHeapPooled(b *testing.B) {
	r := New(Config{
		Runtime: runtime.Config{
			Bundle:   runtime.BundleBytes("", matchedSSRBundle).WithDevReload(),
			PoolSize: 1,
		},
	})
	defer r.Close()
	if err := r.Warmup(context.Background(), 1); err != nil {
		b.Fatal(err)
	}
	before := measureHeapAlloc()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		req := httptest.NewRequest(http.MethodGet, "/matched", nil)
		res, err := r.Fetch(req, FetchOptions{Policy: RenderPolicy{Visibility: Public, Isolation: IsolationAllowPooled}})
		if err != nil {
			b.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, res.Body)
		_ = res.Body.Close()
	}
	b.StopTimer()

	after := measureHeapAlloc()
	delta := float64(int64(after) - int64(before))
	b.ReportMetric(delta, "heap-delta-B")
	b.ReportMetric(delta/float64(b.N), "retained-B/op")
	b.ReportMetric(float64(after)/1024, "live-heap-KiB")
	b.ReportMetric(float64(r.Stats().IdleVMs), "idle-vms")
}

// BenchmarkRetainedHeapFresh records post-GC heap retention across repeated fresh-VM renders.
func BenchmarkRetainedHeapFresh(b *testing.B) {
	r := New(Config{
		Runtime: runtime.Config{
			Bundle: runtime.BundleBytes("", matchedSSRBundle).WithDevReload(),
		},
	})
	defer r.Close()
	if err := r.Validate(context.Background()); err != nil {
		b.Fatal(err)
	}
	before := measureHeapAlloc()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		req := httptest.NewRequest(http.MethodGet, "/matched", nil)
		res, err := r.Fetch(req, FetchOptions{Policy: RenderPolicy{Visibility: Public}})
		if err != nil {
			b.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, res.Body)
		_ = res.Body.Close()
	}
	b.StopTimer()

	after := measureHeapAlloc()
	delta := float64(int64(after) - int64(before))
	b.ReportMetric(delta, "heap-delta-B")
	b.ReportMetric(delta/float64(b.N), "retained-B/op")
	b.ReportMetric(float64(after)/1024, "live-heap-KiB")
	b.ReportMetric(float64(r.Stats().IdleVMs), "idle-vms")
}
