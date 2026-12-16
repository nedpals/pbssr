package pbssr

import (
	"bytes"
	"context"
	"errors"
	"github.com/nedpals/playground/pbssr/fetch"
	pbruntime "github.com/nedpals/playground/pbssr/runtime"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/dop251/goja"
)

func fetchText(r *Renderer, target string, opts FetchOptions) (int, string, error) {
	req := httptest.NewRequest(http.MethodGet, target, nil)
	res, err := r.Fetch(req, opts)
	if err != nil {
		return 0, "", err
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		return res.StatusCode, "", err
	}
	return res.StatusCode, string(body), nil
}

func TestRenderDeadlineDiscardsVM(t *testing.T) {
	dir := t.TempDir()
	serverDir := filepath.Join(dir, "server")
	if err := os.Mkdir(serverDir, 0755); err != nil {
		t.Fatal(err)
	}
	bundle := filepath.Join(serverDir, "entry-server.cjs")
	js := `let previous = null;
globalThis.__PB_SSR__ = {
  fetch(request) {
    if (new URL(request.url).pathname === '/slow') {
      previous = 'private';
      while (true) {}
    }
    return new Response(previous || 'clean', { status: 200 });
  }
};`
	if err := os.WriteFile(bundle, []byte(js), 0600); err != nil {
		t.Fatal(err)
	}
	r := New(Config{
		Runtime: pbruntime.Config{
			Bundle:        pbruntime.BundleFile(filepath.Join(dir, "server", "entry-server.cjs")).WithDevReload(),
			RenderTimeout: 200 * time.Millisecond,
		},
	})
	defer r.Close()
	if _, _, err := fetchText(r, "/slow", FetchOptions{}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("slow fetch: got %v, want deadline exceeded", err)
	}
	status, body, err := fetchText(r, "/", FetchOptions{})
	if err != nil || status != 200 || body != "clean" {
		t.Fatalf("next fetch: got %d, %q, %v", status, body, err)
	}
}

func TestCancelFetchReleasesRenderSlot(t *testing.T) {
	bundle := filepath.Join(t.TempDir(), "entry.cjs")
	js := `globalThis.__PB_SSR__ = {
  async fetch(request) {
    if (new URL(request.url).pathname === '/slow') await globalThis.fetch('/api/wait');
    return new Response('ready', { status: 200 });
  }
};`
	if err := os.WriteFile(bundle, []byte(js), 0600); err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	r := New(Config{
		Runtime: pbruntime.Config{
			Bundle:        pbruntime.BundleFile(bundle).WithDevReload(),
			MaxConcurrent: 1,
		},
		Fetch: fetch.Config{
			AllowFetch: allowFixtureRoutes("GET /api/wait"),
			Handler: http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				close(started)
				<-req.Context().Done()
			}),
		},
	})
	defer r.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		req := httptest.NewRequest(http.MethodGet, "/slow", nil).WithContext(ctx)
		_, err := r.Fetch(req, FetchOptions{})
		done <- err
	}()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("subrequest did not start")
	}
	if _, _, err := fetchText(r, "/", FetchOptions{}); !errors.Is(err, ErrBusy) {
		t.Fatalf("concurrent fetch: got %v, want ErrBusy", err)
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled fetch: got %v, want context.Canceled", err)
		}
	case <-time.After(time.Second):
		t.Fatal("subrequest did not stop on cancellation")
	}
	if status, body, err := fetchText(r, "/", FetchOptions{}); err != nil || status != 200 || body != "ready" {
		t.Fatalf("next fetch: got %d, %q, %v", status, body, err)
	}
}

func TestFetchPolicyAndBufferLimit(t *testing.T) {
	bundle := filepath.Join(t.TempDir(), "entry.cjs")
	js := `globalThis.__PB_SSR__ = {
  async fetch() {
    const requests = [
      globalThis.fetch('/denied'),
      globalThis.fetch('/ok', { headers: { cookie: 'injected=yes' } }),
      globalThis.fetch('/ok', { headers: { authorization: 'Bearer injected' } }),
      globalThis.fetch('/large'),
      globalThis.fetch('https://different.test/ok'),
    ];
    const rejected = await Promise.all(requests.map(p => p.then(() => false, e => e instanceof TypeError)));
    const allowed = await globalThis.fetch('/ok');
    return new Response(rejected.every(Boolean) + ':' + (await allowed.text()) + ':' + allowed.headers.get('set-cookie'), { status: 200 });
  }
};`
	if err := os.WriteFile(bundle, []byte(js), 0600); err != nil {
		t.Fatal(err)
	}
	r := New(Config{
		Runtime: pbruntime.Config{
			Bundle: pbruntime.BundleFile(bundle).WithDevReload(),
		},
		Fetch: fetch.Config{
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
		},
	})
	defer r.Close()
	opts := FetchOptions{
		Origin:            "https://example.com",
		SubrequestHeaders: http.Header{"Cookie": {"host=yes"}},
	}
	if status, body, err := fetchText(r, "//different.test/page", opts); err != nil || status != 200 || body != "true:ok:null" {
		t.Fatalf("fetch: got %d, %q, %v", status, body, err)
	}
}

