package pbssr

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/dop251/goja"
)

func TestRenderDeadlineDiscardsVM(t *testing.T) {
	dir := t.TempDir()
	serverDir := filepath.Join(dir, "server")
	if err := os.Mkdir(serverDir, 0755); err != nil {
		t.Fatal(err)
	}
	bundle := filepath.Join(serverDir, "entry-server.cjs")
	js := `let previous = null;
globalThis.__PB_SSR__ = {
  render({ url }) {
    if (url === '/slow') {
      previous = 'private';
      while (true) {}
    }
    return {html: previous || 'clean'};
  }
};`
	if err := os.WriteFile(bundle, []byte(js), 0600); err != nil {
		t.Fatal(err)
	}
	r := New(Config{BuildDir: dir, RenderTimeout: 200 * time.Millisecond})
	if _, err := r.Render(RenderRequest{URL: "/slow"}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("slow render: got %v, want deadline exceeded", err)
	}
	result, err := r.Render(RenderRequest{URL: "/"})
	if err != nil || result.HTML != "clean" {
		t.Fatalf("next render: got %+v, %v", result, err)
	}
}

func TestCancelFetchReleasesRenderSlot(t *testing.T) {
	bundle := filepath.Join(t.TempDir(), "entry.cjs")
	js := `globalThis.__PB_SSR__ = {
  async render({ url }) {
    if (url === '/slow') await fetch('/api/wait');
    return {html: 'ready'};
  }
};`
	if err := os.WriteFile(bundle, []byte(js), 0600); err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	r := New(Config{
		BundlePath:    bundle,
		MaxConcurrent: 1,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			close(started)
			<-req.Context().Done()
		}),
	})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := r.RenderContext(ctx, RenderRequest{URL: "/slow"})
		done <- err
	}()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("subrequest did not start")
	}
	if _, err := r.Render(RenderRequest{URL: "/"}); !errors.Is(err, ErrBusy) {
		t.Fatalf("concurrent render: got %v, want ErrBusy", err)
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled render: got %v, want context.Canceled", err)
		}
	case <-time.After(time.Second):
		t.Fatal("subrequest did not stop on cancellation")
	}
	if result, err := r.Render(RenderRequest{URL: "/"}); err != nil || result.HTML != "ready" {
		t.Fatalf("next render: got %+v, %v", result, err)
	}
}

func TestFetchPolicyAndBufferLimit(t *testing.T) {
	bundle := filepath.Join(t.TempDir(), "entry.cjs")
	js := `globalThis.__PB_SSR__ = {
  async render() {
    const requests = [
      fetch('/denied'),
      fetch('/ok', { headers: { cookie: 'injected=yes' } }),
      fetch('/large'),
      fetch('https://different.test/ok'),
    ];
    const rejected = await Promise.all(requests.map(p => p.then(() => false, e => e instanceof TypeError)));
    const allowed = await fetch('/ok');
    return {html: rejected.every(Boolean) + ':' + (await allowed.text()) + ':' + allowed.headers.get('set-cookie')};
  }
};`
	if err := os.WriteFile(bundle, []byte(js), 0600); err != nil {
		t.Fatal(err)
	}
	r := New(Config{
		BundlePath:            bundle,
		HostCredentialsOnly:   true,
		MaxFetchResponseBytes: 4,
		AllowFetch: func(req *http.Request) bool {
			return req.URL.Path != "/denied"
		},
		Handler: http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if req.Header.Get("Cookie") != "host=yes" {
				t.Errorf("unexpected cookie: %q", req.Header.Get("Cookie"))
			}
			switch req.URL.Path {
			case "/large":
				_, _ = io.WriteString(w, "1234")
				if n, err := w.Write([]byte("5")); n != 0 || err == nil {
					t.Errorf("overflow write: got %d bytes, %v", n, err)
				}
			case "/ok":
				w.Header().Set("Set-Cookie", "secret=not-for-js")
				_, _ = io.WriteString(w, "ok")
			default:
				t.Errorf("unexpected subrequest: %s", req.URL.Path)
			}
		}),
	})
	req := RenderRequest{
		URL:             "//different.test/page",
		CanonicalOrigin: "https://example.com",
		Headers:         http.Header{"Cookie": {"host=yes"}},
	}
	if result, err := r.Render(req); err != nil || result.HTML != "true:ok:null" {
		t.Fatalf("render: got %+v, %v", result, err)
	}
}

