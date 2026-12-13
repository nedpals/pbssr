package pbssr

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func BenchmarkRenderWarmPool(b *testing.B) {
	r := New(Config{
		BundleBytes: []byte(`
globalThis.__PB_SSR__ = {
  async fetch(request) {
    const url = new URL(request.url).pathname;
    return new Response('<main>' + url + '</main>', {
      status: 200,
      headers: { 'content-type': 'text/html; charset=utf-8' }
    });
  }
};`),
		PoolSize: 4,
	})
	defer r.Close()
	if err := r.Warmup(context.Background(), 4); err != nil {
		b.Fatal(err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		req := httptest.NewRequest(http.MethodGet, "/bench", nil)
		res, err := r.Fetch(req, FetchOptions{Visibility: Public, AllowPooledVM: true})
		if err != nil {
			b.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, res.Body)
		_ = res.Body.Close()
		if res.StatusCode != 200 {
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
		BundleBytes: []byte(`
globalThis.__PB_SSR__ = {
  async fetch(request) {
    const resp = await globalThis.fetch('/api/item');
    const data = await resp.json();
    return new Response('<h1>' + data.name + '</h1>', {
      status: 200,
      headers: { 'content-type': 'text/html; charset=utf-8' }
    });
  }
};`),
		AllowFetch: allowFixtureRoutes("GET /api/item"), Handler: mux,
		PoolSize: 4,
	})
	defer r.Close()
	if err := r.Warmup(context.Background(), 4); err != nil {
		b.Fatal(err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		req := httptest.NewRequest(http.MethodGet, "/items/42", nil)
		res, err := r.Fetch(req, FetchOptions{Visibility: Public, AllowPooledVM: true})
		if err != nil {
			b.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, res.Body)
		_ = res.Body.Close()
	}
}

func BenchmarkFetchStreamingResponse(b *testing.B) {
	r := New(Config{
		BundleBytes: []byte(`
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
};`),
		PoolSize: 4,
	})
	defer r.Close()
	if err := r.Warmup(context.Background(), 4); err != nil {
		b.Fatal(err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		req := httptest.NewRequest(http.MethodGet, "/stream", nil)
		res, err := r.Fetch(req, FetchOptions{})
		if err != nil {
			b.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, res.Body)
		_ = res.Body.Close()
	}
}

func BenchmarkColdVMInit(b *testing.B) {
	r := New(Config{
		BundleBytes: []byte(`
globalThis.__PB_SSR__ = {
  fetch(request) {
    return new Response(new URL(request.url).pathname, { status: 200 });
  }
};`),
	})
	defer r.Close()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		req := httptest.NewRequest(http.MethodGet, "/cold", nil)
		res, err := r.Fetch(req, FetchOptions{FreshVM: true})
		if err != nil {
			b.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, res.Body)
		_ = res.Body.Close()
	}
}

func BenchmarkRenderParallel(b *testing.B) {
	r := New(Config{
		BundleBytes: []byte(`
globalThis.__PB_SSR__ = {
  async fetch(request) {
    return new Response('<p>' + new URL(request.url).pathname + '</p>', { status: 200 });
  }
};`),
		PoolSize: 8,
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
			res, err := r.Fetch(req, FetchOptions{Visibility: Public, AllowPooledVM: true})
			if err != nil {
				b.Fatal(err)
			}
			_, _ = io.Copy(io.Discard, res.Body)
			_ = res.Body.Close()
			if res.StatusCode != 200 {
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
		BundleBytes: []byte(`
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
};`),
		AllowFetch: allowFixtureRoutes("GET /api/a", "GET /api/b", "GET /api/c"), Handler: mux,
		PoolSize: 4,
	})
	defer r.Close()
	if err := r.Warmup(context.Background(), 4); err != nil {
		b.Fatal(err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		res, err := r.Fetch(req, FetchOptions{})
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
		BundleBytes: []byte(`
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
};`),
		PoolSize: 4,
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
		if err := r.ServeFetch(rw, req, FetchOptions{}); err != nil {
			b.Fatal(err)
		}
	}
}