func TestAllowJSCredentials(t *testing.T) {
	js := []byte(`globalThis.__PB_SSR__ = {
  async fetch() {
    const res = await globalThis.fetch('/me', {
      headers: { cookie: 'js=1', authorization: 'Bearer tok' }
    });
    return new Response(await res.text(), { status: 200 });
  }
};`)
	h := http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		_, _ = io.WriteString(w, req.Header.Get("Cookie")+"|"+req.Header.Get("Authorization"))
	})

	rDefault := New(Config{
		Runtime: pbruntime.Config{
			Bundle: pbruntime.BundleBytes("", js).WithDevReload(),
		},
		Fetch: fetch.Config{
			AllowFetch: allowFixtureRoutes("GET /me"),
			Handler:    h,
		},
	})
	defer rDefault.Close()
	if _, _, err := fetchText(rDefault, "/", FetchOptions{}); err == nil {
		t.Fatal("expected error when AllowJSCredentials is false (default)")
	}

	rAllowed := New(Config{
		Runtime: pbruntime.Config{
			Bundle: pbruntime.BundleBytes("", js).WithDevReload(),
		},
		Fetch: fetch.Config{
			AllowFetch:         allowFixtureRoutes("GET /me"),
			Handler:            h,
			AllowJSCredentials: true,
		},
	})
	defer rAllowed.Close()
	status, body, err := fetchText(rAllowed, "/", FetchOptions{})
	if err != nil || status != 200 || body != "js=1|Bearer tok" {
		t.Fatalf("AllowJSCredentials=true: got %d, %q, %v", status, body, err)
	}
}

func TestMissingBundleReturnsErrBundleNotFound(t *testing.T) {
	r := New(Config{
		Runtime: pbruntime.Config{
			Bundle: pbruntime.BundleFile(filepath.Join(t.TempDir(), "missing.cjs")).WithDevReload(),
		},
	})
	defer r.Close()
	if _, _, err := fetchText(r, "/", FetchOptions{}); !errors.Is(err, ErrBundleNotFound) {
		t.Fatalf("got err = %v, want ErrBundleNotFound", err)
	}
}

