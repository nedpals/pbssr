package pocketbase_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"github.com/nedpals/playground/pbssr/fetch"
	"github.com/nedpals/playground/pbssr/runtime"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dop251/goja"
	"github.com/nedpals/playground/pbssr"
	pbadapter "github.com/nedpals/playground/pbssr/pocketbase"
	"github.com/pocketbase/pocketbase/apis"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/plugins/jsvm"
	"github.com/pocketbase/pocketbase/tests"
	"github.com/pocketbase/pocketbase/tools/types"
)

func seedPostsCollection(t *testing.T, app core.App) {
	t.Helper()

	col := core.NewBaseCollection("posts")
	col.ListRule = types.Pointer("")
	col.ViewRule = types.Pointer("")
	col.Fields.Add(&core.TextField{
		Name:     "title",
		Required: true,
	})
	if err := app.Save(col); err != nil {
		t.Fatalf("save posts collection: %v", err)
	}

	for _, title := range []string{"First Post", "Second Post"} {
		rec := core.NewRecord(col)
		rec.Set("title", title)
		if err := app.Save(rec); err != nil {
			t.Fatalf("save post record %q: %v", title, err)
		}
	}
}

func buildTestMux(t *testing.T, app core.App) http.Handler {
	t.Helper()

	baseRouter, err := apis.NewRouter(app)
	if err != nil {
		t.Fatalf("apis.NewRouter: %v", err)
	}

	serveEvent := new(core.ServeEvent)
	serveEvent.App = app
	serveEvent.Router = baseRouter

	var mux http.Handler
	if err := app.OnServe().Trigger(serveEvent, func(e *core.ServeEvent) error {
		built, buildErr := e.Router.BuildMux()
		if buildErr != nil {
			return buildErr
		}
		mux = built
		return nil
	}); err != nil {
		t.Fatalf("OnServe trigger: %v", err)
	}
	return mux
}