func TestMissingBundleReturnsErrBundleNotFound(t *testing.T) {
	r := New(Config{BundlePath: filepath.Join(t.TempDir(), "missing.cjs")})
	_, err := r.Render(RenderRequest{URL: "/"})
	if !errors.Is(err, ErrBundleNotFound) {
		t.Fatalf("got err = %v, want ErrBundleNotFound", err)
	}
}

func TestRenderSyncFetchWebAPIsAndPoolReuse(t *testing.T) {
	dir := t.TempDir()
	bundle := filepath.Join(dir, "entry.cjs")
	js := `
globalThis.__PB_SSR__ = {
  async render(input) {
    // URL & URLSearchParams bidirectional sync
    const u = new URL(input.url, input.canonicalOrigin || 'http://127.0.0.1');
    u.searchParams.set('added', 'yes');
    if (!u.search.includes('added=yes')) throw new Error('URLSearchParams did not sync to URL.search');

    // TextEncoder / TextDecoder & atob / btoa
    const bytes = new TextEncoder().encode('hello');
    const decoded = new TextDecoder().decode(bytes);
    if (decoded !== 'hello') throw new Error('TextDecoder mismatch: ' + decoded);
    if (atob(btoa('abc')) !== 'abc') throw new Error('atob/btoa mismatch');

    // AbortController & FormData & crypto
    const ac = new AbortController();
    const fd = new FormData();
    fd.append('k', 'v');
    const uuid = crypto.randomUUID();
    if (!uuid || uuid.length !== 36) throw new Error('invalid uuid: ' + uuid);

    // localStorage isolation check
    const prev = localStorage.getItem('leak');
    if (prev !== null) throw new Error('localStorage leaked across requests: ' + prev);
    localStorage.setItem('leak', input.url);

    // In-memory relative fetch
    const r1 = await fetch('/api/hello?q=' + encodeURIComponent(u.pathname), { signal: ac.signal });
    if (!(r1 instanceof Response) || !r1.ok || r1.headers.get('x-test') !== '1' || r1.headers.get('x-req') !== 'forwarded') {
      throw new Error('unexpected r1 status/header');
    }
    const data = await r1.json();

    // In-memory same-origin absolute fetch
    const r2 = await fetch((input.canonicalOrigin || 'http://127.0.0.1') + '/api/text');
    const txt = await r2.text();

    // External-origin fetches must reject
    for (const bad of ['https://evil.test/api']) {
      let blocked = false;
      try {
        await fetch(bad);
      } catch (e) {
        if (e instanceof TypeError) {
          blocked = true;
        }
      }
      if (!blocked) throw new Error('disallowed fetch should have been rejected with TypeError: ' + bad);
    }

    return {
      status: 200,
      headHtml: '<title data-server-seo>' + location.pathname + '</title>',
      html: '<main data-loc="' + location.pathname + '">' + data.msg + '|' + txt + '</main>',
      dehydratedState: {
        url: input.url,
        xss: '</script><img src=x onerror=1>&\u2028\u2029',
        msg: data.msg,
      },
    };
  }
};
`
	if err := os.WriteFile(bundle, []byte(js), 0o600); err != nil {
		t.Fatal(err)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/api/hello", func(w http.ResponseWriter, r *http.Request) {
		if !IsSubrequest(r) {
			t.Errorf("expected IsSubrequest(r) = true on /api/hello")
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Test", "1")
		w.Header().Set("X-Req", r.Header.Get("X-Req"))
		_, _ = w.Write([]byte(`{"msg":"world:` + r.URL.Query().Get("q") + `"}`))
	})
	mux.HandleFunc("/api/text", func(w http.ResponseWriter, r *http.Request) {
		if !IsSubrequest(r) {
			t.Errorf("expected IsSubrequest(r) = true on /api/text")
		}
		_, _ = w.Write([]byte("ok"))
	})

	r := New(Config{
		BundlePath: bundle,
		Handler:    mux,
	})

	// Run multiple concurrent requests to test pooling & isolation.
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			path := "/r/abc"
			if i%2 == 1 {
				path = "/other"
			}
			res, err := r.Render(RenderRequest{
				URL:             path + "?stop=2",
				CanonicalOrigin: "https://example.com",
				Headers:         http.Header{"X-Req": []string{"forwarded"}},
			})
			if err != nil {
				t.Errorf("Render(%d) error: %v", i, err)
				return
			}
			if res.Status != 200 {
				t.Errorf("status = %d, want 200", res.Status)
			}
			wantHead := `<title data-server-seo>` + path + `</title>`
			if res.HeadHTML != wantHead {
				t.Errorf("headHtml = %q, want %q", res.HeadHTML, wantHead)
			}
			wantHTML := `<main data-loc="` + path + `">world:` + path + `|ok</main>`
			if res.HTML != wantHTML {
				t.Errorf("html = %q, want %q", res.HTML, wantHTML)
			}

			safe := res.SafeDehydratedJSON()
			if strings.Contains(safe, "</script>") || strings.Contains(safe, "<img") || strings.Contains(safe, "&") || strings.ContainsRune(safe, '\u2028') || strings.ContainsRune(safe, '\u2029') {
				t.Errorf("unsafe characters remained in SafeDehydratedJSON: %s", safe)
			}
			var decoded map[string]any
			if err := json.Unmarshal([]byte(safe), &decoded); err != nil {
				t.Errorf("SafeDehydratedJSON is not valid JSON: %v", err)
			}
			if decoded["xss"] != "</script><img src=x onerror=1>&\u2028\u2029" {
				t.Errorf("round-tripped xss field mismatch: %q", decoded["xss"])
			}
		}(i)
	}
	wg.Wait()
}