func TestRenderSyncFetchWebAPIsAndPoolReuse(t *testing.T) {
	dir := t.TempDir()
	bundle := filepath.Join(dir, "entry.cjs")
	js := `
globalThis.__PB_SSR__ = {
  async fetch(request) {
    const u = new URL(request.url);
    u.searchParams.set('added', 'yes');
    if (!u.search.includes('added=yes')) throw new Error('URLSearchParams did not sync to URL.search');

    const bytes = new TextEncoder().encode('hello');
    const decoded = new TextDecoder().decode(bytes);
    if (decoded !== 'hello') throw new Error('TextDecoder mismatch: ' + decoded);
    if (atob(btoa('abc')) !== 'abc') throw new Error('atob/btoa mismatch');

    const ac = new AbortController();
    const fd = new FormData();
    fd.append('k', 'v');
    const uuid = crypto.randomUUID();
    if (!uuid || uuid.length !== 36) throw new Error('invalid uuid: ' + uuid);

    const prev = localStorage.getItem('leak');
    if (prev !== null) throw new Error('localStorage leaked across requests: ' + prev);
    localStorage.setItem('leak', u.pathname);

    const r1 = await globalThis.fetch('/api/hello?q=' + encodeURIComponent(u.pathname), { signal: ac.signal });
    if (!(r1 instanceof Response) || !r1.ok || r1.headers.get('x-test') !== '1' || r1.headers.get('x-req') !== 'forwarded') {
      throw new Error('unexpected r1 status/header');
    }
    const data = await r1.json();

    const r2 = await globalThis.fetch(u.origin + '/api/text');
    const txt = await r2.text();

    for (const bad of ['https://evil.test/api']) {
      let blocked = false;
      try {
        await globalThis.fetch(bad);
      } catch (e) {
        if (e instanceof TypeError) {
          blocked = true;
        }
      }
      if (!blocked) throw new Error('disallowed fetch should have been rejected with TypeError: ' + bad);
    }

    return new Response('<main data-loc="' + location.pathname + '">' + data.msg + '|' + txt + '</main>', {
      status: 200,
      headers: { 'content-type': 'text/html; charset=utf-8' },
    });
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
		Runtime: pbruntime.Config{
			Bundle:        pbruntime.BundleFile(bundle).WithDevReload(),
			MaxConcurrent: 8,
		},
		Fetch: fetch.Config{
			AllowFetch: allowFixtureRoutes("GET /api/hello", "GET /api/text"),
			Handler:    mux,
		},
	})
	defer r.Close()

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			path := "/r/abc"
			if i%2 == 1 {
				path = "/other"
			}
			status, body, err := fetchText(r, path+"?stop=2", FetchOptions{
				Origin:            "https://example.com",
				SubrequestHeaders: http.Header{"X-Req": []string{"forwarded"}},
			})
			if err != nil {
				t.Errorf("Fetch(%d) error: %v", i, err)
				return
			}
			if status != 200 {
				t.Errorf("status = %d, want 200", status)
			}
			wantHTML := `<main data-loc="` + path + `">world:` + path + `|ok</main>`
			if body != wantHTML {
				t.Errorf("html = %q, want %q", body, wantHTML)
			}
		}(i)
	}
	wg.Wait()
}

func TestBundleHotReload(t *testing.T) {
	dir := t.TempDir()
	bundle := filepath.Join(dir, "entry.cjs")

	writeBundle := func(version string, modTime time.Time) {
		js := `globalThis.__PB_SSR__ = { fetch: () => new Response("` + version + `", { status: 200 }) };`
		if err := os.WriteFile(bundle, []byte(js), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(bundle, modTime, modTime); err != nil {
			t.Fatal(err)
		}
	}

	t0 := time.Now().Add(-10 * time.Second).Truncate(time.Second)
	writeBundle("v1", t0)

	r := New(Config{
		Runtime: pbruntime.Config{
			Bundle: pbruntime.BundleFile(bundle).WithDevReload(),
		},
	})
	defer r.Close()
	_, body1, err := fetchText(r, "/", FetchOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if body1 != "v1" {
		t.Fatalf("got %q, want v1", body1)
	}
	fixed := New(Config{
		Runtime: pbruntime.Config{
			Bundle: pbruntime.BundleFile(bundle),
		},
	})
	defer fixed.Close()
	if _, body, err := fetchText(fixed, "/", FetchOptions{}); err != nil || body != "v1" {
		t.Fatalf("fixed bundle initial fetch: got %q, %v", body, err)
	}

	writeBundle("v2-updated", t0.Add(2*time.Second))
	_, body2, err := fetchText(r, "/", FetchOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if body2 != "v2-updated" {
		t.Fatalf("got %q, want v2-updated", body2)
	}
	if _, body, err := fetchText(fixed, "/", FetchOptions{}); err != nil || body != "v1" {
		t.Fatalf("fixed bundle after replacement: got %q, %v", body, err)
	}
}

func TestZeroDelayTimerDrainAndConsoleLogger(t *testing.T) {
	dir := t.TempDir()
	bundle := filepath.Join(dir, "entry.cjs")
	js := `
globalThis.__PB_SSR__ = {
  fetch() {
    console.info('hello', 42);
    const id = setTimeout(() => { throw new Error('long timer should not run'); }, 30000);
    clearTimeout(id);
    return new Promise((resolve) => {
      setTimeout(() => resolve(new Response('<p>async</p>', { status: 201 })), 0);
    });
  }
};
`
	if err := os.WriteFile(bundle, []byte(js), 0o600); err != nil {
		t.Fatal(err)
	}

	var logged string
	r := New(Config{
		Runtime: pbruntime.Config{
			Bundle: pbruntime.BundleFile(bundle).WithDevReload(),
			Logger: func(level string, args ...any) {
				if level == "info" && len(args) == 2 {
					logged = args[0].(string)
				}
			},
		},
	})
	defer r.Close()
	status, body, err := fetchText(r, "/", FetchOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if status != 201 || body != "<p>async</p>" {
		t.Fatalf("unexpected result: %d %q", status, body)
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
  async fetch() {
    const resp = new Response('{"n":1}', { status: 201, headers: { 'x-foo': 'bar' } });
    if (!(resp instanceof Response) || !resp.ok || resp.headers.get('x-foo') !== 'bar') {
      throw new Error('Response shim failed');
    }
    const respJson = await resp.json();
    if (respJson.n !== 1) throw new Error('Response.json failed');

    const fmt = new Intl.DateTimeFormat('en-US', { month: 'short', day: 'numeric', year: 'numeric' }).format(new Date(Date.UTC(2026, 0, 5, 12, 0, 0)));
    const loc = new Intl.Locale('en-US').maximize();
    if (!fmt || loc.getTextInfo().direction !== 'ltr') throw new Error('Intl shim failed');
    if (new Intl.PluralRules('en').select(1) !== 'one') throw new Error('PluralRules failed');

    const msg = await new Promise((resolve) => {
      const ch = new MessageChannel();
      ch.port1.onmessage = (e) => resolve(e.data);
      ch.port2.postMessage('ping');
    });
    if (msg !== 'ping') throw new Error('MessageChannel failed');

    const r = await globalThis.fetch(bootBase + '/api/boot');
    const txt = await r.text();

    return new Response('<p>' + msg + ':' + txt + '</p>', { status: 200 });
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

	r := New(Config{
		Runtime: pbruntime.Config{
			Bundle: pbruntime.BundleFile(bundle).WithDevReload(),
		},
		Fetch: fetch.Config{
			AllowFetch: allowFixtureRoutes("GET /api/boot"),
			Handler:    mux,
		},
	})
	defer r.Close()
	status, body, err := fetchText(r, "/", FetchOptions{Origin: "https://example.com"})
	if err != nil {
		t.Fatalf("Fetch failed: %v", err)
	}
	if status != 200 || body != "<p>ping:boot-ok</p>" {
		t.Fatalf("got %d %q, want 200 %q", status, body, "<p>ping:boot-ok</p>")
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
  async fetch() {
    const g = await globalThis.fetch('/graphql', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: '{"query":"{hello}"}',
    });
    if (!g.ok) throw new Error('graphql failed: ' + g.status);
    const tResp = await globalThis.fetch('/trpc/hello');
    if (!tResp.ok) throw new Error('trpc failed: ' + tResp.status);
    const fallback = await globalThis.fetch('/some-spa-route');

    return new Response('<p>' + (await g.text()) + '|' + (await tResp.text()) + '|spa=' + fallback.status + '</p>', {
      status: 200,
    });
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

	r := New(Config{
		Runtime: pbruntime.Config{
			Bundle: pbruntime.BundleFile(bundle).WithDevReload(),
		},
		Fetch: fetch.Config{
			AllowFetch: allowFixtureRoutes("POST /graphql", "GET /trpc/hello", "GET /some-spa-route"),
			Handler:    mux,
		},
	})
	defer r.Close()
	status, body, err := fetchText(r, "/", FetchOptions{Origin: "https://example.com"})
	if err != nil {
		t.Fatalf("r.Fetch failed: %v", err)
	}
	if status != 200 || body != "<p>gql-ok|trpc-ok|spa=404</p>" {
		t.Fatalf("got %d %q, want 200 %q", status, body, "<p>gql-ok|trpc-ok|spa=404</p>")
	}
}

func TestWarmupCloseAndStats(t *testing.T) {
	r := New(Config{
		Runtime: pbruntime.Config{
			Bundle:   pbruntime.BundleBytes("", []byte(`globalThis.__PB_SSR__ = { fetch: (req) => new Response(new URL(req.url).pathname, { status: 200 }) };`)).WithDevReload(),
			PoolSize: 3,
		},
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

	status, body, err := fetchText(r, "/hello", FetchOptions{Policy: RenderPolicy{Visibility: Public, Isolation: IsolationAllowPooled}})
	if err != nil || status != 200 || body != "/hello" {
		t.Fatalf("Fetch: got %d, %q, %v", status, body, err)
	}
	st = r.Stats()
	if st.TotalRenders != 1 || st.ActiveRenders != 0 || st.IdleVMs != 3 || st.VMCreations != 3 {
		t.Fatalf("after Fetch: stats = %+v", st)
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

	if _, err := r.Fetch(httptest.NewRequest(http.MethodGet, "/", nil), FetchOptions{Policy: RenderPolicy{Visibility: Public, Isolation: IsolationAllowPooled}}); !errors.Is(err, ErrClosed) {
		t.Fatalf("Fetch after Close: got %v, want ErrClosed", err)
	}
	if err := r.Warmup(t.Context(), 1); !errors.Is(err, ErrClosed) {
		t.Fatalf("Warmup after Close: got %v, want ErrClosed", err)
	}
}

func TestMaxRendersPerVMRecycling(t *testing.T) {
	r := New(Config{
		Runtime: pbruntime.Config{
			Bundle: pbruntime.BundleBytes("", []byte(`
let count = 0;
globalThis.__PB_SSR__ = {
  fetch() {
    count++;
    return new Response(String(count), { status: 200 });
  }
};`)).WithDevReload(),
			PoolSize:        1,
			MaxRendersPerVM: 2,
		},
	})
	defer r.Close()

	var outputs []string
	for i := 0; i < 5; i++ {
		_, body, err := fetchText(r, "/", FetchOptions{Policy: RenderPolicy{Visibility: Public, Isolation: IsolationAllowPooled}})
		if err != nil {
			t.Fatalf("Fetch %d: %v", i, err)
		}
		outputs = append(outputs, body)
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
		Runtime: pbruntime.Config{
			Bundle: pbruntime.BundleBytes("virtual-ssr.cjs", []byte(`globalThis.__PB_SSR__ = { fetch: () => new Response('from-bytes', { status: 200 }) };`)).WithDevReload(),
		},
	})
	defer rBytes.Close()
	_, body, err := fetchText(rBytes, "/", FetchOptions{})
	if err != nil || body != "from-bytes" {
		t.Fatalf("BundleBytes fetch: got %q, %v", body, err)
	}

	fsys := fstest.MapFS{
		"dist/server/entry-server.cjs": &fstest.MapFile{
			Data: []byte(`globalThis.__PB_SSR__ = { fetch: () => new Response('from-fs', { status: 200 }) };`),
		},
	}
	rFS := New(Config{
		Runtime: pbruntime.Config{
			Bundle: pbruntime.BundleFS(fsys, "dist/server/entry-server.cjs").WithDevReload(),
		},
	})
	defer rFS.Close()
	_, body, err = fetchText(rFS, "/", FetchOptions{})
	if err != nil || body != "from-fs" {
		t.Fatalf("BundleFS fetch: got %q, %v", body, err)
	}

	rMissing := New(Config{
		Runtime: pbruntime.Config{
			Bundle: pbruntime.BundleFS(fsys, "dist/server/missing.cjs").WithDevReload(),
		},
	})
	defer rMissing.Close()
	if _, _, err := fetchText(rMissing, "/", FetchOptions{}); !errors.Is(err, ErrBundleNotFound) {
		t.Fatalf("missing BundleFS: got %v, want ErrBundleNotFound", err)
	}
}

func TestOnInitVMHook(t *testing.T) {
	r := New(Config{
		Runtime: pbruntime.Config{
			Bundle: pbruntime.BundleBytes("", []byte(`globalThis.__PB_SSR__ = { fetch: () => new Response(globalThis.__customHost('go'), { status: 200 }) };`)).WithDevReload(),
			OnInitVM: func(vm *goja.Runtime) error {
				return vm.Set("__customHost", func(s string) string {
					return "hello-" + s
				})
			},
		},
	})
	defer r.Close()
	_, body, err := fetchText(r, "/", FetchOptions{})
	if err != nil || body != "hello-go" {
		t.Fatalf("OnInitVM fetch: got %q, %v", body, err)
	}

	sentinel := errors.New("hook boom")
	rFail := New(Config{
		Runtime: pbruntime.Config{
			Bundle: pbruntime.BundleBytes("", []byte(`globalThis.__PB_SSR__ = { fetch: () => new Response('never') };`)).WithDevReload(),
			OnInitVM: func(vm *goja.Runtime) error {
				return sentinel
			},
		},
	})
	defer rFail.Close()
	if _, _, err := fetchText(rFail, "/", FetchOptions{}); !errors.Is(err, sentinel) {
		t.Fatalf("OnInitVM error: got %v, want %v", err, sentinel)
	}
}

func TestAcquireTimeout(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	r := New(Config{
		Runtime: pbruntime.Config{
			Bundle: pbruntime.BundleBytes("", []byte(`
globalThis.__PB_SSR__ = {
  async fetch(request) {
    const p = new URL(request.url).pathname;
    if (p === '/hold') await globalThis.fetch('/hold');
    return new Response(p, { status: 200 });
  }
};`)).WithDevReload(),
			MaxConcurrent:  1,
			AcquireTimeout: 120 * time.Millisecond,
		},
		Fetch: fetch.Config{
			AllowFetch: allowFixtureRoutes("GET /hold"),
			Handler: http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				close(started)
				<-release
				_, _ = io.WriteString(w, "ok")
			}),
		},
	})
	defer r.Close()

	done := make(chan error, 1)
	go func() {
		_, _, err := fetchText(r, "/hold", FetchOptions{})
		done <- err
	}()
	<-started

	// Second request times out waiting for the single slot.
	if _, _, err := fetchText(r, "/timeout", FetchOptions{}); !errors.Is(err, ErrBusy) {
		t.Fatalf("expected ErrBusy on AcquireTimeout, got %v", err)
	}

	// Third request succeeds once the first releases the slot before AcquireTimeout.
	go func() {
		time.Sleep(25 * time.Millisecond)
		close(release)
	}()
	_, body, err := fetchText(r, "/acquired", FetchOptions{})
	if err != nil || body != "/acquired" {
		t.Fatalf("expected slot acquisition after release: got %q, %v", body, err)
	}
	if err := <-done; err != nil {
		t.Fatalf("first fetch failed: %v", err)
	}
}

func TestThenableReturnValue(t *testing.T) {
	r := New(Config{
		Runtime: pbruntime.Config{
			Bundle: pbruntime.BundleBytes("", []byte(`
globalThis.__PB_SSR__ = {
  fetch(request) {
    return {
      then(resolve) {
        setTimeout(() => resolve(new Response('thenable:' + new URL(request.url).pathname, { status: 200 })), 0);
      }
    };
  }
};`)).WithDevReload(),
		},
	})
	defer r.Close()
	_, body, err := fetchText(r, "/ok", FetchOptions{})
	if err != nil || body != "thenable:/ok" {
		t.Fatalf("thenable fetch: got %q, %v", body, err)
	}
}

func TestMaxFetchCount(t *testing.T) {
	r := New(Config{
		Runtime: pbruntime.Config{
			Bundle: pbruntime.BundleBytes("", []byte(`
globalThis.__PB_SSR__ = {
  async fetch() {
    const a = await (await globalThis.fetch('/ping')).text();
    const b = await (await globalThis.fetch('/ping')).text();
    let blocked = false;
    try {
      await globalThis.fetch('/ping');
    } catch (e) {
      blocked = e instanceof TypeError;
    }
    return new Response(a + ':' + b + ':' + blocked, { status: 200 });
  }
};`)).WithDevReload(),
		},
		Fetch: fetch.Config{
			MaxFetchCount: 2,
			AllowFetch:    allowFixtureRoutes("GET /ping"),
			Handler: http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				_, _ = io.WriteString(w, "pong")
			}),
		},
	})
	defer r.Close()
	_, body, err := fetchText(r, "/", FetchOptions{})
	if err != nil || body != "pong:pong:true" {
		t.Fatalf("MaxFetchCount: got %q, %v", body, err)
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
		Runtime: pbruntime.Config{
			Bundle: pbruntime.BundleBytes("", []byte(`
globalThis.__PB_SSR__ = {
  async fetch() {
    const rBin = await globalThis.fetch('/bin', { method: 'POST', body: new Uint8Array([0x00, 0xff, 0x10, 0x20]) });
    const sp = new URLSearchParams({ a: '1 2' });
    const rUrlForm = await globalThis.fetch('/form-url', { method: 'POST', body: sp });

    const fd = new FormData();
    fd.append('name', 'alice');
    fd.append('file', new File([new Uint8Array([1, 2, 3])], 'hello.bin', { type: 'application/octet-stream' }));
    const rMulti = await globalThis.fetch('/multipart', { method: 'POST', body: fd });

    const reqObj = new Request('/req-body', { method: 'POST', body: 'from-request' });
    const rReq = await globalThis.fetch(reqObj);

    const rFollow = await globalThis.fetch('/redir-start', { method: 'POST', body: 'drop-me' });
    const rManual = await globalThis.fetch('/redir-start', { redirect: 'manual' });
    const rErr = await globalThis.fetch('/redir-start', { redirect: 'error' }).then(() => false, e => e instanceof TypeError);
    const rSSRF = await globalThis.fetch('/redir-ssrf').then(() => false, e => e instanceof TypeError);
    const rLoop = await globalThis.fetch('/redir-loop').then(() => false, e => e instanceof TypeError);

    return new Response([
      await rBin.text(),
      await rUrlForm.text(),
      await rMulti.text(),
      await rReq.text(),
      rFollow.redirected + ':' + (await rFollow.text()),
      rManual.status + ':' + rManual.redirected,
      String(rErr),
      String(rSSRF),
      String(rLoop),
    ].join('|'), { status: 200 });
  }
};`)).WithDevReload(),
		},
		Fetch: fetch.Config{
			AllowFetch: allowFixtureRoutes("POST /bin", "POST /form-url", "POST /multipart", "POST /req-body", "POST /redir-start", "GET /redir-start", "GET /redir-final", "GET /redir-ssrf", "GET /redir-loop"),
			Handler:    mux,
		},
	})
	defer r.Close()

	_, body, err := fetchText(r, "/", FetchOptions{Origin: "https://example.com"})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	want := "bin-ok|urlform-ok|multipart-ok|from-request|true:GET:arrived|302:false|true|true|true"
	if body != want {
		t.Fatalf("got %q, want %q", body, want)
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
		Runtime: pbruntime.Config{
			Bundle: pbruntime.BundleBytes("", []byte(`
globalThis.__PB_SSR__ = {
  async fetch() {
    const resps = await Promise.all([
      globalThis.fetch('/slow?id=1'),
      globalThis.fetch('/slow?id=2'),
      globalThis.fetch('/slow?id=3'),
    ]);
    const texts = await Promise.all(resps.map(r => r.text()));
    return new Response(texts.join(','), { status: 200 });
  }
};`)).WithDevReload(),
			RenderTimeout: 2 * time.Second,
		},
		Fetch: fetch.Config{
			AllowFetch: allowFixtureRoutes("GET /slow"),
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
		},
	})
	defer r.Close()

	_, body, err := fetchText(r, "/", FetchOptions{})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if body != "ok-1,ok-2,ok-3" {
		t.Fatalf("got %q, want %q", body, "ok-1,ok-2,ok-3")
	}
}

func TestFetchFireAndForgetCanceledOnReturn(t *testing.T) {
	started := make(chan struct{})
	canceled := make(chan struct{})

	r := New(Config{
		Runtime: pbruntime.Config{
			Bundle: pbruntime.BundleBytes("", []byte(`
globalThis.__PB_SSR__ = {
  async fetch() {
    globalThis.fetch('/hang');
    await globalThis.fetch('/sync');
    return new Response('done', { status: 200 });
  }
};`)).WithDevReload(),
			RenderTimeout: 2 * time.Second,
		},
		Fetch: fetch.Config{
			AllowFetch: allowFixtureRoutes("GET /hang", "GET /sync"),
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
		},
	})
	defer r.Close()

	_, body, err := fetchText(r, "/", FetchOptions{})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if body != "done" {
		t.Fatalf("got %q, want %q", body, "done")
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
  fetch(request) {
    if (new URL(request.url).pathname === '/set') {
      globalThis.leakedSecret = 'alice';
      return new Response('set:' + globalThis.leakedSecret, { status: 200 });
    }
    return new Response(typeof globalThis.leakedSecret + ':' + String(globalThis.leakedSecret), { status: 200 });
  }
};`

	rClean := New(Config{
		Runtime: pbruntime.Config{
			Bundle:   pbruntime.BundleBytes("", []byte(js)).WithDevReload(),
			PoolSize: 1,
		},
	})
	defer rClean.Close()

	if _, body, err := fetchText(rClean, "/set", FetchOptions{Policy: RenderPolicy{Visibility: Public, Isolation: IsolationAllowPooled}}); err != nil || body != "set:alice" {
		t.Fatalf("set fetch = %q, %v", body, err)
	}
	if _, body, err := fetchText(rClean, "/check", FetchOptions{Policy: RenderPolicy{Visibility: Public, Isolation: IsolationAllowPooled}}); err != nil || body != "undefined:undefined" {
		t.Fatalf("check fetch = %q, %v (expected clean global)", body, err)
	}

	rDirty := New(Config{
		Runtime: pbruntime.Config{
			Bundle:               pbruntime.BundleBytes("", []byte(js)).WithDevReload(),
			PoolSize:             1,
			DisableGlobalCleanup: true,
		},
	})
	defer rDirty.Close()

	if _, body, err := fetchText(rDirty, "/set", FetchOptions{Policy: RenderPolicy{Visibility: Public, Isolation: IsolationAllowPooled}}); err != nil || body != "set:alice" {
		t.Fatalf("dirty set fetch = %q, %v", body, err)
	}
	if _, body, err := fetchText(rDirty, "/check", FetchOptions{Policy: RenderPolicy{Visibility: Public, Isolation: IsolationAllowPooled}}); err != nil || body != "string:alice" {
		t.Fatalf("dirty check fetch = %q, %v (expected preserved global)", body, err)
	}
}

