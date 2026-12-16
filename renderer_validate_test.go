package pbssr

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/dop251/goja"
	"github.com/nedpals/playground/pbssr/runtime"
)

func TestRendererValidateEntries(t *testing.T) {
	for _, shape := range []string{"handle", "{default: handle}", "{fetch: handle}", "{default: {fetch: handle}}", "{default: {}, fetch: handle}"} {
		t.Run(shape, func(t *testing.T) {
			src := `function handle(req) {
				if (new URL(req.url).pathname !== "/actual") throw Error("unexpected request");
				return new Response("ok");
			}
			var App = ` + shape
			files := fstest.MapFS{"entry": {Data: []byte(src)}}
			inits, disposals := 0, 0
			r := New(Config{
				Runtime: runtime.Config{
					Bundle:     runtime.BundleFS(files, "entry"),
					GlobalName: "App",
					Modules: []runtime.Module{runtime.ModuleFunc(func(v *runtime.VM) error {
						inits++
						v.OnDispose(func() { disposals++ })
						return nil
					})},
				},
			})
			defer r.Close()
			if inits != 0 || r.Runtime().Revision() != 0 {
				t.Fatal("eager initialization")
			}
			if err := r.Validate(t.Context()); err != nil {
				t.Fatal(err)
			}
			if st := r.Stats(); inits != 1 || disposals != 1 || st.TotalRenders != 0 || st.IdleVMs != 0 || st.BundleReloads != 1 {
				t.Fatalf("init=%d dispose=%d stats=%+v", inits, disposals, st)
			}
			delete(files, "entry")
			res, err := r.Fetch(httptest.NewRequest("GET", "/actual", nil), FetchOptions{})
			if err != nil {
				t.Fatal(err)
			}
			res.Body.Close()
		})
	}
}

func TestRendererValidateFailures(t *testing.T) {
	for _, tc := range []struct{ src, want string }{
		{"var x =", "compile"},
		{"throw Error('broken')", "broken"},
		{"var other = {}", "__PB_SSR__"},
		{"var __PB_SSR__ = {}", "fetch"},
		{"var __PB_SSR__ = { default: {fetch: 42} }", "fetch"},
	} {
		r := New(Config{
			Runtime: runtime.Config{
				Bundle: runtime.BundleBytes("", []byte(tc.src)).WithDevReload(),
			},
		})
		if err := r.Validate(t.Context()); err == nil || !strings.Contains(err.Error(), tc.want) || r.Runtime().Revision() != 0 {
			t.Errorf("Validate(%s) = %v, stats=%+v", tc.src, err, r.Stats())
		}
		r.Close()
	}

	failure := errors.New("setup failed")
	r := New(Config{
		Runtime: runtime.Config{
			Bundle:   runtime.BundleBytes("", []byte("var __PB_SSR__ = () => {}")).WithDevReload(),
			OnInitVM: func(*goja.Runtime) error { return failure },
		},
	})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := r.Validate(ctx); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err := r.Validate(t.Context()); !errors.Is(err, failure) || r.Runtime().Revision() != 0 {
		t.Fatalf("setup: %v, stats=%+v", err, r.Stats())
	}
	r.Close()
	if err := r.Validate(t.Context()); !errors.Is(err, ErrClosed) {
		t.Fatal(err)
	}
}

