package pbssrtest_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nedpals/playground/pbssr"
	"github.com/nedpals/playground/pbssr/pbssrtest"
	"github.com/nedpals/playground/pbssr/runtime"
)

// fakeTB wraps a real testing.TB to intercept Cleanup and failure calls so
// helper failure paths and deterministic cleanup can be verified directly.
type fakeTB struct {
	testing.TB
	mu       sync.Mutex
	cleanups []func()
	failed   bool
	logs     []string
}

func newFakeTB(tb testing.TB) *fakeTB {
	return &fakeTB{TB: tb}
}

func (f *fakeTB) Helper() {}

func (f *fakeTB) Cleanup(fn func()) {
	f.mu.Lock()
	f.cleanups = append(f.cleanups, fn)
	f.mu.Unlock()
}

func (f *fakeTB) Fail() {
	f.mu.Lock()
	f.failed = true
	f.mu.Unlock()
}

func (f *fakeTB) Failed() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.failed
}

func (f *fakeTB) Errorf(format string, args ...any) {
	f.mu.Lock()
	f.failed = true
	f.logs = append(f.logs, fmt.Sprintf(format, args...))
	f.mu.Unlock()
}

func (f *fakeTB) Fatalf(format string, args ...any) {
	f.Errorf(format, args...)
	panic(errFakeFatal{})
}

func (f *fakeTB) Fatal(args ...any) {
	f.mu.Lock()
	f.failed = true
	f.logs = append(f.logs, fmt.Sprint(args...))
	f.mu.Unlock()
	panic(errFakeFatal{})
}

type errFakeFatal struct{}