func TestBundleHotReload(t *testing.T) {
	dir := t.TempDir()
	bundle := filepath.Join(dir, "entry.cjs")

	writeBundle := func(version string, modTime time.Time) {
		js := `globalThis.__PB_SSR__ = { render: () => ({ status: 200, html: "` + version + `", dehydratedState: null }) };`
		if err := os.WriteFile(bundle, []byte(js), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(bundle, modTime, modTime); err != nil {
			t.Fatal(err)
		}
	}

	t0 := time.Now().Add(-10 * time.Second).Truncate(time.Second)
	writeBundle("v1", t0)

	r := New(Config{BundlePath: bundle})
	res1, err := r.Render(RenderRequest{URL: "/"})
	if err != nil {
		t.Fatal(err)
	}
	if res1.HTML != "v1" {
		t.Fatalf("got %q, want v1", res1.HTML)
	}
	fixed := New(Config{BundlePath: bundle, FixedBundle: true})
	if result, err := fixed.Render(RenderRequest{URL: "/"}); err != nil || result.HTML != "v1" {
		t.Fatalf("fixed bundle initial render: got %+v, %v", result, err)
	}

	writeBundle("v2-updated", t0.Add(2*time.Second))
	res2, err := r.Render(RenderRequest{URL: "/"})
	if err != nil {
		t.Fatal(err)
	}
	if res2.HTML != "v2-updated" {
		t.Fatalf("got %q, want v2-updated", res2.HTML)
	}
	if result, err := fixed.Render(RenderRequest{URL: "/"}); err != nil || result.HTML != "v1" {
		t.Fatalf("fixed bundle after replacement: got %+v, %v", result, err)
	}
}

func TestZeroDelayTimerDrainAndConsoleLogger(t *testing.T) {
	dir := t.TempDir()
	bundle := filepath.Join(dir, "entry.cjs")
	js := `
globalThis.__PB_SSR__ = {
  render() {
    console.info('hello', 42);
    const id = setTimeout(() => { throw new Error('long timer should not run'); }, 30000);
    clearTimeout(id);
    return new Promise((resolve) => {
      setTimeout(() => resolve({ status: 201, html: '<p>async</p>', dehydratedState: { ok: true } }), 0);
    });
  }
};
`
	if err := os.WriteFile(bundle, []byte(js), 0o600); err != nil {
		t.Fatal(err)
	}

	var logged string
	r := New(Config{
		BundlePath: bundle,
		Logger: func(level string, args ...any) {
			if level == "info" && len(args) == 2 {
				logged = args[0].(string)
			}
		},
	})
	res, err := r.Render(RenderRequest{URL: "/"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != 201 || res.HTML != "<p>async</p>" {
		t.Fatalf("unexpected result: %+v", res)
	}
	if logged != "hello" {
		t.Fatalf("logger got %q, want hello", logged)
	}
}

func TestWebAPIsResponseMessageChannelAndIntl(t *testing.T) {
	dir := t.TempDir()
	bundle := filepath.Join(dir, "entry.cjs")
	js := `
const bootBase = location.origin;
globalThis.__PB_SSR__ = {
  async render() {
    // Response
    const resp = new Response('{"n":1}', { status: 201, headers: { 'x-foo': 'bar' } });
    if (!(resp instanceof Response) || !resp.ok || resp.headers.get('x-foo') !== 'bar') {
      throw new Error('Response shim failed');
    }
    const respJson = await resp.json();
    if (respJson.n !== 1) throw new Error('Response.json failed');

    // Intl
    const fmt = new Intl.DateTimeFormat('en-US', { month: 'short', day: 'numeric', year: 'numeric' }).format(new Date(Date.UTC(2026, 0, 5, 12, 0, 0)));
    const loc = new Intl.Locale('en-US').maximize();
    if (!fmt || loc.getTextInfo().direction !== 'ltr') throw new Error('Intl shim failed');
    if (new Intl.PluralRules('en').select(1) !== 'one') throw new Error('PluralRules failed');

    // MessageChannel via 0-delay timer drain
    const msg = await new Promise((resolve) => {
      const ch = new MessageChannel();
      ch.port1.onmessage = (e) => resolve(e.data);
      ch.port2.postMessage('ping');
    });
    if (msg !== 'ping') throw new Error('MessageChannel failed');

    // Module-boot origin fetch when CanonicalOrigin differs
    const r = await fetch(bootBase + '/api/boot');
    const txt = await r.text();

    return { status: 200, html: '<p>' + msg + ':' + txt + '</p>', dehydratedState: null };
  }
};
`
	if err := os.WriteFile(bundle, []byte(js), 0o600); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/boot", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("boot-ok"))
	})

	r := New(Config{BundlePath: bundle, Handler: mux})
	res, err := r.Render(RenderRequest{URL: "/", CanonicalOrigin: "https://example.com"})
	if err != nil {
		t.Fatalf("Render failed: %v", err)
	}
	if res.HTML != "<p>ping:boot-ok</p>" {
		t.Fatalf("got html %q, want %q", res.HTML, "<p>ping:boot-ok</p>")
	}
}

func TestFetchNonAPIRoutesAndIsSubrequest(t *testing.T) {
	if IsSubrequest(nil) {
		t.Fatal("IsSubrequest(nil) = true, want false")
	}
	externalReq := httptest.NewRequest(http.MethodGet, "/graphql", nil)
	if IsSubrequest(externalReq) {
		t.Fatal("IsSubrequest(externalReq) = true, want false")
	}

	dir := t.TempDir()
	bundle := filepath.Join(dir, "entry.cjs")
	js := `
globalThis.__PB_SSR__ = {
  async render() {
    const g = await fetch('/graphql', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: '{"query":"{hello}"}',
    });
    if (!g.ok) throw new Error('graphql failed: ' + g.status);
    const tResp = await fetch('/trpc/hello');
    if (!tResp.ok) throw new Error('trpc failed: ' + tResp.status);
    const fallback = await fetch('/some-spa-route');

    return {
      status: 200,
      html: '<p>' + (await g.text()) + '|' + (await tResp.text()) + '|spa=' + fallback.status + '</p>',
      dehydratedState: null,
    };
  }
};
`
	if err := os.WriteFile(bundle, []byte(js), 0o600); err != nil {
		t.Fatal(err)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/graphql", func(w http.ResponseWriter, r *http.Request) {
		if !IsSubrequest(r) {
			t.Errorf("/graphql: IsSubrequest = false, want true")
		}
		_, _ = w.Write([]byte("gql-ok"))
	})
	mux.HandleFunc("/trpc/hello", func(w http.ResponseWriter, r *http.Request) {
		if !IsSubrequest(r) {
			t.Errorf("/trpc/hello: IsSubrequest = false, want true")
		}
		_, _ = w.Write([]byte("trpc-ok"))
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if IsSubrequest(r) {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte("<!doctype html><html></html>"))
	})

	r := New(Config{BundlePath: bundle, Handler: mux})
	res, err := r.Render(RenderRequest{URL: "/", CanonicalOrigin: "https://example.com"})
	if err != nil {
		t.Fatalf("r.Render failed: %v", err)
	}
	if res.HTML != "<p>gql-ok|trpc-ok|spa=404</p>" {
		t.Fatalf("HTML = %q, want %q", res.HTML, "<p>gql-ok|trpc-ok|spa=404</p>")
	}
}