func TestRendererRejectsInvalidPublication(t *testing.T) {
	for _, op := range []string{"fetch", "serveFetch", "warmup", "revision", "run", "call", "validateEntry"} {
		t.Run(op, func(t *testing.T) {
			const good = `var App = {default: {fetch(){return new Response("one")}}}`
			files := fstest.MapFS{"entry": {Data: []byte(good)}}
			var starts, disposed atomic.Int32
			var r *Renderer
			r = New(Config{Runtime: runtime.Config{
				Bundle: runtime.BundleFS(files, "entry").WithDevReload(), GlobalName: "App",
				Modules: []runtime.Module{runtime.ModuleFunc(func(v *runtime.VM) error {
					v.OnRunStart(func(context.Context) error { starts.Add(1); return nil })
					v.OnDispose(func() {
						_ = r.Stats()
						disposed.Add(1)
					})
					return nil
				})},
			}})
			defer r.Close()
			ctx := t.Context()
			if err := r.Warmup(ctx, 1); err != nil {
				t.Fatal(err)
			}
			files["entry"].Data = []byte(`var App = {default: {fetch: 1}, other(){}}`)
			var err error
			switch op {
			case "fetch":
				_, _, err = fetchText(r, "/", FetchOptions{})
			case "serveFetch":
				rec := httptest.NewRecorder()
				err = r.ServeFetch(rec, httptest.NewRequest("GET", "/", nil), FetchOptions{})
				if rec.Flushed || rec.Body.Len() != 0 {
					t.Fatalf("ServeFetch wrote output on rejected entry: flushed=%v body=%q", rec.Flushed, rec.Body.String())
				}
			case "warmup":
				err = r.Warmup(ctx, 1)
			case "revision":
				var rev int64
				rev, err = r.Runtime().CheckedRevision(ctx)
				if rev != 0 {
					t.Errorf("rejected revision = %d", rev)
				}
			case "run":
				err = r.Runtime().Run(ctx, runtime.RunOptions{}, func(context.Context, *runtime.VM) error {
					t.Fatal("ran rejected entry")
					return nil
				})
			case "call":
				_, err = r.Runtime().Call(ctx, "other")
			case "validateEntry":
				err = r.Runtime().ValidateEntry(ctx, []string{"other"})
			}
			if st := r.Stats(); err == nil || !strings.Contains(err.Error(), "fetch") || starts.Load() != 0 || disposed.Load() != 1 || st.BundleReloads != 1 || st.IdleVMs != 1 || st.VMCreations != 2 {
				t.Fatalf("rejection: err=%v starts=%d disposed=%d stats=%+v", err, starts.Load(), disposed.Load(), st)
			}
			files["entry"].Data = []byte(good)
			_, body, err := fetchText(r, "/", FetchOptions{Policy: RenderPolicy{Visibility: Public, Isolation: IsolationAllowPooled}})
			if err != nil || body != "one" || r.Stats().VMCreations != 2 {
				t.Fatalf("standby: %q %v %+v", body, err, r.Stats())
			}
			files["entry"].Data = []byte(`var App = () => new Response("two")`)
			_, body, err = fetchText(r, "/", FetchOptions{})
			if err != nil || body != "two" || r.Runtime().Revision() != 2 || r.Stats().VMCreations != 3 {
				t.Fatalf("replacement: %q %v %+v", body, err, r.Stats())
			}
		})
	}

	t.Run("cold start and throwing getter", func(t *testing.T) {
		for _, src := range []string{
			`var __PB_SSR__ = {}`,
			`var __PB_SSR__ = { get fetch() { throw Error("bad getter") } }`,
		} {
			var starts, disposed atomic.Int32
			r := New(Config{Runtime: runtime.Config{
				Bundle: runtime.BundleBytes("entry.cjs", []byte(src)),
				Modules: []runtime.Module{runtime.ModuleFunc(func(v *runtime.VM) error {
					v.OnRunStart(func(context.Context) error { starts.Add(1); return nil })
					v.OnDispose(func() { disposed.Add(1) })
					return nil
				})},
			}})
			_, _, err := fetchText(r, "/", FetchOptions{})
			if err == nil || r.Runtime().Revision() != 0 || starts.Load() != 0 || disposed.Load() != 1 || r.Stats().VMCreations != 1 {
				t.Fatalf("cold(%s): err=%v starts=%d disposed=%d stats=%+v", src, err, starts.Load(), disposed.Load(), r.Stats())
			}
			r.Close()
		}
	})
}

func TestRendererImplicitPublicationShapes(t *testing.T) {
	for _, shape := range []string{"handle", "{default: handle}", "{fetch: handle}", "{default: {fetch: handle}}", "{default: {fetch: 1}, fetch: handle}"} {
		for _, op := range []string{"fetch", "warmup", "revision"} {
			t.Run(shape+"/"+op, func(t *testing.T) {
				src := `function handle(req) {
					if (new URL(req.url).pathname !== "/actual") throw Error("unexpected request");
					return new Response("ok");
				}
				var App = ` + shape
				r := New(Config{Runtime: runtime.Config{
					Bundle:     runtime.BundleBytes("entry.cjs", []byte(src)),
					GlobalName: "App",
				}})
				defer r.Close()
				ctx := t.Context()
				switch op {
				case "fetch":
					_, body, err := fetchText(r, "/actual", FetchOptions{})
					if err != nil || body != "ok" {
						t.Fatalf("fetch: %q %v", body, err)
					}
				case "warmup":
					if err := r.Warmup(ctx, 1); err != nil {
						t.Fatalf("warmup: %v", err)
					}
					if st := r.Stats(); st.IdleVMs != 1 || st.TotalRenders != 0 {
						t.Fatalf("warmup stats: %+v", st)
					}
				case "revision":
					rev, err := r.Runtime().CheckedRevision(ctx)
					if err != nil || rev != 1 || r.Stats().TotalRenders != 0 {
						t.Fatalf("revision: %d %v %+v", rev, err, r.Stats())
					}
				}
				if st := r.Stats(); st.VMCreations != 1 || st.BundleReloads != 1 {
					t.Fatalf("expected single VM publication: %+v", st)
				}
			})
		}
	}
}