func TestFreshVMIsolatesModuleState(t *testing.T) {
	r := New(Config{
		Runtime: pbruntime.Config{
			Bundle: pbruntime.BundleBytes("", []byte(`
let counter = 0;
globalThis.__PB_SSR__ = {
  fetch() {
    counter++;
    return new Response(String(counter), { status: 200 });
  }
};`)).WithDevReload(),
			PoolSize: 2,
		},
	})
	defer r.Close()

	_, body1, err := fetchText(r, "/", FetchOptions{})
	if err != nil || body1 != "1" {
		t.Fatalf("first fresh fetch = %q, %v", body1, err)
	}
	_, body2, err := fetchText(r, "/", FetchOptions{})
	if err != nil || body2 != "1" {
		t.Fatalf("second fresh fetch = %q, %v", body2, err)
	}
	if st := r.Stats(); st.IdleVMs != 0 || st.VMCreations != 2 {
		t.Fatalf("unexpected stats after fresh fetches: %+v", st)
	}
}

func TestMaxIdleTimeEvictsStaleVMs(t *testing.T) {
	r := New(Config{
		Runtime: pbruntime.Config{
			Bundle: pbruntime.BundleBytes("", []byte(`
globalThis.__PB_SSR__ = {
  fetch() {
    return new Response('ok', { status: 200 });
  }
};`)).WithDevReload(),
			PoolSize:    2,
			MaxIdleTime: 20 * time.Millisecond,
		},
	})
	defer r.Close()

	if err := r.Warmup(context.Background(), 1); err != nil {
		t.Fatalf("Warmup: %v", err)
	}
	if st := r.Stats(); st.IdleVMs != 1 || st.VMCreations != 1 {
		t.Fatalf("unexpected warmup stats: %+v", st)
	}

	time.Sleep(35 * time.Millisecond)

	_, body, err := fetchText(r, "/", FetchOptions{Policy: RenderPolicy{Visibility: Public, Isolation: IsolationAllowPooled}})
	if err != nil || body != "ok" {
		t.Fatalf("Fetch after idle = %q, %v", body, err)
	}
	st := r.Stats()
	if st.VMEvictions < 1 || st.VMCreations < 2 {
		t.Fatalf("expected eviction and recreation, got stats: %+v", st)
	}
}