func TestWarmupCloseAndStats(t *testing.T) {
	r := New(Config{
		BundleBytes: []byte(`globalThis.__PB_SSR__ = { render: ({ url }) => ({ status: 200, html: url }) };`),
		PoolSize:    3,
	})

	if err := r.Warmup(t.Context(), 2); err != nil {
		t.Fatalf("Warmup(2): %v", err)
	}
	st := r.Stats()
	if st.IdleVMs != 2 || st.VMCreations != 2 || st.BundleReloads != 1 {
		t.Fatalf("after Warmup(2): stats = %+v", st)
	}

	// Warmup with n <= 0 defaults to PoolSize (3).
	if err := r.Warmup(t.Context(), 0); err != nil {
		t.Fatalf("Warmup(0): %v", err)
	}
	st = r.Stats()
	if st.IdleVMs != 3 || st.VMCreations != 3 {
		t.Fatalf("after Warmup(0): stats = %+v", st)
	}

	res, err := r.Render(RenderRequest{URL: "/hello"})
	if err != nil || res.HTML != "/hello" {
		t.Fatalf("Render: got %+v, %v", res, err)
	}
	st = r.Stats()
	if st.TotalRenders != 1 || st.ActiveRenders != 0 || st.IdleVMs != 3 || st.VMCreations != 3 {
		t.Fatalf("after Render: stats = %+v", st)
	}

	if err := r.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	// Close is idempotent.
	if err := r.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	if st := r.Stats(); st.IdleVMs != 0 {
		t.Fatalf("after Close: IdleVMs = %d, want 0", st.IdleVMs)
	}

	if _, err := r.Render(RenderRequest{URL: "/"}); !errors.Is(err, ErrClosed) {
		t.Fatalf("Render after Close: got %v, want ErrClosed", err)
	}
	if _, err := r.RenderContext(t.Context(), RenderRequest{URL: "/"}); !errors.Is(err, ErrClosed) {
		t.Fatalf("RenderContext after Close: got %v, want ErrClosed", err)
	}
	if _, err := r.Fetch(httptest.NewRequest(http.MethodGet, "/", nil), FetchOptions{}); !errors.Is(err, ErrClosed) {
		t.Fatalf("Fetch after Close: got %v, want ErrClosed", err)
	}
	if err := r.Warmup(t.Context(), 1); !errors.Is(err, ErrClosed) {
		t.Fatalf("Warmup after Close: got %v, want ErrClosed", err)
	}
}