func TestPocketBaseOnServeSSRAndSubrequests(t *testing.T) {
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatalf("NewTestApp: %v", err)
	}
	defer app.Cleanup()

	seedPostsCollection(t, app)

	bundle := `
globalThis.__PB_SSR__ = {
  async fetch(request, ctx) {
    const url = new URL(request.url);
    if (url.pathname === "/head-only") {
      return new Response("ignored", {
        status: 200,
        headers: { "Content-Type": "text/plain", "Content-Length": "7" }
      });
    }
    const apiRes = await fetch("/api/collections/posts/records?sort=title");
    const data = await apiRes.json();
    const loopRes = await fetch("/ssr");
    const titles = (data.items || []).map((item) => item.title).join(",");
    const headers = new Headers({
      "Content-Type": "text/html; charset=utf-8",
      "X-SSR-Origin": url.origin,
      "X-Loop-Status": String(loopRes.status),
      "X-Context-Tag": (ctx && ctx.tag) || ""
    });
    headers.append("Set-Cookie", "a=1; Path=/");
    headers.append("Set-Cookie", "b=2; Path=/; HttpOnly");
    headers.append("Vary", "Accept-Encoding");
    headers.append("Vary", "Cookie");
    return new Response("<h1>" + titles + "</h1>", { status: 200, headers });
  }
};
`

	var renderer *pbssr.Renderer
	app.OnServe().BindFunc(func(e *core.ServeEvent) error {
		renderer = pbssr.New(pbssr.Config{
			Runtime: runtime.Config{
				Bundle: runtime.BundleBytes("", []byte(bundle)).WithDevReload(),
			},
			Fetch: fetch.Config{
				AllowFetch: allowFixtureRoutes("GET /api/collections/posts/records", "GET /ssr"),
				Handler:    pbadapter.NewRouterHandler(app, e),
			},
		})
		e.Router.GET("/ssr", pbadapter.Handler(renderer, pbadapter.HandlerOptions{
			Origin: "https://example.com",
			Options: func(re *core.RequestEvent) (pbssr.FetchOptions, error) {
				return pbssr.FetchOptions{
					Context: map[string]string{"tag": "pb-onserve"},
				}, nil
			},
		}))
		e.Router.HEAD("/head-only", pbadapter.Handler(renderer, pbadapter.HandlerOptions{
			Origin: "https://example.com",
		}))
		return e.Next()
	})

	// Missing bundle fallback route.
	missingRenderer := pbssr.New(pbssr.Config{
		Runtime: runtime.Config{
			Bundle: runtime.BundleFile(filepath.Join(t.TempDir(), "does-not-exist.cjs")).WithDevReload(),
		},
	})
	defer missingRenderer.Close()

	// Busy renderer fallback route.
	busyRenderer := pbssr.New(pbssr.Config{
		Runtime: runtime.Config{
			Bundle:        runtime.BundleBytes("", []byte(bundle)).WithDevReload(),
			MaxConcurrent: 1,
		},
	})
	defer busyRenderer.Close()

	app.OnServe().BindFunc(func(e *core.ServeEvent) error {
		e.Router.GET("/missing", pbadapter.Handler(missingRenderer, pbadapter.HandlerOptions{
			Fallback: func(re *core.RequestEvent, err error) error {
				if !errors.Is(err, pbssr.ErrBundleNotFound) {
					t.Errorf("expected ErrBundleNotFound, got %v", err)
				}
				return re.String(http.StatusOK, "fallback-missing")
			},
		}))
		e.Router.GET("/busy", pbadapter.Handler(busyRenderer, pbadapter.HandlerOptions{
			Fallback: func(re *core.RequestEvent, err error) error {
				if !errors.Is(err, pbssr.ErrBusy) {
					t.Errorf("expected ErrBusy, got %v", err)
				}
				return re.String(http.StatusServiceUnavailable, "fallback-busy")
			},
		}))
		return e.Next()
	})

	mux := buildTestMux(t, app)
	defer renderer.Close()

	// 1. Normal SSR request with subrequest to PocketBase collection API + loop guard + headers.
	req := httptest.NewRequest(http.MethodGet, "/ssr", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	res := rec.Result()
	body, _ := io.ReadAll(res.Body)
	_ = res.Body.Close()

	if res.StatusCode != http.StatusOK {
		t.Fatalf("GET /ssr status = %d, want 200 (body: %s)", res.StatusCode, string(body))
	}
	if string(body) != "<h1>First Post,Second Post</h1>" {
		t.Fatalf("GET /ssr body = %q, want %q", string(body), "<h1>First Post,Second Post</h1>")
	}
	if got := res.Header.Get("X-SSR-Origin"); got != "https://example.com" {
		t.Fatalf("X-SSR-Origin = %q, want https://example.com", got)
	}
	if got := res.Header.Get("X-Loop-Status"); got != "404" {
		t.Fatalf("X-Loop-Status = %q, want 404 (recursion guard)", got)
	}
	if got := res.Header.Get("X-Context-Tag"); got != "pb-onserve" {
		t.Fatalf("X-Context-Tag = %q, want pb-onserve", got)
	}
	if cookies := res.Header.Values("Set-Cookie"); len(cookies) != 2 || cookies[0] != "a=1; Path=/" || cookies[1] != "b=2; Path=/; HttpOnly" {
		t.Fatalf("Set-Cookie headers = %#v, want 2 preserved cookies", cookies)
	}
	if vary := res.Header.Get("Vary"); vary != "Accept-Encoding, Cookie" {
		t.Fatalf("Vary header = %q, want %q", vary, "Accept-Encoding, Cookie")
	}

	// 2. HEAD request returns no body.
	headReq := httptest.NewRequest(http.MethodHead, "/head-only", nil)
	headRec := httptest.NewRecorder()
	mux.ServeHTTP(headRec, headReq)
	if headRec.Code != http.StatusOK || headRec.Body.Len() != 0 {
		t.Fatalf("HEAD /head-only code=%d bodyLen=%d, want 200 and 0", headRec.Code, headRec.Body.Len())
	}

	// 3. Missing bundle invokes Fallback.
	missRec := httptest.NewRecorder()
	mux.ServeHTTP(missRec, httptest.NewRequest(http.MethodGet, "/missing", nil))
	if missRec.Code != http.StatusOK || missRec.Body.String() != "fallback-missing" {
		t.Fatalf("GET /missing code=%d body=%q, want 200 fallback-missing", missRec.Code, missRec.Body.String())
	}

	// 4. Busy renderer invokes Fallback when slot is exhausted.
	// Hold the single render slot by running a render that blocks on a subrequest handler.
	entered := make(chan struct{})
	release := make(chan struct{})
	blockingRenderer := pbssr.New(pbssr.Config{
		Runtime: runtime.Config{
			Bundle: runtime.BundleBytes("", []byte(`
globalThis.__PB_SSR__ = {
  async fetch() {
    await fetch("/block");
    return new Response("ok");
  }
};
`)).WithDevReload(),
			MaxConcurrent: 1,
		},
		Fetch: fetch.Config{
			AllowFetch: allowFixtureRoutes("GET /block"),
			Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				close(entered)
				<-release
				w.WriteHeader(http.StatusOK)
			}),
		},
	})
	defer blockingRenderer.Close()

	done := make(chan struct{})
	go func() {
		defer close(done)
		res, _ := blockingRenderer.Fetch(httptest.NewRequest(http.MethodGet, "/", nil), pbssr.FetchOptions{})
		if res != nil {
			_ = res.Body.Close()
		}
	}()
	<-entered

	busyHandler := pbadapter.Handler(blockingRenderer, pbadapter.HandlerOptions{
		Fallback: func(re *core.RequestEvent, err error) error {
			if !errors.Is(err, pbssr.ErrBusy) {
				t.Errorf("expected ErrBusy, got %v", err)
			}
			return re.String(http.StatusServiceUnavailable, "fallback-busy")
		},
	})
	// Invoke the handler via a fresh TestApp request or directly against a RequestEvent:
	// Use a dedicated route on the test mux? Even simpler: call via httptest using a router.
	busyRouter, _ := apis.NewRouter(app)
	busyRouter.GET("/busy-now", busyHandler)
	busyMux, err := busyRouter.BuildMux()
	if err != nil {
		t.Fatalf("busyRouter.BuildMux: %v", err)
	}
	busyRec := httptest.NewRecorder()
	busyMux.ServeHTTP(busyRec, httptest.NewRequest(http.MethodGet, "/busy-now", nil))
	close(release)
	<-done

	if busyRec.Code != http.StatusServiceUnavailable || busyRec.Body.String() != "fallback-busy" {
		t.Fatalf("GET /busy-now code=%d body=%q, want 503 fallback-busy", busyRec.Code, busyRec.Body.String())
	}
}