func expectFatal(t *testing.T, fn func(fake *fakeTB)) string {
	t.Helper()
	fake := newFakeTB(t)
	defer fake.runCleanups()

	var paniced bool
	func() {
		defer func() {
			r := recover()
			if r == nil {
				return
			}
			if _, ok := r.(errFakeFatal); ok {
				paniced = true
				return
			}
			panic(r)
		}()
		fn(fake)
	}()

	if !paniced || !fake.Failed() {
		t.Fatalf("expected helper to fail via Fatal/Fatalf, failed=%v panicked=%v logs=%v", fake.Failed(), paniced, fake.logs)
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	return strings.Join(fake.logs, "\n")
}

func (f *fakeTB) runCleanups() {
	for {
		f.mu.Lock()
		n := len(f.cleanups)
		if n == 0 {
			f.mu.Unlock()
			return
		}
		fn := f.cleanups[n-1]
		f.cleanups = f.cleanups[:n-1]
		f.mu.Unlock()
		fn()
	}
}

const minimalSSRBundle = `
globalThis.__PB_SSR__ = {
	fetch(req) {
		const url = new URL(req.url);
		return new Response("<!doctype html><html><head><title>OK</title></head><body><div id=\"root\">" + url.pathname + "</div></body></html>", {
			status: 200,
			headers: { "content-type": "text/html; charset=utf-8" },
		});
	},
};
`

const minimalIndexHTML = `<!doctype html><html><head><title>Shell</title></head><body><div id="root"></div></body></html>`

func TestCleanupRunsDeterministicallyOnFailureAndCompletion(t *testing.T) {
	t.Run("NewRenderer cleanup drains VMs on simulated test failure", func(t *testing.T) {
		var disposed atomic.Int32
		fake := newFakeTB(t)

		cfg, obs := pbssrtest.WithRendererObserver(pbssr.Config{
			Runtime: runtime.Config{
				Bundle:   runtime.BundleBytes("", []byte(minimalSSRBundle)).WithDevReload(),
				PoolSize: 2,
				Modules: []runtime.Module{
					runtime.ModuleFunc(func(v *runtime.VM) error {
						v.OnDispose(func() { disposed.Add(1) })
						return nil
					}),
				},
			},
		})

		r := pbssrtest.NewRenderer(fake, cfg)
		// Validate ran 1 fresh VM and disposed it immediately.
		if got := disposed.Load(); got != 1 {
			t.Fatalf("disposed after validate = %d, want 1", got)
		}

		pbssrtest.WarmupRenderer(fake, r, 2)
		if r.Stats().IdleVMs != 2 {
			t.Fatalf("IdleVMs = %d, want 2", r.Stats().IdleVMs)
		}

		// Simulate test failing before returning.
		func() {
			defer func() {
				if _, ok := recover().(errFakeFatal); !ok {
					t.Fatal("expected simulated fatal panic")
				}
			}()
			fake.Fatalf("simulated failure")
		}()

		if disposed.Load() != 1 {
			t.Fatalf("disposed before cleanup = %d, want 1", disposed.Load())
		}

		fake.runCleanups()

		if disposed.Load() != 3 {
			t.Fatalf("disposed after cleanup = %d, want 3", disposed.Load())
		}
		if !obs.Has(pbssr.EventLifecycle, "closed", "close") {
			t.Fatalf("missing closed event after cleanup: %+v", obs.Events())
		}
		if _, err := r.Fetch(httptest.NewRequest(http.MethodGet, "/", nil), pbssr.FetchOptions{}); !errors.Is(err, pbssr.ErrClosed) {
			t.Fatalf("Fetch after cleanup err = %v, want pbssr.ErrClosed", err)
		}
	})

	t.Run("NewSite cleanup drains site, cache, and VMs on subtest completion", func(t *testing.T) {
		var disposed atomic.Int32
		var site *pbssr.Site
		var obs *pbssrtest.Observer

		t.Run("inner", func(t *testing.T) {
			var cfg pbssr.SiteConfig
			cfg, obs = pbssrtest.WithSiteObserver(pbssr.SiteConfig{
				PublicFS: pbssrtest.SiteFS(minimalIndexHTML, minimalSSRBundle),
				Origin:   "https://example.test",
				Cache:    &pbssr.CacheConfig{TTL: time.Minute},
				Renderer: pbssr.Config{
					Runtime: runtime.Config{
						PoolSize: 1,
						Modules: []runtime.Module{
							runtime.ModuleFunc(func(v *runtime.VM) error {
								v.OnDispose(func() { disposed.Add(1) })
								return nil
							}),
						},
					},
				},
			})
			site = pbssrtest.NewSite(t, cfg)
			pbssrtest.WarmupRenderer(t, site.Renderer(), 1)
			if site.Renderer().Stats().IdleVMs != 1 {
				t.Fatalf("IdleVMs = %d, want 1", site.Renderer().Stats().IdleVMs)
			}
		})

		// Subtest cleanup has drained both validation VM and warmed idle VM.
		if disposed.Load() != 2 {
			t.Fatalf("disposed after subtest = %d, want 2", disposed.Load())
		}
		if !obs.Has(pbssr.EventLifecycle, "closed", "close") {
			t.Fatalf("missing closed event after subtest: %+v", obs.Events())
		}
		if _, err := site.Fetch(httptest.NewRequest(http.MethodGet, "/", nil), pbssr.FetchOptions{}); !errors.Is(err, pbssr.ErrClosed) {
			t.Fatalf("Site.Fetch after subtest err = %v, want pbssr.ErrClosed", err)
		}
	})

	t.Run("NewCache cleanup closes cache deterministically", func(t *testing.T) {
		r := pbssrtest.NewRenderer(t, pbssr.Config{
			Runtime: runtime.Config{
				Bundle: runtime.BundleBytes("", []byte(minimalSSRBundle)).WithDevReload(),
			},
		})
		var cache *pbssr.ResponseCache
		t.Run("inner", func(t *testing.T) {
			cache = pbssrtest.NewCache(t, r, pbssr.CacheConfig{TTL: time.Minute})
		})
		if _, err := cache.Fetch(httptest.NewRequest(http.MethodGet, "/", nil), pbssr.FetchOptions{}); !errors.Is(err, pbssr.ErrClosed) {
			t.Fatalf("cache.Fetch after subtest err = %v, want pbssr.ErrClosed", err)
		}
	})

	t.Run("NewRenderer and NewSite fail fast on invalid bundle and AllowMissingBuild skips eager validation", func(t *testing.T) {
		msg := expectFatal(t, func(fake *fakeTB) {
			pbssrtest.NewRenderer(fake, pbssr.Config{
				Runtime: runtime.Config{
					Bundle: runtime.BundleBytes("", []byte(`globalThis.__PB_SSR__ = {};`)).WithDevReload(),
				},
			})
		})
		if !strings.Contains(msg, "Validate") {
			t.Fatalf("unexpected failure message: %q", msg)
		}

		siteMsg := expectFatal(t, func(fake *fakeTB) {
			pbssrtest.NewSite(fake, pbssr.SiteConfig{
				PublicFS: pbssrtest.SiteFS(minimalIndexHTML, `globalThis.__PB_SSR__ = {};`),
			})
		})
		if !strings.Contains(siteMsg, "Validate") {
			t.Fatalf("unexpected site failure message: %q", siteMsg)
		}

		// AllowMissingBuild lets NewSite succeed without eager Validate.
		missingSite := pbssrtest.NewSite(t, pbssr.SiteConfig{
			PublicDir:         t.TempDir(),
			AllowMissingBuild: true,
		})
		if err := missingSite.Validate(pbssrtest.Context(t)); err == nil {
			t.Fatal("expected explicit Validate on missing build to fail")
		}
	})
}

func TestProductionSecurityDefaultsPreserved(t *testing.T) {
	t.Parallel()

	r := pbssrtest.NewRenderer(t, pbssr.Config{
		Runtime: runtime.Config{
			Bundle: runtime.BundleBytes("", []byte(`
			globalThis.__PB_SSR__ = {
				async fetch() {
					let fetchDenied = false;
					try {
						await fetch("/api/secret");
					} catch {
						fetchDenied = true;
					}
					return new Response(JSON.stringify({
						windowType: typeof window,
						fetchDenied,
					}), {
						headers: { "content-type": "application/json" },
					});
				},
			};
		`)).WithDevReload(),
		},
	})

	eff := r.EffectiveConfig()
	if eff.Runtime.ExposeWindow || eff.Runtime.DisableGlobalCleanup {
		t.Fatalf("unexpected relaxed runtime defaults: %+v", eff.Runtime)
	}
	if eff.Capabilities.InProcessFetchPolicy || eff.Capabilities.OutboundFetchPolicyActive || eff.Capabilities.JSFetchCredentials {
		t.Fatalf("unexpected relaxed fetch capabilities: %+v", eff.Capabilities)
	}

	req := httptest.NewRequest(http.MethodGet, "/check", nil)
	res, err := r.Fetch(req, pbssr.FetchOptions{})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	pbssrtest.RequireStatus(t, res.StatusCode, http.StatusOK)
	pbssrtest.RequirePrivateHeaders(t, res.Header)
	body := pbssrtest.ReadBody(t, res)
	if !strings.Contains(body, `"windowType":"undefined"`) || !strings.Contains(body, `"fetchDenied":true`) {
		t.Fatalf("unexpected security check body: %s", body)
	}
}

func TestInspectionHelpers(t *testing.T) {
	t.Parallel()

	t.Run("status, headers, title, meta, and bootstrap extraction", func(t *testing.T) {
		t.Parallel()

		htmlDoc := `<!doctype html>
<html>
<head>
	<meta charset="utf-8">
	<title>Davao Tech &amp; Startups</title>
	<meta name="description" content="Weekly newsletter for builders">
	<meta property="og:title" content="Issue #42">
	<meta http-equiv="content-language" content="en">
</head>
<body>
	<div id="root"><h1>Issue #42</h1></div>
	<script id="__PB_SSR_DATA__" type="application/json">{"slug":"issue-42","snippet":"\u003c/script\u003e\u003cb\u003esafe\u003c/b\u003e","count":3}</script>
	<script id="custom-state" type="application/json; charset=utf-8">{"role":"member"}</script>
	<script id="__PB_SSR_DATA__" type="text/javascript">window.__ignored = true;</script>
</body>
</html>`

		rec := httptest.NewRecorder()
		rec.Header().Set("Content-Type", "text/html; charset=utf-8")
		rec.Header().Set("Cache-Control", "private, no-store")
		rec.Header().Add("Vary", "Accept-Encoding")
		rec.WriteHeader(http.StatusOK)
		_, _ = rec.WriteString(htmlDoc)

		pbssrtest.RequireStatus(t, rec.Code, http.StatusOK)
		pbssrtest.RequireHeader(t, rec.Header(), "Vary", "Accept-Encoding")
		pbssrtest.RequireHeaderContains(t, rec.Header(), "Content-Type", "text/html")
		pbssrtest.RequirePrivateHeaders(t, rec.Header())

		pbssrtest.RequireTitle(t, htmlDoc, "Davao Tech & Startups")
		pbssrtest.RequireMeta(t, htmlDoc, "DESCRIPTION", "Weekly newsletter for builders")
		pbssrtest.RequireMeta(t, htmlDoc, "og:title", "Issue #42")

		tags := pbssrtest.ExtractMeta(htmlDoc)
		if len(tags) != 4 || tags[0].Charset != "utf-8" || tags[3].HTTPEquiv != "content-language" {
			t.Fatalf("ExtractMeta = %+v", tags)
		}

		type issueBootstrap struct {
			Slug    string `json:"slug"`
			Snippet string `json:"snippet"`
			Count   int    `json:"count"`
		}
		got := pbssrtest.Bootstrap[issueBootstrap](t, htmlDoc, "")
		if got.Slug != "issue-42" || got.Snippet != "</script><b>safe</b>" || got.Count != 3 {
			t.Fatalf("Bootstrap = %+v", got)
		}

		custom := pbssrtest.Bootstrap[map[string]string](t, htmlDoc, "custom-state")
		if custom["role"] != "member" {
			t.Fatalf("custom bootstrap = %+v", custom)
		}

		pbssrtest.RequireNoBootstrap(t, htmlDoc, "absent-id")
	})

	t.Run("bootstrap error cases and unescaped script rejection", func(t *testing.T) {
		t.Parallel()

		if _, err := pbssrtest.ExtractBootstrapRaw(`<html><body>no script</body></html>`, ""); !errors.Is(err, pbssrtest.ErrBootstrapNotFound) {
			t.Fatalf("missing bootstrap err = %v, want ErrBootstrapNotFound", err)
		}

		dupHTML := `<script id="__PB_SSR_DATA__" type="application/json">{"a":1}</script><script id="__PB_SSR_DATA__" type="application/json">{"a":2}</script>`
		if _, err := pbssrtest.ExtractBootstrapRaw(dupHTML, ""); !errors.Is(err, pbssrtest.ErrDuplicateBootstrap) {
			t.Fatalf("duplicate bootstrap err = %v, want ErrDuplicateBootstrap", err)
		}

		// Unescaped </script> inside JSON breaks HTML5 script parsing and fails JSON validation.
		unsafeHTML := `<script id="__PB_SSR_DATA__" type="application/json">{"bad":"</script><img src=x>"}</script>`
		if _, err := pbssrtest.ExtractBootstrapRaw(unsafeHTML, ""); err == nil || errors.Is(err, pbssrtest.ErrBootstrapNotFound) {
			t.Fatalf("expected JSON validation error for unescaped </script>, got %v", err)
		}
	})

	t.Run("assertion helpers fail loudly on mismatch", func(t *testing.T) {
		t.Parallel()

		expectFatal(t, func(fake *fakeTB) { pbssrtest.RequireStatus(fake, http.StatusNotFound, http.StatusOK) })
		expectFatal(t, func(fake *fakeTB) { pbssrtest.RequireHeader(fake, http.Header{"X-A": {"1"}}, "X-A", "2") })
		expectFatal(t, func(fake *fakeTB) {
			pbssrtest.RequireHeaderContains(fake, http.Header{"Content-Type": {"application/json"}}, "Content-Type", "text/html")
		})
		expectFatal(t, func(fake *fakeTB) {
			pbssrtest.RequirePrivateHeaders(fake, http.Header{"Cache-Control": {"public, max-age=60"}})
		})
		expectFatal(t, func(fake *fakeTB) { pbssrtest.RequireTitle(fake, `<html><body></body></html>`, "Missing") })
		expectFatal(t, func(fake *fakeTB) { pbssrtest.RequireMeta(fake, `<html><head></head></html>`, "description", "x") })
		expectFatal(t, func(fake *fakeTB) {
			pbssrtest.RequireNoBootstrap(fake, `<script id="__PB_SSR_DATA__" type="application/json">{"ok":true}</script>`, "")
		})
	})
}

func TestRunRendererScenarios(t *testing.T) {
	t.Parallel()

	t.Run("public pure SSR route runs all scenarios", func(t *testing.T) {
		t.Parallel()
		cfg := pbssr.Config{
			Runtime: runtime.Config{
				Bundle: runtime.BundleBytes("", []byte(`
				globalThis.__PB_SSR__ = {
					async fetch(req) {
						const path = new URL(req.url).pathname;
						return new Response(await Promise.resolve("<p>" + path + "</p>"), {
							headers: { "content-type": "text/html; charset=utf-8" },
						});
					},
				};
			`)).WithDevReload(),
			},
		}
		pbssrtest.RunRendererScenarios(t, cfg, pbssrtest.PublicScenarios(), func(ctx context.Context, r *pbssr.Renderer, opts pbssr.FetchOptions) error {
			req := httptest.NewRequest(http.MethodGet, "/articles/hello", nil).WithContext(ctx)
			opts.Origin = "https://example.test"
			res, err := r.Fetch(req, opts)
			if err != nil {
				return err
			}
			defer res.Body.Close()
			if res.StatusCode != http.StatusOK {
				return fmt.Errorf("status = %d, want 200", res.StatusCode)
			}
			return nil
		})
	})

	t.Run("sensitive route verifies fresh VM isolation", func(t *testing.T) {
		t.Parallel()
		cfg := pbssr.Config{
			Runtime: runtime.Config{
				Bundle: runtime.BundleBytes("", []byte(`
				let lastUser = null;
				globalThis.__PB_SSR__ = {
					fetch(req) {
						const user = new URL(req.url).searchParams.get("user");
						const leaked = lastUser;
						lastUser = user;
						return new Response(JSON.stringify({ leaked, user }), {
							headers: { "content-type": "application/json" },
						});
					},
				};
			`)).WithDevReload(),
			},
		}

		var seq atomic.Int32
		pbssrtest.RunRendererScenarios(t, cfg, []pbssrtest.Scenario{pbssrtest.ScenarioFresh}, func(ctx context.Context, r *pbssr.Renderer, opts pbssr.FetchOptions) error {
			user := fmt.Sprintf("user-%d", seq.Add(1))
			req := httptest.NewRequest(http.MethodGet, "/account?user="+user, nil).WithContext(ctx)
			opts.Policy.Visibility = pbssr.Private
			res, err := r.Fetch(req, opts)
			if err != nil {
				return err
			}
			defer res.Body.Close()
			if cc := res.Header.Get("Cache-Control"); !strings.Contains(cc, "private") || !strings.Contains(cc, "no-store") {
				return fmt.Errorf("Cache-Control = %q, want private, no-store", cc)
			}
			body := pbssrtest.ReadBody(t, res)
			if !strings.Contains(body, `"leaked":null`) {
				return fmt.Errorf("closure state leaked across fresh renders: %s", body)
			}
			return nil
		})
	})
}

func TestWithObserversPreserveExistingCallbacksAndDoNotMutateCacheConfig(t *testing.T) {
	t.Parallel()

	var existingSiteObs, existingCacheObs atomic.Int32
	cacheCfg := &pbssr.CacheConfig{
		TTL: time.Minute,
		Observer: func(context.Context, pbssr.DecisionEvent) {
			existingCacheObs.Add(1)
		},
	}
	baseCfg := pbssr.SiteConfig{
		PublicFS: pbssrtest.SiteFS(minimalIndexHTML, minimalSSRBundle),
		Origin:   "https://example.test",
		Cache:    cacheCfg,
		Observer: func(context.Context, pbssr.DecisionEvent) {
			existingSiteObs.Add(1)
		},
		Options: func(*http.Request) (pbssr.FetchOptions, error) {
			return pbssr.FetchOptions{Policy: pbssr.RenderPolicy{Visibility: pbssr.Public, Isolation: pbssr.IsolationAllowPooled}}, nil
		},
	}

	origCacheObs := cacheCfg.Observer
	cfg, obs := pbssrtest.WithSiteObserver(baseCfg)
	if cfg.Cache == cacheCfg {
		t.Fatal("WithSiteObserver mutated caller CacheConfig pointer instead of copying")
	}
	if origCacheObs == nil || cacheCfg.Observer == nil {
		t.Fatal("caller CacheConfig.Observer unexpectedly cleared")
	}

	site := pbssrtest.NewSite(t, cfg)
	rec := httptest.NewRecorder()
	site.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/hello", nil))
	pbssrtest.RequireStatus(t, rec.Code, http.StatusOK)

	if existingSiteObs.Load() == 0 || existingCacheObs.Load() == 0 {
		t.Fatalf("existing observers not invoked: site=%d cache=%d", existingSiteObs.Load(), existingCacheObs.Load())
	}
	if !obs.Has(pbssr.EventCacheDecision, "miss", "not_found") {
		t.Fatalf("observer missed cache miss event: %+v", obs.Events())
	}
}

func TestParallelSafetyNoSharedGlobalState(t *testing.T) {
	t.Parallel()

	for i := range 8 {
		t.Run(fmt.Sprintf("site-%d", i), func(t *testing.T) {
			t.Parallel()
			slug := fmt.Sprintf("tenant-%d", i)
			bundle := fmt.Sprintf(`
				globalThis.__PB_SSR__ = {
					fetch(req) {
						const path = new URL(req.url).pathname;
						return new Response(
							'<!doctype html><html><head><title>%s</title></head><body><main>' + path + '</main><script id="__PB_SSR_DATA__" type="application/json">{"slug":%q,"path":' + JSON.stringify(path) + '}</script></body></html>',
							{ headers: { "content-type": "text/html; charset=utf-8" } }
						);
					},
				};
			`, slug, slug)

			cfg, obs := pbssrtest.WithSiteObserver(pbssr.SiteConfig{
				PublicFS: pbssrtest.SiteFS(minimalIndexHTML, bundle),
				Origin:   "https://example.test",
				Options: func(*http.Request) (pbssr.FetchOptions, error) {
					return pbssr.FetchOptions{Policy: pbssr.RenderPolicy{Visibility: pbssr.Public, Isolation: pbssr.IsolationAllowPooled}}, nil
				},
			})
			site := pbssrtest.NewSite(t, cfg)

			rec := httptest.NewRecorder()
			site.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/p/"+slug, nil))
			pbssrtest.RequireStatus(t, rec.Code, http.StatusOK)

			htmlDoc := rec.Body.String()
			pbssrtest.RequireTitle(t, htmlDoc, slug)
			data := pbssrtest.Bootstrap[map[string]string](t, htmlDoc, "")
			if data["slug"] != slug || data["path"] != "/p/"+slug {
				t.Fatalf("bootstrap = %+v", data)
			}
			if !obs.Has(pbssr.EventIsolationDecision, "reusable_vm", "public_pooled") {
				t.Fatalf("expected reusable_vm decision in isolated observer: %+v", obs.Events())
			}
		})
	}
}