func TestMaxRendersPerVMRecycling(t *testing.T) {
	r := New(Config{
		BundleBytes: []byte(`
let count = 0;
globalThis.__PB_SSR__ = {
  render() {
    count++;
    return { status: 200, html: String(count) };
  }
};`),
		PoolSize:        1,
		MaxRendersPerVM: 2,
	})
	defer r.Close()

	var outputs []string
	for i := 0; i < 5; i++ {
		res, err := r.Render(RenderRequest{URL: "/"})
		if err != nil {
			t.Fatalf("Render %d: %v", i, err)
		}
		outputs = append(outputs, res.HTML)
	}
	want := []string{"1", "2", "1", "2", "1"}
	if strings.Join(outputs, ",") != strings.Join(want, ",") {
		t.Fatalf("outputs = %v, want %v", outputs, want)
	}
	st := r.Stats()
	if st.TotalRenders != 5 || st.VMCreations != 3 || st.VMRecycles != 2 || st.IdleVMs != 1 {
		t.Fatalf("stats = %+v", st)
	}
}

func TestBundleBytesAndBundleFS(t *testing.T) {
	rBytes := New(Config{
		BundleBytes: []byte(`globalThis.__PB_SSR__ = { render: () => ({ status: 200, html: 'from-bytes' }) };`),
		BundleName:  "virtual-ssr.cjs",
	})
	res, err := rBytes.Render(RenderRequest{URL: "/"})
	if err != nil || res.HTML != "from-bytes" {
		t.Fatalf("BundleBytes render: got %+v, %v", res, err)
	}

	fsys := fstest.MapFS{
		"dist/server/entry-server.cjs": &fstest.MapFile{
			Data: []byte(`globalThis.__PB_SSR__ = { render: () => ({ status: 200, html: 'from-fs' }) };`),
		},
	}
	rFS := New(Config{
		BundleFS:   fsys,
		BundlePath: "/dist/server/entry-server.cjs",
	})
	res, err = rFS.Render(RenderRequest{URL: "/"})
	if err != nil || res.HTML != "from-fs" {
		t.Fatalf("BundleFS render: got %+v, %v", res, err)
	}

	rMissing := New(Config{
		BundleFS:   fsys,
		BundlePath: "dist/server/missing.cjs",
	})
	if _, err := rMissing.Render(RenderRequest{URL: "/"}); !errors.Is(err, ErrBundleNotFound) {
		t.Fatalf("missing BundleFS: got %v, want ErrBundleNotFound", err)
	}
}