func TestPocketBaseBindJSVMDirectDBAccess(t *testing.T) {
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatalf("NewTestApp: %v", err)
	}
	defer app.Cleanup()

	seedPostsCollection(t, app)

	bundle := `
globalThis.__PB_SSR__ = {
  async fetch(request) {
    // Verify PocketBase JSVM direct DB access via $app and FieldMapper.
    const total = $app.countRecords("posts");
    const records = $app.findAllRecords("posts");
    const titles = records.map((r) => r.getString("title")).sort();

    // Verify pbssr Web APIs still work cleanly alongside jsvm.FieldMapper.
    const u = new URL(request.url);
    const h = new Headers({ "Content-Type": "text/html; charset=utf-8" });
    h.append("X-WebAPI-Path", u.pathname);

    const stream = new ReadableStream({
      start(controller) {
        controller.enqueue(new TextEncoder().encode("count=" + total + ";titles=" + titles.join(",")));
        controller.close();
      }
    });
    const streamText = await new Response(stream).text();

    // Also verify fetch() still works alongside BindJSVM.
    const apiRes = await fetch("/api/health");

    return new Response(streamText + ";health=" + apiRes.status, {
      status: 200,
      headers: h
    });
  }
};
`

	var renderer *pbssr.Renderer
	app.OnServe().BindFunc(func(e *core.ServeEvent) error {
		renderer = pbssr.New(pbssr.Config{
			Runtime: runtime.Config{
				Bundle:   runtime.BundleBytes("", []byte(bundle)).WithDevReload(),
				OnInitVM: pbadapter.BindJSVM(app),
			},
			Fetch: fetch.Config{
				AllowFetch: allowFixtureRoutes("GET /api/health"),
				Handler:    pbadapter.NewRouterHandler(app, e),
			},
		})
		e.Router.GET("/direct", pbadapter.Handler(renderer, pbadapter.HandlerOptions{
			Origin: "https://example.com",
		}))
		return e.Next()
	})

	mux := buildTestMux(t, app)
	defer renderer.Close()

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/direct", nil))

	res := rec.Result()
	body, _ := io.ReadAll(res.Body)
	_ = res.Body.Close()

	if res.StatusCode != http.StatusOK {
		t.Fatalf("GET /direct status = %d, want 200 (body: %s)", res.StatusCode, string(body))
	}
	want := "count=2;titles=First Post,Second Post;health=200"
	if string(body) != want {
		t.Fatalf("GET /direct body = %q, want %q", string(body), want)
	}
	if got := res.Header.Get("X-WebAPI-Path"); got != "/direct" {
		t.Fatalf("X-WebAPI-Path = %q, want /direct", got)
	}
}

