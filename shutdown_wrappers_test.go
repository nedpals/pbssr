package pbssr

import (
	"context"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"testing/synctest"
	"time"

	"github.com/nedpals/playground/pbssr/fetch"
	"github.com/nedpals/playground/pbssr/runtime"
)

func TestRendererShutdownDeadlineConcurrentRepeated(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		entered := make(chan struct{})
		release := make(chan struct{})
		r := New(Config{Runtime: runtime.Config{
			Bundle: runtime.BundleBytes("shutdown.cjs", []byte(`globalThis.__PB_SSR__ = { fetch() { return new Response("ok"); } };`)),
		}})
		runDone := make(chan error, 1)
		go func() {
			runDone <- r.Runtime().Run(t.Context(), runtime.RunOptions{}, func(ctx context.Context, _ *runtime.VM) error {
				close(entered)
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-release:
					return nil
				}
			})
		}()
		<-entered

		expired, cancel := context.WithCancel(t.Context())
		cancel()
		if err := r.Shutdown(expired); !errors.Is(err, context.Canceled) {
			t.Fatalf("Shutdown(expired) = %v, want context.Canceled", err)
		}
		if err := <-runDone; !errors.Is(err, context.Canceled) {
			t.Fatalf("Run = %v, want context.Canceled", err)
		}

		var wg sync.WaitGroup
		errs := make(chan error, 4)
		for range 4 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				errs <- r.Shutdown(t.Context())
			}()
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			if err != nil {
				t.Fatalf("repeated Shutdown: %v", err)
			}
		}
		if err := r.Shutdown(t.Context()); err != nil {
			t.Fatalf("final Shutdown: %v", err)
		}
	})
}

func TestRendererCloseThenConcurrentShutdownWaitsAsyncWorker(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		entered := make(chan struct{})
		release := make(chan struct{})
		r := New(Config{Runtime: runtime.Config{
			Bundle:          runtime.BundleBytes("worker.cjs", []byte(`globalThis.__PB_SSR__ = { fetch() { return new Response("ok"); } };`)),
			MaxAsyncWorkers: 1,
		}})
		runDone := make(chan error, 1)
		go func() {
			runDone <- r.Runtime().Run(t.Context(), runtime.RunOptions{}, func(_ context.Context, v *runtime.VM) error {
				_, err := v.DispatchAsync(func(workerCtx context.Context) func() {
					close(entered)
					<-workerCtx.Done()
					<-release
					return nil
				})
				return err
			})
		}()
		if err := <-runDone; err != nil {
			t.Fatalf("Run: %v", err)
		}
		<-entered

		if err := r.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}
		errs := make(chan error, 3)
		for range 3 {
			go func() { errs <- r.Shutdown(t.Context()) }()
		}
		synctest.Wait()
		if len(errs) != 0 {
			t.Fatal("Shutdown returned before async worker exited")
		}
		close(release)
		for range 3 {
			if err := <-errs; err != nil {
				t.Fatalf("Shutdown: %v", err)
			}
		}
	})
}

func TestSiteShutdownDrainsCacheBackgroundRefreshAndOwnsDiskRoot(t *testing.T) {
	dir := t.TempDir()
	for _, sub := range []string{"client", "server/ssr"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	bundle := `globalThis.__PB_SSR__ = {
		async fetch() {
			const res = await fetch("/api/work");
			return new Response("ok:" + res.status, { status: 200 });
		}
	};`
	if err := os.WriteFile(filepath.Join(dir, "client", "index.html"), []byte("<html><!--ssr--></html>"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "server", "ssr", "entry-server.cjs"), []byte(bundle), 0o600); err != nil {
		t.Fatal(err)
	}
	manifest := `{"version":2,"kind":"ssr","clientDir":"client","entry":"server/ssr/entry-server.cjs","global":"__PB_SSR__","template":"client/index.html"}`
	if err := os.WriteFile(filepath.Join(dir, SSRManifestPath), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}

	var calls atomic.Int32
	refreshStarted := make(chan struct{})
	refreshCanceled := make(chan struct{})
	var refreshOnce sync.Once
	handler := http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if calls.Add(1) == 1 {
			_, _ = w.Write([]byte("first"))
			return
		}
		refreshOnce.Do(func() { close(refreshStarted) })
		<-req.Context().Done()
		close(refreshCanceled)
		w.WriteHeader(http.StatusInternalServerError)
	})
	var clock atomic.Int64
	clock.Store(time.Unix(1000, 0).Unix())
	site, err := NewSite(SiteConfig{
		PublicDir: dir,
		Handler:   handler,
		Cache: &CacheConfig{
			TTL:                  time.Second,
			StaleWhileRevalidate: time.Minute,
			Now:                  func() time.Time { return time.Unix(clock.Load(), 0) },
		},
		Options: func(*http.Request) (FetchOptions, error) {
			return FetchOptions{
				Policy:          RenderPolicy{Visibility: Public},
				ContextIsPublic: true,
				CachePartition:  "shutdown-cache",
			}, nil
		},
		Renderer: Config{Fetch: fetch.Config{
			AllowFetch: func(req *http.Request) bool {
				return req.Method == http.MethodGet && req.URL.Path == "/api/work"
			},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}

	doGet := func() {
		w := httptest.NewRecorder()
		site.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "https://app.example/", nil))
		if w.Code != http.StatusOK || w.Body.String() != "ok:200" {
			t.Fatalf("GET / = %d %q", w.Code, w.Body.String())
		}
	}
	doGet() // cache miss stored
	clock.Store(time.Unix(1010, 0).Unix())
	doGet() // stale served; starts blocked SWR refresh
	<-refreshStarted

	if err := site.Shutdown(t.Context()); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	select {
	case <-refreshCanceled:
	default:
		t.Fatal("Shutdown did not cancel cache background refresh")
	}
	if stats := site.Cache().Stats(); stats.Entries != 0 || stats.Bytes != 0 {
		t.Fatalf("cache not purged after Shutdown: %+v", stats)
	}
	// Only the Site-owned disk root is closed.
	if _, err := site.staticRoot.Stat("."); !errors.Is(err, fs.ErrClosed) {
		t.Fatalf("owned disk static root not closed: %v", err)
	}
	if _, err := site.Fetch(httptest.NewRequest(http.MethodGet, "https://app.example/", nil), FetchOptions{}); !errors.Is(err, ErrClosed) {
		t.Fatalf("Fetch after Shutdown = %v, want ErrClosed", err)
	}
	if err := site.Validate(t.Context()); !errors.Is(err, ErrClosed) {
		t.Fatalf("Validate after Shutdown = %v, want ErrClosed", err)
	}

	// Concurrent/repeated Close and Shutdown remain idempotent.
	var wg sync.WaitGroup
	errs := make(chan error, 4)
	for i := range 4 {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if i%2 == 0 {
				errs <- site.Close()
			} else {
				errs <- site.Shutdown(t.Context())
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("repeated close/shutdown: %v", err)
		}
	}
}

