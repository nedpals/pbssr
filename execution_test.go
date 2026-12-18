package pbssr

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/nedpals/playground/pbssr/runtime"
)

const counterJS = `let n=0; globalThis.__PB_SSR__={fetch(){return new Response(String(++n))}}`

func TestExecutionValidation(t *testing.T) {
	for _, cfg := range []Config{
		{Execution: Fresh(), Runtime: runtime.Config{Execution: runtime.Fresh()}},
		{Execution: AutoConfig{Private: Auto()}}, {Execution: AutoConfig{Public: &AutoConfig{}}},
		{Execution: (*AutoConfig)(nil)}, {Execution: (*PoolConfig)(nil)},
		{Execution: AutoConfig{Public: (*PoolConfig)(nil)}},
		{Execution: AutoConfig{Private: PoolConfig{Warmup: -1}}},
		{Execution: AutoConfig{Public: PoolConfig{MaxRunsPerVM: -2}}},
		{Execution: PoolConfig{MaxIdle: -1}}, {Execution: PoolConfig{MaxIdleTime: -2}},
		{Runtime: runtime.Config{Execution: (*runtime.PoolConfig)(nil)}},
	} {
		if err := cfg.ValidateConfig(); !errors.Is(err, ErrInvalidConfig) {
			t.Errorf("%+v returned %v", cfg, err)
		}
	}
}

func TestExplicitPoolingWithCredentials(t *testing.T) {
	for _, cfg := range []Config{{Execution: Pooled()}, {Execution: &PoolConfig{MaxIdle: 1}}, {Runtime: runtime.Config{Execution: runtime.Pooled()}}} {
		cfg.Runtime.Bundle = runtime.BundleBytes("counter", []byte(counterJS))
		r := New(cfg)
		defer r.Close()
		cache := NewResponseCache(r, CacheConfig{})
		defer cache.Close()
		for i, h := range []string{"Cookie", "Authorization", "Proxy-Authorization", "Cookie2"} {
			req := httptest.NewRequest("GET", "/", nil)
			req.Header.Set(h, "opaque")
			res, st, err := cache.FetchWithStatus(req, FetchOptions{})
			if err != nil || st != CacheBypass || readBodyString(t, res) != fmt.Sprint(i+1) {
				t.Fatalf("header %s: %v %v %+v", h, st, err, r.Stats())
			}
		}
		if r.Stats().VMCreations != 1 || cache.Stats().Entries != 0 {
			t.Fatalf("%+v %+v", r.Stats(), cache.Stats())
		}
	}
}

func TestAutoClassification(t *testing.T) {
	r := New(Config{Execution: Auto(), Runtime: runtime.Config{Bundle: runtime.BundleBytes("counter", []byte(counterJS))}})
	defer r.Close()
	for _, change := range []func(*http.Request, *FetchOptions){
		func(req *http.Request, _ *FetchOptions) { req.Method = "POST" },
		func(req *http.Request, _ *FetchOptions) {
			req.TLS = &tls.ConnectionState{PeerCertificates: []*x509.Certificate{{}}}
		},
		func(req *http.Request, _ *FetchOptions) {
			req.URL = httptest.NewRequest("GET", "https://alice@example.test/", nil).URL
		},
		func(req *http.Request, _ *FetchOptions) { req.Header["cookie2"] = []string{""} },
		func(req *http.Request, _ *FetchOptions) { req.Header.Set("Proxy-Authorization", "value") },
		func(_ *http.Request, o *FetchOptions) { o.RequestHeaders = http.Header{"Authorization": {"token"}} },
		func(_ *http.Request, o *FetchOptions) { o.SubrequestHeaders = http.Header{"Cookie": {"id=1"}} },
	} {
		req := httptest.NewRequest("GET", "/", nil)
		var o FetchOptions
		change(req, &o)
		for range 2 {
			res, err := r.Fetch(req, o)
			if err != nil || readBodyString(t, res) != "1" || r.Stats().IdleVMs != 0 {
				t.Fatalf("%v %+v", err, r.Stats())
			}
		}
	}
	for _, method := range []string{"GET", "HEAD", "GET"} {
		res, err := r.Fetch(httptest.NewRequest(method, "/", nil), FetchOptions{})
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
	}
	if st := r.Stats(); st.IdleVMs != 1 || st.VMCreations != 15 {
		t.Fatal(st)
	}
}