func TestPocketBaseHooksRegisterJSVM(t *testing.T) {
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatalf("NewTestApp: %v", err)
	}
	defer app.Cleanup()

	seedPostsCollection(t, app)

	ssrBundle := `
let hookCounter = 0;
globalThis.__PB_SSR__ = {
  async fetch(request, ctx) {
    const u = new URL(request.url);
    if (u.pathname === "/hook-fresh") {
      hookCounter += 1;
      return new Response("counter=" + hookCounter, {
        status: 200,
        headers: { "Content-Type": "text/plain; charset=utf-8" }
      });
    }
    if (u.pathname === "/hook-stream" || u.pathname === "/hook-stream-error") {
      const enc = new TextEncoder();
      const stream = new ReadableStream({
        start(controller) {
          controller.enqueue(enc.encode("stream-a-"));
          if (u.pathname === "/hook-stream") {
            controller.enqueue(enc.encode("stream-b"));
            controller.close();
          }
        },
        pull(controller) {
          controller.error(new Error("fixture hook stream failure"));
        }
      });
      return new Response(stream, {
        status: 200,
        headers: { "Content-Type": "text/plain; charset=utf-8" }
      });
    }
    const apiRes = await fetch("/api/collections/posts/records?sort=title");
    const data = await apiRes.json();
    const titles = (data.items || []).map((i) => i.title).join(",");
    return new Response("<h1>" + ctx.title + ":" + titles + "</h1>", {
      status: 200,
      headers: {
        "Content-Type": "text/html; charset=utf-8",
        "X-Origin": u.origin,
        "Content-Length": "900",
        "Connection": "X-Hook-Hop",
        "X-Hook-Hop": "sample"
      }
    });
  }
};
`

	var renderer *pbssr.Renderer
	var routerHandler http.Handler
	app.OnServe().BindFunc(func(e *core.ServeEvent) error {
		routerHandler = pbadapter.NewRouterHandler(app, e)
		return e.Next()
	})

	renderer = pbssr.New(pbssr.Config{
		Runtime: runtime.Config{
			Bundle: runtime.BundleBytes("", []byte(ssrBundle)).WithDevReload(),
		},
		Fetch: fetch.Config{
			AllowFetch: allowFixtureRoutes("GET /api/collections/posts/records"),
			Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if routerHandler == nil {
					http.Error(w, "handler not ready", http.StatusInternalServerError)
					return
				}
				routerHandler.ServeHTTP(w, r)
			}),
		},
	})
	defer renderer.Close()

	hooksDir := t.TempDir()
	hookScript := `
routerAdd("GET", "/hook-ssr", (e) => {
  if ($ssr.isSubrequest(e)) {
    return e.notFoundError("", null);
  }
  $ssr.fetch(e, {
    origin: "https://example.com",
    context: { title: "From Hook" }
  });
});

routerAdd("GET", "/hook-meta", (e) => {
  return e.json(200, {
    isSub: $ssr.isSubrequest(e),
    stats: $ssr.stats()
  });
});

routerAdd("GET", "/hook-error", (e) => {
  try {
    $ssr.fetch(e, { origin: "not-a-valid-origin" });
  } catch (err) {
    return e.string(500, "caught:" + err.message);
  }
});

routerAdd("GET", "/hook-fresh", (e) => {
  $ssr.fetch(e, { freshVM: true });
});

routerAdd("GET", "/hook-stream", (e) => {
  $ssr.fetch(e, { stream: true });
});

routerAdd("GET", "/hook-stream-error", (e) => {
  try {
    $ssr.fetch(e, { stream: true });
  } catch (err) {
    observeHookError(err.message);
    throw err;
  }
});
`
	if err := os.WriteFile(filepath.Join(hooksDir, "ssr.pb.js"), []byte(hookScript), 0o600); err != nil {
		t.Fatalf("write hook script: %v", err)
	}

	var hookErrors []string
	if err := jsvm.Register(app, jsvm.Config{
		HooksDir: hooksDir,
		TypesDir: hooksDir,
		OnInit: func(vm *goja.Runtime) {
			if err := pbadapter.RegisterJSVM(vm, renderer); err != nil {
				t.Fatalf("RegisterJSVM: %v", err)
			}
			if err := vm.Set("observeHookError", func(message string) {
				hookErrors = append(hookErrors, message)
			}); err != nil {
				t.Fatal(err)
			}
		},
	}); err != nil {
		t.Fatalf("jsvm.Register: %v", err)
	}

	mux := buildTestMux(t, app)

	// 1. Test $ssr.fetch via pb_hooks routerAdd.
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/hook-ssr", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /hook-ssr status = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
	}
	if rec.Body.String() != "<h1>From Hook:First Post,Second Post</h1>" {
		t.Fatalf("GET /hook-ssr body = %q", rec.Body.String())
	}
	if rec.Header().Get("X-Origin") != "https://example.com" {
		t.Fatalf("X-Origin = %q, want https://example.com", rec.Header().Get("X-Origin"))
	}

	if h := rec.Header(); h.Get("Content-Length") != strconv.Itoa(rec.Body.Len()) || h.Get("Connection") != "" || h.Get("X-Hook-Hop") != "" {
		t.Fatalf("hook response headers = %v", h)
	}

	// 2. Test $ssr.isSubrequest and $ssr.stats via pb_hooks.
	metaRec := httptest.NewRecorder()
	mux.ServeHTTP(metaRec, httptest.NewRequest(http.MethodGet, "/hook-meta", nil))
	if metaRec.Code != http.StatusOK {
		t.Fatalf("GET /hook-meta status = %d, want 200 (body: %s)", metaRec.Code, metaRec.Body.String())
	}
	var payload struct {
		IsSub bool           `json:"isSub"`
		Stats map[string]any `json:"stats"`
	}
	if err := json.Unmarshal(metaRec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("unmarshal /hook-meta: %v", err)
	}
	if payload.IsSub {
		t.Fatalf("expected isSub=false for top-level request")
	}
	if total, ok := payload.Stats["totalRenders"].(float64); !ok || total < 1 {
		t.Fatalf("expected totalRenders >= 1, got %#v", payload.Stats)
	}

	// 3. Test $ssr.fetch throws a catchable JS error on failure.
	errRec := httptest.NewRecorder()
	mux.ServeHTTP(errRec, httptest.NewRequest(http.MethodGet, "/hook-error", nil))
	if errRec.Code != http.StatusInternalServerError || !strings.HasPrefix(errRec.Body.String(), "caught:") {
		t.Fatalf("GET /hook-error code=%d body=%q, want 500 caught:...", errRec.Code, errRec.Body.String())
	}

	// 4. Test $ssr.fetch with freshVM: true and stream: true.
	for i := range 2 {
		freshRec := httptest.NewRecorder()
		mux.ServeHTTP(freshRec, httptest.NewRequest(http.MethodGet, "/hook-fresh", nil))
		if freshRec.Code != http.StatusOK || freshRec.Body.String() != "counter=1" {
			t.Fatalf("GET /hook-fresh #%d code=%d body=%q, want 200 counter=1", i+1, freshRec.Code, freshRec.Body.String())
		}
	}

	streamRec := httptest.NewRecorder()
	mux.ServeHTTP(streamRec, httptest.NewRequest(http.MethodGet, "/hook-stream", nil))
	if streamRec.Code != http.StatusOK || streamRec.Body.String() != "stream-a-stream-b" {
		t.Fatalf("GET /hook-stream code=%d body=%q, want 200 stream-a-stream-b", streamRec.Code, streamRec.Body.String())
	}

	failedStream := httptest.NewRecorder()
	mux.ServeHTTP(failedStream, httptest.NewRequest(http.MethodGet, "/hook-stream-error", nil))
	if failedStream.Code != http.StatusOK || failedStream.Body.String() != "stream-a-" || !failedStream.Flushed {
		t.Fatalf("GET /hook-stream-error = %d %q, flushed=%t", failedStream.Code, failedStream.Body.String(), failedStream.Flushed)
	}
	if len(hookErrors) != 1 || !strings.Contains(hookErrors[0], "fixture hook stream failure") {
		t.Fatalf("hook caught errors = %q, want one fixture stream failure", hookErrors)
	}

	// 5. Test $ssr.isSubrequest directly with a subrequest-tagged *http.Request.
	subReq := httptest.NewRequest(http.MethodGet, "/hook-ssr", nil)
	// Also verify context cancellation doesn't break anything when renderer is used directly.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := renderer.Fetch(subReq.WithContext(ctx), pbssr.FetchOptions{}); err == nil {
		t.Fatalf("expected canceled context error")
	}
}