func TestOnInitVMHook(t *testing.T) {
	r := New(Config{
		BundleBytes: []byte(`globalThis.__PB_SSR__ = { render: () => ({ status: 200, html: globalThis.__customHost('go') }) };`),
		OnInitVM: func(vm *goja.Runtime) error {
			return vm.Set("__customHost", func(s string) string {
				return "hello-" + s
			})
		},
	})
	res, err := r.Render(RenderRequest{URL: "/"})
	if err != nil || res.HTML != "hello-go" {
		t.Fatalf("OnInitVM render: got %+v, %v", res, err)
	}

	sentinel := errors.New("hook boom")
	rFail := New(Config{
		BundleBytes: []byte(`globalThis.__PB_SSR__ = { render: () => ({ html: 'never' }) };`),
		OnInitVM: func(vm *goja.Runtime) error {
			return sentinel
		},
	})
	if _, err := rFail.Render(RenderRequest{URL: "/"}); !errors.Is(err, sentinel) {
		t.Fatalf("OnInitVM error: got %v, want %v", err, sentinel)
	}
}

func TestAcquireTimeout(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	r := New(Config{
		BundleBytes: []byte(`
globalThis.__PB_SSR__ = {
  async render({ url }) {
    if (url === '/hold') await fetch('/hold');
    return { status: 200, html: url };
  }
};`),
		MaxConcurrent:  1,
		AcquireTimeout: 120 * time.Millisecond,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			close(started)
			<-release
			_, _ = io.WriteString(w, "ok")
		}),
	})

	done := make(chan error, 1)
	go func() {
		_, err := r.Render(RenderRequest{URL: "/hold"})
		done <- err
	}()
	<-started

	// Second request times out waiting for the single slot.
	if _, err := r.Render(RenderRequest{URL: "/timeout"}); !errors.Is(err, ErrBusy) {
		t.Fatalf("expected ErrBusy on AcquireTimeout, got %v", err)
	}

	// Third request succeeds once the first releases the slot before AcquireTimeout.
	go func() {
		time.Sleep(25 * time.Millisecond)
		close(release)
	}()
	res, err := r.Render(RenderRequest{URL: "/acquired"})
	if err != nil || res.HTML != "/acquired" {
		t.Fatalf("expected slot acquisition after release: got %+v, %v", res, err)
	}
	if err := <-done; err != nil {
		t.Fatalf("first render failed: %v", err)
	}
}

func TestThenableReturnValue(t *testing.T) {
	r := New(Config{
		BundleBytes: []byte(`
globalThis.__PB_SSR__ = {
  render({ url }) {
    return {
      then(resolve) {
        setTimeout(() => resolve({ status: 200, html: 'thenable:' + url }), 0);
      }
    };
  }
};`),
	})
	res, err := r.Render(RenderRequest{URL: "/ok"})
	if err != nil || res.HTML != "thenable:/ok" {
		t.Fatalf("thenable render: got %+v, %v", res, err)
	}
}

func TestMaxFetchCount(t *testing.T) {
	r := New(Config{
		BundleBytes: []byte(`
globalThis.__PB_SSR__ = {
  async render() {
    const a = await (await fetch('/ping')).text();
    const b = await (await fetch('/ping')).text();
    let blocked = false;
    try {
      await fetch('/ping');
    } catch (e) {
      blocked = e instanceof TypeError;
    }
    return { status: 200, html: a + ':' + b + ':' + blocked };
  }
};`),
		MaxFetchCount: 2,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			_, _ = io.WriteString(w, "pong")
		}),
	})
	res, err := r.Render(RenderRequest{URL: "/"})
	if err != nil || res.HTML != "pong:pong:true" {
		t.Fatalf("MaxFetchCount: got %+v, %v", res, err)
	}
}