func TestSiteRejectsInvalidPublication(t *testing.T) {
	t.Run("NewSite warmup rejects invalid entry", func(t *testing.T) {
		files := fstest.MapFS{
			"index.html":              {Data: []byte("<html></html>")},
			"server/entry-server.cjs": {Data: []byte(`var __PB_SSR__ = { fetch: false }`)},
		}
		site, err := NewSite(SiteConfig{PublicFS: files, Warmup: 1})
		if err == nil || !strings.Contains(err.Error(), "fetch") || site != nil {
			t.Fatalf("NewSite warmup: site=%v err=%v", site, err)
		}
	})

	t.Run("dev Site reload preserves standby revision", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.MkdirAll(filepath.Join(dir, "client"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "client", "index.html"), []byte("<html></html>"), 0o600); err != nil {
			t.Fatal(err)
		}
		bundlePath := filepath.Join(dir, "server", "entry-server.cjs")
		if err := os.MkdirAll(filepath.Dir(bundlePath), 0o755); err != nil {
			t.Fatal(err)
		}
		manifest := `{"version":2,"kind":"ssr","clientDir":"client","entry":"server/entry-server.cjs","global":"__PB_SSR__","template":"client/index.html"}`
		if err := os.WriteFile(filepath.Join(dir, BuildManifestPath), []byte(manifest), 0o600); err != nil {
			t.Fatal(err)
		}
		const good = `var __PB_SSR__ = { fetch() { return new Response("<h1>v1</h1>", { headers: { "content-type": "text/html" } }); } }`
		if err := os.WriteFile(bundlePath, []byte(good), 0o600); err != nil {
			t.Fatal(err)
		}
		var starts atomic.Int32
		site, err := NewSite(SiteConfig{
			PublicDir: dir,
			Dev:       true,
			Renderer: Config{Runtime: runtime.Config{
				Modules: []runtime.Module{runtime.ModuleFunc(func(v *runtime.VM) error {
					v.OnRunStart(func(context.Context) error { starts.Add(1); return nil })
					return nil
				})},
			}},
		})
		if err != nil {
			t.Fatal(err)
		}
		defer site.Close()

		rec := httptest.NewRecorder()
		if err := site.ServePage(rec, httptest.NewRequest("GET", "/", nil), FetchOptions{}); err != nil || rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "v1") {
			t.Fatalf("v1: code=%d body=%q err=%v", rec.Code, rec.Body.String(), err)
		}
		if err := os.WriteFile(bundlePath, []byte(`var __PB_SSR__ = { fetch: 123 }`), 0o600); err != nil {
			t.Fatal(err)
		}
		rec = httptest.NewRecorder()
		err = site.ServePage(rec, httptest.NewRequest("GET", "/", nil), FetchOptions{})
		if err == nil || !strings.Contains(err.Error(), "fetch") || site.Renderer().Runtime().Revision() != 1 || starts.Load() != 1 {
			t.Fatalf("invalid reload: err=%v rev=%d starts=%d", err, site.Renderer().Runtime().Revision(), starts.Load())
		}
		if err := os.WriteFile(bundlePath, []byte(strings.Replace(good, "v1", "v2", 1)), 0o600); err != nil {
			t.Fatal(err)
		}
		rec = httptest.NewRecorder()
		if err := site.ServePage(rec, httptest.NewRequest("GET", "/", nil), FetchOptions{}); err != nil || !strings.Contains(rec.Body.String(), "v2") || site.Renderer().Runtime().Revision() != 2 {
			t.Fatalf("v2: code=%d body=%q err=%v rev=%d", rec.Code, rec.Body.String(), err, site.Renderer().Runtime().Revision())
		}
	})

	t.Run("cached Site preserves cache entry on rejected reload", func(t *testing.T) {
		const good = `var __PB_SSR__ = { fetch() { return new Response("<h1>cached</h1>", { headers: { "content-type": "text/html" } }); } }`
		files := fstest.MapFS{
			"index.html":              {Data: []byte("<html></html>")},
			"server/entry-server.cjs": {Data: []byte(good)},
		}
		site, err := NewSite(SiteConfig{
			PublicFS: files,
			Cache:    &CacheConfig{TTL: time.Hour},
			Renderer: Config{Runtime: runtime.Config{
				Bundle: runtime.BundleFS(files, "server/entry-server.cjs").WithDevReload(),
			}},
		})
		if err != nil {
			t.Fatal(err)
		}
		defer site.Close()

		res, err := site.Fetch(httptest.NewRequest("GET", "/", nil), FetchOptions{Policy: RenderPolicy{Visibility: Public}})
		if err != nil || readBodyString(t, res) != "<h1>cached</h1>" {
			t.Fatalf("initial fetch: %v", err)
		}
		before := site.Renderer().Stats()
		files["server/entry-server.cjs"].Data = []byte(`var __PB_SSR__ = {}`)
		res, err = site.Fetch(httptest.NewRequest("GET", "/", nil), FetchOptions{Policy: RenderPolicy{Visibility: Public}})
		if err == nil || !strings.Contains(err.Error(), "fetch") || res != nil || site.Renderer().Runtime().Revision() != 1 || site.Cache().Stats().Entries != 1 {
			t.Fatalf("rejected reload: err=%v rev=%d cache=%+v", err, site.Renderer().Runtime().Revision(), site.Cache().Stats())
		}
		files["server/entry-server.cjs"].Data = []byte(good)
		res, err = site.Fetch(httptest.NewRequest("GET", "/", nil), FetchOptions{Policy: RenderPolicy{Visibility: Public}})
		if err != nil || readBodyString(t, res) != "<h1>cached</h1>" || site.Renderer().Stats().TotalRenders != before.TotalRenders {
			t.Fatalf("restored hit: err=%v before=%+v after=%+v", err, before, site.Renderer().Stats())
		}
	})
}