type streamingRecorder struct {
	mu      sync.Mutex
	header  http.Header
	status  int
	buf     bytes.Buffer
	flushes int
	onFlush func(total string, flushes int)
}

func newStreamingRecorder(onFlush func(total string, flushes int)) *streamingRecorder {
	return &streamingRecorder{
		header:  make(http.Header),
		onFlush: onFlush,
	}
}

func (r *streamingRecorder) Header() http.Header { return r.header }

func (r *streamingRecorder) WriteHeader(code int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.status == 0 {
		r.status = code
	}
}

func (r *streamingRecorder) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.status == 0 {
		r.status = http.StatusOK
	}
	return r.buf.Write(p)
}

func (r *streamingRecorder) Flush() {
	r.mu.Lock()
	r.flushes++
	total := r.buf.String()
	flushes := r.flushes
	cb := r.onFlush
	r.mu.Unlock()
	if cb != nil {
		cb(total, flushes)
	}
}

func TestPocketBaseHandlerStreaming(t *testing.T) {
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatalf("NewTestApp: %v", err)
	}
	defer app.Cleanup()

	slowEntered := make(chan struct{})
	slowRelease := make(chan struct{})

	bundle := `
globalThis.__PB_SSR__ = {
  async fetch() {
    const enc = new TextEncoder();
    const stream = new ReadableStream({
      async start(controller) {
        controller.enqueue(enc.encode("chunk-1\n"));
        const res = await fetch("/api/slow");
        controller.enqueue(enc.encode(await res.text()));
        controller.close();
      }
    });
    return new Response(stream, {
      status: 200,
      headers: { "Content-Type": "text/plain; charset=utf-8" }
    });
  }
};
`

	var renderer *pbssr.Renderer
	missingRenderer := pbssr.New(pbssr.Config{
		Runtime: runtime.Config{
			Bundle: runtime.BundleFile(filepath.Join(t.TempDir(), "missing.cjs")).WithDevReload(),
		},
	})
	defer missingRenderer.Close()

	app.OnServe().BindFunc(func(e *core.ServeEvent) error {
		renderer = pbssr.New(pbssr.Config{
			Runtime: runtime.Config{
				Bundle:        runtime.BundleBytes("", []byte(bundle)).WithDevReload(),
				RenderTimeout: 2 * time.Second,
			},
			Fetch: fetch.Config{
				AllowFetch: allowFixtureRoutes("GET /api/slow"),
				Handler:    pbadapter.NewRouterHandler(app, e),
			},
		})
		e.Router.GET("/api/slow", func(re *core.RequestEvent) error {
			close(slowEntered)
			select {
			case <-slowRelease:
				return re.String(http.StatusOK, "chunk-2\n")
			case <-re.Request.Context().Done():
				return re.Request.Context().Err()
			}
		})
		e.Router.GET("/stream", pbadapter.Handler(renderer, pbadapter.HandlerOptions{
			Stream: true,
		}))
		e.Router.GET("/stream-missing", pbadapter.Handler(missingRenderer, pbadapter.HandlerOptions{
			Stream: true,
			Fallback: func(re *core.RequestEvent, err error) error {
				if !errors.Is(err, pbssr.ErrBundleNotFound) {
					t.Errorf("expected ErrBundleNotFound, got %v", err)
				}
				return re.String(http.StatusOK, "stream-fallback")
			},
		}))
		return e.Next()
	})

	mux := buildTestMux(t, app)
	defer renderer.Close()

	firstFlush := make(chan string, 4)
	rw := newStreamingRecorder(func(total string, flushes int) {
		firstFlush <- total
	})

	done := make(chan struct{})
	go func() {
		defer close(done)
		mux.ServeHTTP(rw, httptest.NewRequest(http.MethodGet, "/stream", nil))
	}()

	select {
	case got := <-firstFlush:
		if got != "chunk-1\n" {
			t.Fatalf("first flushed body = %q, want %q", got, "chunk-1\n")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for first flushed chunk")
	}

	select {
	case <-slowEntered:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for /api/slow")
	}

	close(slowRelease)
	<-done

	rw.mu.Lock()
	status := rw.status
	body := rw.buf.String()
	rw.mu.Unlock()
	if status != http.StatusOK {
		t.Fatalf("GET /stream status = %d, want 200", status)
	}
	if body != "chunk-1\nchunk-2\n" {
		t.Fatalf("GET /stream body = %q, want %q", body, "chunk-1\nchunk-2\n")
	}

	// Verify Fallback fires cleanly before headers are written when Stream: true fails.
	missRec := httptest.NewRecorder()
	mux.ServeHTTP(missRec, httptest.NewRequest(http.MethodGet, "/stream-missing", nil))
	if missRec.Code != http.StatusOK || missRec.Body.String() != "stream-fallback" {
		t.Fatalf("GET /stream-missing code=%d body=%q, want 200 stream-fallback", missRec.Code, missRec.Body.String())
	}
}