func TestProductionSafeDefaultsAndNegativeOverrides(t *testing.T) {
	r := New(Config{
		Runtime: pbruntime.Config{
			Bundle: pbruntime.BundleBytes("", []byte(`globalThis.__PB_SSR__ = { fetch: () => new Response('ok') };`)).WithDevReload(),
		},
	})
	defer r.Close()

	wantConcurrent := max(2, min(8, runtime.GOMAXPROCS(0)))
	if r.cfg.Runtime.RenderTimeout != 3*time.Second {
		t.Fatalf("RenderTimeout = %v, want 3s", r.cfg.Runtime.RenderTimeout)
	}
	if r.cfg.Runtime.MaxConcurrent != wantConcurrent {
		t.Fatalf("MaxConcurrent = %d, want %d", r.cfg.Runtime.MaxConcurrent, wantConcurrent)
	}
	if r.cfg.Runtime.PoolSize != wantConcurrent {
		t.Fatalf("PoolSize = %d, want %d", r.cfg.Runtime.PoolSize, wantConcurrent)
	}
	if r.cfg.Runtime.MaxRendersPerVM != 500 {
		t.Fatalf("MaxRendersPerVM = %d, want 500", r.cfg.Runtime.MaxRendersPerVM)
	}
	if r.cfg.Runtime.MaxIdleTime != 5*time.Minute {
		t.Fatalf("MaxIdleTime = %v, want 5m", r.cfg.Runtime.MaxIdleTime)
	}
	if r.cfg.Fetch.MaxFetchCount != 32 {
		t.Fatalf("MaxFetchCount = %d, want 32", r.cfg.Fetch.MaxFetchCount)
	}
	if r.cfg.Fetch.MaxFetchResponseBytes != 8<<20 {
		t.Fatalf("MaxFetchResponseBytes = %d, want %d", r.cfg.Fetch.MaxFetchResponseBytes, 8<<20)
	}
	if r.cfg.MaxResponseBodyBytes != 8<<20 {
		t.Fatalf("MaxResponseBodyBytes = %d, want %d", r.cfg.MaxResponseBodyBytes, 8<<20)
	}
	if r.cfg.Fetch.AllowJSCredentials {
		t.Fatal("AllowJSCredentials = true, want false")
	}

	// Negative values disable limits cleanly.
	rUnlimited := New(Config{
		Runtime: pbruntime.Config{
			Bundle: pbruntime.BundleBytes("", []byte(`
globalThis.__PB_SSR__ = {
  async fetch() {
    for (let i = 0; i < 35; i++) {
      const res = await globalThis.fetch('/ping');
      await res.text();
    }
    return new Response('ok', { status: 200 });
  }
};`)).WithDevReload(),
			RenderTimeout:   -1,
			MaxConcurrent:   -1,
			MaxRendersPerVM: -1,
			MaxIdleTime:     -1,
		},
		Fetch: fetch.Config{
			AllowFetch: allowFixtureRoutes("GET /ping"),
			Handler: http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				_, _ = io.WriteString(w, "pong")
			}),
			MaxFetchCount:         -1,
			MaxFetchResponseBytes: -1,
		},
		MaxResponseBodyBytes: -1,
	})
	defer rUnlimited.Close()

	if rUnlimited.cfg.Runtime.MaxConcurrent >= 0 {
		t.Fatalf("expected negative MaxConcurrent, got %d", rUnlimited.cfg.Runtime.MaxConcurrent)
	}
	if rUnlimited.cfg.Runtime.PoolSize != max(2, runtime.GOMAXPROCS(0)) {
		t.Fatalf("PoolSize = %d, want %d", rUnlimited.cfg.Runtime.PoolSize, max(2, runtime.GOMAXPROCS(0)))
	}
	if status, body, err := fetchText(rUnlimited, "/", FetchOptions{}); err != nil || status != 200 || body != "ok" {
		t.Fatalf("unlimited fetch: got %d, %q, %v", status, body, err)
	}
}

// allowFixtureRoutes grants only the methods and paths exercised by a test bundle.
func allowFixtureRoutes(routes ...string) func(*http.Request) bool {
	return func(r *http.Request) bool {
		for _, route := range routes {
			if route == r.Method+" "+r.URL.Path {
				return true
			}
		}
		return false
	}
}