func TestDualPoolsWarmupAndSiteCache(t *testing.T) {
	files := fstest.MapFS{"index.html": {Data: []byte("template")}, "server/ssr/entry-server.cjs": {Data: []byte(counterJS)}}
	private := &PoolConfig{MaxIdle: 1, Warmup: 4}
	cfg := SiteConfig{PublicFS: files, Cache: &CacheConfig{}, Renderer: Config{Execution: AutoConfig{Private: private, Public: PoolConfig{MaxIdle: 1, Warmup: 1}, Classify: func(req *http.Request, _ FetchOptions) bool { return !strings.HasPrefix(req.URL.Path, "/join/") }}}}
	site, err := NewSite(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer site.Close()
	private.MaxIdle = 99
	r := site.Renderer()
	if s := r.EffectiveConfig().Runtime.Execution; s.Mode != "auto" || s.Private.MaxIdle != 1 || s.Private.Warmup != 4 || s.Public.Warmup != 1 || !s.CustomClassifier {
		t.Fatal(s)
	}
	if st := r.Stats(); st.IdleVMs != 2 || st.BundleReloads != 1 || st.VMCreations != 2 {
		t.Fatal(st)
	}
	for _, step := range []struct {
		path, want string
		cached     bool
	}{
		{"/join/token", "1", false}, {"/events", "1", false}, {"/join/token", "2", false}, {"/events", "2", false},
		{"/r/1", "3", true}, {"/r/1", "3", true}, {"/r/1", "4", false},
	} {
		req := httptest.NewRequest("GET", step.path, nil)
		w := httptest.NewRecorder()
		if step.cached {
			if err := site.ServeCachedPage(w, req, FetchOptions{}); err != nil {
				t.Fatal(err)
			}
		} else {
			site.ServeHTTP(w, req)
		}
		if got := w.Body.String(); got != step.want || w.Header().Get("Cache-Control") != privateCacheControl {
			t.Fatalf("%+v: %s %v", step, got, w.Header())
		}
	}
	if st := site.Cache().Stats(); st.Bypasses != 5 || st.Hits != 1 || st.Misses != 1 {
		t.Fatal(st)
	}
	if st := r.Stats(); st.VMCreations != 2 || st.TotalRenders != 6 {
		t.Fatal(st)
	}
}

func TestDualPoolReloadAndShutdown(t *testing.T) {
	file := filepath.Join(t.TempDir(), "entry.js")
	write := func(v string) {
		t.Helper()
		if err := os.WriteFile(file, []byte(strings.Replace(counterJS, "String(++n)", fmt.Sprintf("%q+String(++n)", v), 1)), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("a")
	r := New(Config{Execution: AutoConfig{Private: Pooled(), Public: Pooled()}, Runtime: runtime.Config{Bundle: runtime.BundleFile(file).WithDevReload(), MaxConcurrent: 2, MaxAsyncWorkers: 1}})
	defer r.Close()
	if err := r.Warmup(t.Context(), 1); err != nil {
		t.Fatal(err)
	}
	entered, release := make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- r.Runtime().Run(t.Context(), runtime.RunOptions{}, func(context.Context, *runtime.VM) error { close(entered); <-release; return nil })
	}()
	<-entered
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}()
	write("b")
	for _, cookie := range []bool{false, true} {
		req := httptest.NewRequest("GET", "/", nil)
		if cookie {
			req.Header.Set("Cookie", "x")
		}
		res, err := r.Fetch(req, FetchOptions{})
		if err != nil || readBodyString(t, res) != "b1" {
			t.Fatalf("cookie=%v %v", cookie, err)
		}
	}
	if st := r.Stats(); st.BundleReloads != 2 || st.IdleVMs != 2 || st.ActiveRenders != 1 {
		t.Fatal(st)
	}
	var wg sync.WaitGroup
	for i := range 16 {
		wg.Go(func() {
			req := httptest.NewRequest("GET", "/", nil)
			if i%2 == 0 {
				req.Header.Set("Authorization", "x")
			}
			res, err := r.Fetch(req, FetchOptions{})
			if err == nil {
				res.Body.Close()
			} else if !errors.Is(err, ErrBusy) && !errors.Is(err, ErrClosed) {
				t.Error(err)
			}
		})
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	close(release)
	wg.Wait()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if err := r.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	if st := r.Stats(); st.IdleVMs != 0 || st.ActiveRenders != 0 {
		t.Fatal(st)
	}
}

func TestDualPoolSharedBudgets(t *testing.T) {
	for _, tc := range []struct {
		name  string
		slots int
		want  error
	}{
		{"concurrent runs", 1, ErrBusy}, {"async workers", 2, runtime.ErrAsyncWorkerLimit},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// The first request holds both its run slot and its worker. A separate
			// runtime per branch would let the second request take both.
			started, release := make(chan struct{}), make(chan struct{})
			var first sync.Once
			mod := runtime.ModuleFunc(func(v *runtime.VM) error {
				v.OnRunStart(func(ctx context.Context) error {
					_, err := v.DispatchAsync(func(ctx context.Context) func() { <-ctx.Done(); return nil })
					if err != nil {
						return err
					}
					first.Do(func() {
						close(started)
						select {
						case <-release:
						case <-ctx.Done():
						}
					})
					return nil
				})
				return nil
			})
			r := New(Config{Execution: AutoConfig{Private: Pooled(), Public: Pooled()}, Runtime: runtime.Config{Bundle: runtime.BundleBytes("counter", []byte(counterJS)), Modules: []runtime.Module{mod}, MaxConcurrent: tc.slots, MaxAsyncWorkers: 1}})
			defer r.Close()
			done := make(chan error, 1)
			go func() {
				req := httptest.NewRequest("GET", "/", nil)
				req.Header.Set("Cookie", "id=x")
				res, err := r.Fetch(req, FetchOptions{})
				if res != nil {
					res.Body.Close()
				}
				done <- err
			}()
			select {
			case <-started:
			case err := <-done:
				t.Fatalf("first request ended early: %v", err)
			}
			res, err := r.Fetch(httptest.NewRequest("GET", "/", nil), FetchOptions{})
			if res != nil {
				res.Body.Close()
			}
			close(release)
			if !errors.Is(err, tc.want) {
				t.Errorf("second request = %v, want %v", err, tc.want)
			}
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			if err := r.Shutdown(t.Context()); err != nil {
				t.Fatal(err)
			}
		})
	}
}