func TestFetchBodiesAndRedirects(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/bin", func(w http.ResponseWriter, req *http.Request) {
		body, _ := io.ReadAll(req.Body)
		if req.Method != http.MethodPost || !bytes.Equal(body, []byte{0x00, 0xFF, 0x10, 0x20}) {
			http.Error(w, "bad bin", http.StatusBadRequest)
			return
		}
		_, _ = io.WriteString(w, "bin-ok")
	})
	mux.HandleFunc("/form-url", func(w http.ResponseWriter, req *http.Request) {
		if !strings.HasPrefix(req.Header.Get("Content-Type"), "application/x-www-form-urlencoded") {
			http.Error(w, "bad ct: "+req.Header.Get("Content-Type"), http.StatusBadRequest)
			return
		}
		if err := req.ParseForm(); err != nil || req.PostForm.Get("a") != "1 2" {
			http.Error(w, "bad form", http.StatusBadRequest)
			return
		}
		_, _ = io.WriteString(w, "urlform-ok")
	})
	mux.HandleFunc("/multipart", func(w http.ResponseWriter, req *http.Request) {
		if err := req.ParseMultipartForm(1 << 20); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		f, fh, err := req.FormFile("file")
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		defer f.Close()
		fileBytes, _ := io.ReadAll(f)
		if req.FormValue("name") != "alice" || fh.Filename != "hello.bin" || !bytes.Equal(fileBytes, []byte{1, 2, 3}) {
			http.Error(w, "mismatch", http.StatusBadRequest)
			return
		}
		_, _ = io.WriteString(w, "multipart-ok")
	})
	mux.HandleFunc("/req-body", func(w http.ResponseWriter, req *http.Request) {
		body, _ := io.ReadAll(req.Body)
		_, _ = w.Write(body)
	})
	mux.HandleFunc("/redir-start", func(w http.ResponseWriter, req *http.Request) {
		http.Redirect(w, req, "/redir-final", http.StatusFound)
	})
	mux.HandleFunc("/redir-final", func(w http.ResponseWriter, req *http.Request) {
		_, _ = io.WriteString(w, req.Method+":arrived")
	})
	mux.HandleFunc("/redir-ssrf", func(w http.ResponseWriter, req *http.Request) {
		http.Redirect(w, req, "https://evil.test/steal", http.StatusFound)
	})
	mux.HandleFunc("/redir-loop", func(w http.ResponseWriter, req *http.Request) {
		http.Redirect(w, req, "/redir-loop", http.StatusFound)
	})

	r := New(Config{
		BundleBytes: []byte(`
globalThis.__PB_SSR__ = {
  async render() {
    const rBin = await fetch('/bin', { method: 'POST', body: new Uint8Array([0x00, 0xff, 0x10, 0x20]) });
    const sp = new URLSearchParams({ a: '1 2' });
    const rUrlForm = await fetch('/form-url', { method: 'POST', body: sp });

    const fd = new FormData();
    fd.append('name', 'alice');
    fd.append('file', new File([new Uint8Array([1, 2, 3])], 'hello.bin', { type: 'application/octet-stream' }));
    const rMulti = await fetch('/multipart', { method: 'POST', body: fd });

    const reqObj = new Request('/req-body', { method: 'POST', body: 'from-request' });
    const rReq = await fetch(reqObj);

    const rFollow = await fetch('/redir-start', { method: 'POST', body: 'drop-me' });
    const rManual = await fetch('/redir-start', { redirect: 'manual' });
    const rErr = await fetch('/redir-start', { redirect: 'error' }).then(() => false, e => e instanceof TypeError);
    const rSSRF = await fetch('/redir-ssrf').then(() => false, e => e instanceof TypeError);
    const rLoop = await fetch('/redir-loop').then(() => false, e => e instanceof TypeError);

    return {
      status: 200,
      html: [
        await rBin.text(),
        await rUrlForm.text(),
        await rMulti.text(),
        await rReq.text(),
        rFollow.redirected + ':' + (await rFollow.text()),
        rManual.status + ':' + rManual.redirected,
        String(rErr),
        String(rSSRF),
        String(rLoop),
      ].join('|'),
    };
  }
};`),
		Handler: mux,
	})

	res, err := r.Render(RenderRequest{URL: "/", CanonicalOrigin: "https://example.com"})
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	want := "bin-ok|urlform-ok|multipart-ok|from-request|true:GET:arrived|302:false|true|true|true"
	if res.HTML != want {
		t.Fatalf("got %q, want %q", res.HTML, want)
	}
}

func TestFetchConcurrentSubrequestsRunInParallel(t *testing.T) {
	entered := make(chan string, 3)
	release := make(chan struct{})

	go func() {
		seen := make(map[string]bool, 3)
		for len(seen) < 3 {
			id := <-entered
			seen[id] = true
		}
		close(release)
	}()

	r := New(Config{
		BundleBytes: []byte(`
globalThis.__PB_SSR__ = {
  async render() {
    const resps = await Promise.all([
      fetch('/slow?id=1'),
      fetch('/slow?id=2'),
      fetch('/slow?id=3'),
    ]);
    const texts = await Promise.all(resps.map(r => r.text()));
    return { status: 200, html: texts.join(',') };
  }
};`),
		RenderTimeout: 2 * time.Second,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			id := req.URL.Query().Get("id")
			entered <- id
			select {
			case <-release:
				_, _ = io.WriteString(w, "ok-"+id)
			case <-req.Context().Done():
				http.Error(w, "canceled", http.StatusRequestTimeout)
			}
		}),
	})
	defer r.Close()

	res, err := r.Render(RenderRequest{URL: "/"})
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	if res.HTML != "ok-1,ok-2,ok-3" {
		t.Fatalf("got %q, want %q", res.HTML, "ok-1,ok-2,ok-3")
	}
}