type closeSpyFS struct {
	fs.FS
	closed atomic.Bool
}

func (f *closeSpyFS) Close() error {
	f.closed.Store(true)
	return nil
}

func TestSiteShutdownNeverClosesBorrowedPublicFS(t *testing.T) {
	spy := &closeSpyFS{FS: fstest.MapFS{
		"index.html":              {Data: []byte("<html>SHELL</html>")},
		"server/ssr/entry-server.cjs": {Data: []byte(`globalThis.__PB_SSR__ = { fetch() { return new Response("ok"); } };`)},
	}}
	site, err := NewSite(SiteConfig{PublicFS: spy})
	if err != nil {
		t.Fatal(err)
	}
	if err := site.Shutdown(t.Context()); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	if spy.closed.Load() {
		t.Fatal("Site.Shutdown closed host-borrowed PublicFS")
	}
}

func TestSiteShutdownDeadlineAndActiveRenderDrain(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	site, err := NewSite(SiteConfig{
		PublicFS: fstest.MapFS{
			"index.html":              {Data: []byte("<html>SHELL</html>")},
			"server/ssr/entry-server.cjs": {Data: []byte(`globalThis.__PB_SSR__ = { fetch() { block(); return new Response("ok"); } };`)},
		},
		Renderer: Config{Runtime: runtime.Config{
			Modules: []runtime.Module{runtime.ModuleFunc(func(v *runtime.VM) error {
				return v.Goja().Set("block", func() {
					close(started)
					<-release
				})
			})},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	renderDone := make(chan struct{})
	go func() {
		defer close(renderDone)
		w := httptest.NewRecorder()
		site.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "https://app.example/", nil))
	}()
	<-started

	expired, cancel := context.WithCancel(context.Background())
	cancel()
	if err := site.Shutdown(expired); !errors.Is(err, context.Canceled) {
		t.Fatalf("Shutdown(expired) = %v, want context.Canceled", err)
	}
	close(release)
	<-renderDone
	if err := site.Shutdown(t.Context()); err != nil {
		t.Fatalf("repeated Shutdown = %v", err)
	}
}

func TestSiteShutdownDrainsDevGenerationRenderers(t *testing.T) {
	root := setupSiteGenerations(t)
	started := make(chan struct{})
	release := make(chan struct{})
	var disposed atomic.Int32
	closedEvents := make(chan struct{}, 4)
	genDir := filepath.Join(root, "server", "ssr", ".pbssr-generations", "gen-1")
	if err := os.WriteFile(filepath.Join(genDir, "entry-server.cjs"), []byte(`globalThis.__PB_SSR__ = { fetch() { block(); return new Response("ok"); } };`), 0o600); err != nil {
		t.Fatal(err)
	}
	site, err := NewSite(SiteConfig{
		PublicDir: root,
		Dev:       true,
		Observer: func(_ context.Context, ev DecisionEvent) {
			if ev.Event == EventLifecycle && ev.Outcome == "closed" {
				select {
				case closedEvents <- struct{}{}:
				default:
				}
			}
		},
		Renderer: Config{Runtime: runtime.Config{
			Modules: []runtime.Module{runtime.ModuleFunc(func(v *runtime.VM) error {
				v.OnDispose(func() { disposed.Add(1) })
				return v.Goja().Set("block", func() {
					close(started)
					<-release
				})
			})},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	renderDone := make(chan struct{})
	go func() {
		defer close(renderDone)
		w := httptest.NewRecorder()
		site.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "https://app.example/", nil))
	}()
	<-started

	done := make(chan error, 1)
	go func() { done <- site.Shutdown(context.Background()) }()
	<-closedEvents // base renderer
	<-closedEvents // dev generation renderer
	select {
	case err := <-done:
		t.Fatalf("Shutdown returned before dev generation render drained: %v", err)
	default:
	}
	close(release)
	<-renderDone
	if err := <-done; err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	if disposed.Load() == 0 {
		t.Fatal("dev generation VM was not disposed")
	}
}