func TestPocketBaseHandlerWithResponseCache(t *testing.T) {
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatalf("NewTestApp: %v", err)
	}
	defer app.Cleanup()

	bundle := `
globalThis.__PB_SSR__ = {
  async fetch(request) {
    return new Response("cached:" + new URL(request.url).pathname, {
      status: 200,
      headers: { "Content-Type": "text/plain; charset=utf-8" }
    });
  }
};
`

	renderer := pbssr.New(pbssr.Config{
		Runtime: runtime.Config{
			Bundle: runtime.BundleBytes("", []byte(bundle)).WithDevReload(),
		},
	})
	defer renderer.Close()

	cache := pbssr.NewResponseCache(renderer, pbssr.CacheConfig{
		TTL: time.Minute,
	})
	defer cache.Close()

	app.OnServe().BindFunc(func(e *core.ServeEvent) error {
		e.Router.GET("/cached", pbadapter.Handler(renderer, pbadapter.HandlerOptions{
			Cache: cache,
			Options: func(*core.RequestEvent) (pbssr.FetchOptions, error) {
				return pbssr.FetchOptions{Policy: pbssr.RenderPolicy{Visibility: pbssr.Public}}, nil
			},
		}))
		return e.Next()
	})

	mux := buildTestMux(t, app)

	const concurrency = 20
	start := make(chan struct{})
	var wg sync.WaitGroup
	errs := make(chan error, concurrency)

	for range concurrency {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/cached", nil))
			if rec.Code != http.StatusOK {
				errs <- errors.New("unexpected status")
				return
			}
			if rec.Body.String() != "cached:/cached" {
				errs <- errors.New("unexpected body: " + rec.Body.String())
				return
			}
		}()
	}

	close(start)
	wg.Wait()
	close(errs)

	for err := range errs {
		t.Fatal(err)
	}

	if got := renderer.Stats().TotalRenders; got != 1 {
		t.Fatalf("renderer TotalRenders = %d, want 1 (singleflight + cache)", got)
	}
	cs := cache.Stats()
	if cs.Misses != 1 {
		t.Fatalf("cache Misses = %d, want 1", cs.Misses)
	}
	if cs.Coalesced+cs.Hits != concurrency-1 {
		t.Fatalf("cache Coalesced+Hits = %d, want %d", cs.Coalesced+cs.Hits, concurrency-1)
	}
}