func TestFetchFireAndForgetCanceledOnReturn(t *testing.T) {
	started := make(chan struct{})
	canceled := make(chan struct{})

	r := New(Config{
		BundleBytes: []byte(`
globalThis.__PB_SSR__ = {
  async render() {
    fetch('/hang');
    await fetch('/sync');
    return { status: 200, html: 'done' };
  }
};`),
		RenderTimeout: 2 * time.Second,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if req.URL.Path == "/hang" {
				close(started)
				<-req.Context().Done()
				close(canceled)
				return
			}
			select {
			case <-started:
				_, _ = io.WriteString(w, "ok")
			case <-req.Context().Done():
			}
		}),
	})
	defer r.Close()

	res, err := r.Render(RenderRequest{URL: "/"})
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	if res.HTML != "done" {
		t.Fatalf("got %q, want %q", res.HTML, "done")
	}
	select {
	case <-canceled:
	case <-time.After(time.Second):
		t.Fatal("fire-and-forget handler context was not canceled on return")
	}
}

func TestGlobalCleanupPreventsCrossRequestLeak(t *testing.T) {
	js := `
globalThis.__PB_SSR__ = {
  render({ url }) {
    if (url === '/set') {
      globalThis.leakedSecret = 'alice';
      return { status: 200, html: 'set:' + globalThis.leakedSecret };
    }
    return { status: 200, html: typeof globalThis.leakedSecret + ':' + String(globalThis.leakedSecret) };
  }
};`

	rClean := New(Config{
		BundleBytes: []byte(js),
		PoolSize:    1,
	})
	defer rClean.Close()

	if res, err := rClean.Render(RenderRequest{URL: "/set"}); err != nil || res.HTML != "set:alice" {
		t.Fatalf("set render = %+v, %v", res, err)
	}
	if res, err := rClean.Render(RenderRequest{URL: "/check"}); err != nil || res.HTML != "undefined:undefined" {
		t.Fatalf("check render = %+v, %v (expected clean global)", res, err)
	}

	rDirty := New(Config{
		BundleBytes:          []byte(js),
		PoolSize:             1,
		DisableGlobalCleanup: true,
	})
	defer rDirty.Close()

	if res, err := rDirty.Render(RenderRequest{URL: "/set"}); err != nil || res.HTML != "set:alice" {
		t.Fatalf("dirty set render = %+v, %v", res, err)
	}
	if res, err := rDirty.Render(RenderRequest{URL: "/check"}); err != nil || res.HTML != "string:alice" {
		t.Fatalf("dirty check render = %+v, %v (expected preserved global)", res, err)
	}
}

func TestFreshVMIsolatesModuleState(t *testing.T) {
	r := New(Config{
		BundleBytes: []byte(`
let counter = 0;
globalThis.__PB_SSR__ = {
  render() {
    counter++;
    return { status: 200, html: String(counter) };
  }
};`),
		PoolSize: 2,
	})
	defer r.Close()

	res1, err := r.Render(RenderRequest{URL: "/", FreshVM: true})
	if err != nil || res1.HTML != "1" {
		t.Fatalf("first FreshVM render = %+v, %v", res1, err)
	}
	res2, err := r.Render(RenderRequest{URL: "/", FreshVM: true})
	if err != nil || res2.HTML != "1" {
		t.Fatalf("second FreshVM render = %+v, %v", res2, err)
	}
	if st := r.Stats(); st.IdleVMs != 0 || st.VMCreations != 2 {
		t.Fatalf("unexpected stats after FreshVM renders: %+v", st)
	}
}

func TestMaxIdleTimeEvictsStaleVMs(t *testing.T) {
	r := New(Config{
		BundleBytes: []byte(`
globalThis.__PB_SSR__ = {
  render() {
    return { status: 200, html: 'ok' };
  }
};`),
		PoolSize:    2,
		MaxIdleTime: 20 * time.Millisecond,
	})
	defer r.Close()

	if err := r.Warmup(context.Background(), 1); err != nil {
		t.Fatalf("Warmup: %v", err)
	}
	if st := r.Stats(); st.IdleVMs != 1 || st.VMCreations != 1 {
		t.Fatalf("unexpected warmup stats: %+v", st)
	}

	time.Sleep(35 * time.Millisecond)

	res, err := r.Render(RenderRequest{URL: "/"})
	if err != nil || res.HTML != "ok" {
		t.Fatalf("Render after idle = %+v, %v", res, err)
	}
	st := r.Stats()
	if st.VMEvictions < 1 || st.VMCreations < 2 {
		t.Fatalf("expected eviction and recreation, got stats: %+v", st)
	}
}