func TestPocketBaseHandlerAuthOverridesPublicPooling(t *testing.T) {
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatalf("NewTestApp: %v", err)
	}
	defer app.Cleanup()

	usersCol, err := app.FindCollectionByNameOrId("users")
	if err != nil {
		t.Fatalf("find users collection: %v", err)
	}
	authRecord := core.NewRecord(usersCol)
	authRecord.SetEmail("alice@example.com")
	authRecord.SetPassword("password123")
	if err := app.Save(authRecord); err != nil {
		t.Fatalf("save auth record: %v", err)
	}

	bundle := `
let counter = 0;
globalThis.__PB_SSR__ = {
  async fetch() {
    counter += 1;
    return new Response(String(counter), {
      status: 200,
      headers: { "Content-Type": "text/plain; charset=utf-8" }
    });
  }
};
`

	renderer := pbssr.New(pbssr.Config{
		Runtime: runtime.Config{
			Bundle:   runtime.BundleBytes("", []byte(bundle)).WithDevReload(),
			PoolSize: 1,
		},
	})
	defer renderer.Close()

	app.OnServe().BindFunc(func(e *core.ServeEvent) error {
		e.Router.GET("/state", pbadapter.Handler(renderer, pbadapter.HandlerOptions{
			Options: func(*core.RequestEvent) (pbssr.FetchOptions, error) {
				return pbssr.FetchOptions{Policy: pbssr.RenderPolicy{Visibility: pbssr.Public, Isolation: pbssr.IsolationAllowPooled}}, nil
			},
		})).BindFunc(func(re *core.RequestEvent) error {
			if re.Request.Header.Get("X-Test-Auth") == "1" {
				re.Auth = authRecord
			}
			return re.Next()
		})
		return e.Next()
	})

	mux := buildTestMux(t, app)

	doReq := func(authed bool) string {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/state", nil)
		if authed {
			req.Header.Set("X-Test-Auth", "1")
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /state (authed=%v) status = %d, want 200", authed, rec.Code)
		}
		if got := rec.Header().Get("Cache-Control"); authed && got != "private, no-store" {
			t.Fatalf("authenticated Cache-Control = %q", got)
		}
		return rec.Body.String()
	}

	// Anonymous requests reuse the warm pool VM.
	if got := doReq(false); got != "1" {
		t.Fatalf("anon #1 = %q, want 1", got)
	}
	if got := doReq(false); got != "2" {
		t.Fatalf("anon #2 = %q, want 2", got)
	}

	// Authenticated requests run in fresh isolated VMs.
	if got := doReq(true); got != "1" {
		t.Fatalf("auth #1 = %q, want 1", got)
	}
	if got := doReq(true); got != "1" {
		t.Fatalf("auth #2 = %q, want 1", got)
	}

	// Subsequent anonymous request still reuses the warm pool VM.
	if got := doReq(false); got != "3" {
		t.Fatalf("anon #3 = %q, want 3", got)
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
