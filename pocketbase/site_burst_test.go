package pocketbase_test

import (
	"context"
	"errors"
	"fmt"
	"github.com/nedpals/playground/pbssr/fetch"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/nedpals/playground/pbssr"
	pbadapter "github.com/nedpals/playground/pbssr/pocketbase"
	"github.com/nedpals/playground/pbssr/runtime"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tests"
)

const pbBurstBundle = `
globalThis.__PB_SSR__ = {
  async fetch(req) {
    const u = new URL(req.url);
    if (u.pathname === "/hold") {
      const res = await fetch("/api/hold?slot=" + (u.searchParams.get("slot") || "1"));
      return new Response("held:" + await res.text(), {
        status: 200,
        headers: { "Content-Type": "text/html; charset=utf-8" }
      });
    }
    if (u.pathname === "/burst") {
      const res = await fetch("/api/burst?id=" + (u.searchParams.get("id") || "0"));
      return new Response("burst:" + await res.text(), {
        status: 200,
        headers: { "Content-Type": "text/html; charset=utf-8" }
      });
    }
    return new Response("ok:" + u.pathname, {
      status: 200,
      headers: { "Content-Type": "text/html; charset=utf-8" }
    });
  }
};
`

func pbBurstSiteFS() fstest.MapFS {
	return fstest.MapFS{
		"index.html":              {Data: []byte("<html><body>pb-shell</body></html>")},
		"server/ssr/entry-server.cjs": {Data: []byte(pbBurstBundle)},
	}
}

func TestPocketBaseRegisterSiteBurstDefaultAcquireTimeout(t *testing.T) {
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	defer app.Cleanup()

	hold1Entered := make(chan struct{})
	hold2Entered := make(chan struct{})
	release1 := make(chan struct{})
	release2 := make(chan struct{})
	firstBurstEntered := make(chan struct{})
	var firstBurstOnce sync.Once

	const burstCount = 6
	burstEntering := make(chan struct{}, burstCount)

	app.OnServe().BindFunc(func(e *core.ServeEvent) error {
		e.Router.GET("/api/hold", func(re *core.RequestEvent) error {
			slot := re.Request.URL.Query().Get("slot")
			release := release1
			if slot == "1" {
				close(hold1Entered)
			} else {
				close(hold2Entered)
				release = release2
			}
			select {
			case <-release:
				return re.String(http.StatusOK, slot)
			case <-re.Request.Context().Done():
				return re.Request.Context().Err()
			}
		})
		e.Router.GET("/api/burst", func(re *core.RequestEvent) error {
			firstBurstOnce.Do(func() { close(firstBurstEntered) })
			select {
			case <-release2:
				return re.String(http.StatusOK, re.Request.URL.Query().Get("id"))
			case <-re.Request.Context().Done():
				return re.Request.Context().Err()
			}
		})
		return e.Next()
	})

	var readySite *pbadapter.Site
	pbadapter.RegisterSite(app, pbadapter.SiteConfig{
		PublicFS: pbBurstSiteFS(),
		Origin:   "https://example.test",
		Renderer: pbssr.Config{
			Runtime: runtime.Config{
				MaxConcurrent: 2,
			},
			Fetch: fetch.Config{
				AllowFetch: allowFixtureRoutes("GET /api/hold", "GET /api/burst"),
			},
		},
		Handler: pbadapter.HandlerOptions{
			Options: func(re *core.RequestEvent) (pbssr.FetchOptions, error) {
				if re.Request.URL.Path == "/burst" {
					burstEntering <- struct{}{}
				}
				return pbssr.FetchOptions{}, nil
			},
		},
		OnReady: func(site *pbadapter.Site) {
			readySite = site
		},
	})

	mux := buildTestMux(t, app)
	if readySite == nil {
		t.Fatal("OnReady was not called")
	}
	if got := readySite.Renderer().EffectiveConfig().Runtime.AcquireTimeout; got != 2*time.Second {
		t.Fatalf("RegisterSite default AcquireTimeout = %v, want 2s", got)
	}

	type result struct {
		path   string
		status int
		body   string
	}
	results := make(chan result, 2+burstCount)
	var wg sync.WaitGroup

	send := func(path string) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
			results <- result{path: path, status: w.Code, body: w.Body.String()}
		}()
	}

	send("/hold?slot=1")
	send("/hold?slot=2")
	<-hold1Entered
	<-hold2Entered

	for i := range burstCount {
		send(fmt.Sprintf("/burst?id=%d", i))
	}
	for range burstCount {
		<-burstEntering
	}

	close(release1)
	<-firstBurstEntered
	close(release2)

	wg.Wait()
	close(results)

	for res := range results {
		if res.status != http.StatusOK {
			t.Errorf("%s: status = %d, want 200 (body=%q)", res.path, res.status, res.body)
		}
	}
}

func TestPocketBaseRegisterSiteExplicitFailFastAndRetryAfter(t *testing.T) {
	for _, tc := range []struct {
		name string
		cfg  pbssr.Config
	}{
		{
			name: "flat negative AcquireTimeout",
			cfg: pbssr.Config{
				Runtime: runtime.Config{
					MaxConcurrent:  1,
					AcquireTimeout: -1,
				},
			},
		},
		{
			name: "nested Runtime negative AcquireTimeout",
			cfg: pbssr.Config{
				Runtime: runtime.Config{
					AcquireTimeout: -1,
					MaxConcurrent:  1,
				},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, err := tests.NewTestApp()
			if err != nil {
				t.Fatal(err)
			}
			defer app.Cleanup()

			entered := make(chan struct{})
			release := make(chan struct{})

			app.OnServe().BindFunc(func(e *core.ServeEvent) error {
				e.Router.GET("/api/hold", func(re *core.RequestEvent) error {
					close(entered)
					select {
					case <-release:
						return re.String(http.StatusOK, "1")
					case <-re.Request.Context().Done():
						return re.Request.Context().Err()
					}
				})
				return e.Next()
			})

			tc.cfg.Fetch.AllowFetch = allowFixtureRoutes("GET /api/hold")
			var readySite *pbadapter.Site
			pbadapter.RegisterSite(app, pbadapter.SiteConfig{
				PublicFS: pbBurstSiteFS(),
				Origin:   "https://example.test",
				Renderer: tc.cfg,
				Handler: pbadapter.HandlerOptions{
					Options: func(re *core.RequestEvent) (pbssr.FetchOptions, error) {
						if re.Request.URL.Path == "/custom-retry" {
							re.Response.Header().Set("Retry-After", "9")
						}
						return pbssr.FetchOptions{}, nil
					},
				},
				OnReady: func(site *pbadapter.Site) {
					readySite = site
				},
			})

			mux := buildTestMux(t, app)
			if readySite == nil {
				t.Fatal("OnReady was not called")
			}
			if got := readySite.Renderer().EffectiveConfig().Runtime.AcquireTimeout; got != -1 {
				t.Fatalf("EffectiveConfig().Runtime.AcquireTimeout = %v, want -1", got)
			}

			holderDone := make(chan int, 1)
			go func() {
				w := httptest.NewRecorder()
				mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/hold?slot=1", nil))
				holderDone <- w.Code
			}()
			<-entered

			busyRec := httptest.NewRecorder()
			mux.ServeHTTP(busyRec, httptest.NewRequest(http.MethodGet, "/second", nil))
			if busyRec.Code != http.StatusServiceUnavailable {
				t.Fatalf("busy status = %d, want 503 (body=%q)", busyRec.Code, busyRec.Body.String())
			}
			if got := busyRec.Header().Get("Retry-After"); got != "1" {
				t.Fatalf("busy Retry-After = %q, want %q", got, "1")
			}

			customRec := httptest.NewRecorder()
			mux.ServeHTTP(customRec, httptest.NewRequest(http.MethodGet, "/custom-retry", nil))
			if customRec.Code != http.StatusServiceUnavailable {
				t.Fatalf("custom busy status = %d, want 503", customRec.Code)
			}
			if got := customRec.Header().Get("Retry-After"); got != "9" {
				t.Fatalf("custom busy Retry-After = %q, want %q", got, "9")
			}

			close(release)
			if code := <-holderDone; code != http.StatusOK {
				t.Fatalf("holder status = %d, want 200", code)
			}
		})
	}
}

func TestPocketBaseRegisterSiteAcquireTimeoutExpiryAndCancel(t *testing.T) {
	t.Run("AcquireTimeout expiry returns 503 with Retry-After", func(t *testing.T) {
		app, err := tests.NewTestApp()
		if err != nil {
			t.Fatal(err)
		}
		defer app.Cleanup()

		entered := make(chan struct{})
		release := make(chan struct{})
		app.OnServe().BindFunc(func(e *core.ServeEvent) error {
			e.Router.GET("/api/hold", func(re *core.RequestEvent) error {
				close(entered)
				select {
				case <-release:
					return re.String(http.StatusOK, "1")
				case <-re.Request.Context().Done():
					return re.Request.Context().Err()
				}
			})
			return e.Next()
		})

		pbadapter.RegisterSite(app, pbadapter.SiteConfig{
			PublicFS: pbBurstSiteFS(),
			Origin:   "https://example.test",
			Renderer: pbssr.Config{
				Runtime: runtime.Config{
					MaxConcurrent:  1,
					AcquireTimeout: 40 * time.Millisecond,
					RenderTimeout:  5 * time.Second,
				},
				Fetch: fetch.Config{
					AllowFetch: allowFixtureRoutes("GET /api/hold"),
				},
			},
		})
		mux := buildTestMux(t, app)

		holderDone := make(chan int, 1)
		go func() {
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/hold?slot=1", nil))
			holderDone <- w.Code
		}()
		<-entered

		waitRec := httptest.NewRecorder()
		mux.ServeHTTP(waitRec, httptest.NewRequest(http.MethodGet, "/queued", nil))
		close(release)

		if code := <-holderDone; code != http.StatusOK {
			t.Fatalf("holder status = %d, want 200", code)
		}
		if waitRec.Code != http.StatusServiceUnavailable {
			t.Fatalf("expired wait status = %d, want 503 (body=%q)", waitRec.Code, waitRec.Body.String())
		}
		if got := waitRec.Header().Get("Retry-After"); got != "1" {
			t.Fatalf("expired wait Retry-After = %q, want %q", got, "1")
		}
	})

	t.Run("request context cancellation exits promptly without Retry-After", func(t *testing.T) {
		app, err := tests.NewTestApp()
		if err != nil {
			t.Fatal(err)
		}
		defer app.Cleanup()

		entered := make(chan struct{})
		release := make(chan struct{})
		waiterEntering := make(chan struct{})
		errCh := make(chan error, 1)

		app.OnServe().BindFunc(func(e *core.ServeEvent) error {
			e.Router.GET("/api/hold", func(re *core.RequestEvent) error {
				close(entered)
				select {
				case <-release:
					return re.String(http.StatusOK, "1")
				case <-re.Request.Context().Done():
					return re.Request.Context().Err()
				}
			})
			return e.Next()
		})

		pbadapter.RegisterSite(app, pbadapter.SiteConfig{
			PublicFS: pbBurstSiteFS(),
			Origin:   "https://example.test",
			Renderer: pbssr.Config{
				Runtime: runtime.Config{
					MaxConcurrent:  1,
					AcquireTimeout: 5 * time.Second,
					RenderTimeout:  10 * time.Second,
				},
				Fetch: fetch.Config{
					AllowFetch: allowFixtureRoutes("GET /api/hold"),
				},
			},
			Handler: pbadapter.HandlerOptions{
				Options: func(re *core.RequestEvent) (pbssr.FetchOptions, error) {
					if re.Request.URL.Path == "/cancel-me" {
						close(waiterEntering)
					}
					return pbssr.FetchOptions{}, nil
				},
				OnError: func(re *core.RequestEvent, err error) {
					if re.Request.URL.Path == "/cancel-me" {
						errCh <- err
					}
				},
			},
		})
		mux := buildTestMux(t, app)

		holderDone := make(chan int, 1)
		go func() {
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/hold?slot=1", nil))
			holderDone <- w.Code
		}()
		<-entered

		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		waitDone := make(chan *httptest.ResponseRecorder, 1)
		go func() {
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/cancel-me", nil).WithContext(ctx))
			waitDone <- w
		}()
		<-waiterEntering
		cancel()

		select {
		case w := <-waitDone:
			if w.Header().Get("Retry-After") != "" {
				t.Fatalf("canceled request Retry-After = %q, want empty", w.Header().Get("Retry-After"))
			}
		case <-time.After(2 * time.Second):
			t.Fatal("canceled waiting request did not exit promptly")
		}

		select {
		case gotErr := <-errCh:
			if !errors.Is(gotErr, context.Canceled) {
				t.Fatalf("OnError = %v, want context.Canceled", gotErr)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("expected OnError for canceled request")
		}

		close(release)
		if code := <-holderDone; code != http.StatusOK {
			t.Fatalf("holder status = %d, want 200", code)
		}
	})
}

func TestPocketBaseHandlerAndSiteErrorStatusAndRetryAfter(t *testing.T) {
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	defer app.Cleanup()

	renderer := pbssr.New(pbssr.Config{
		Runtime: runtime.Config{
			Bundle: runtime.BundleBytes("", []byte(pbBurstBundle)).WithDevReload(),
		},
	})
	defer renderer.Close()

	cases := []struct {
		path       string
		err        error
		hostRetry  string
		wantStatus int
		wantRetry  string
	}{
		{"/err-busy", pbssr.ErrBusy, "", http.StatusServiceUnavailable, "1"},
		{"/err-busy-host", pbssr.ErrBusy, "11", http.StatusServiceUnavailable, "11"},
		{"/err-closed", pbssr.ErrClosed, "", http.StatusServiceUnavailable, ""},
		{"/err-missing", pbssr.ErrBundleNotFound, "", http.StatusServiceUnavailable, ""},
		{"/err-timeout", context.DeadlineExceeded, "", http.StatusGatewayTimeout, ""},
		{"/err-generic", errors.New("boom"), "", http.StatusInternalServerError, ""},
	}

	app.OnServe().BindFunc(func(e *core.ServeEvent) error {
		for _, tc := range cases {
			tc := tc
			e.Router.GET(tc.path, pbadapter.Handler(renderer, pbadapter.HandlerOptions{
				Options: func(re *core.RequestEvent) (pbssr.FetchOptions, error) {
					if tc.hostRetry != "" {
						re.Response.Header().Set("Retry-After", tc.hostRetry)
					}
					return pbssr.FetchOptions{}, tc.err
				},
			}))
		}
		return e.Next()
	})

	mux := buildTestMux(t, app)
	for _, tc := range cases {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, tc.path, nil))
		if w.Code != tc.wantStatus || w.Header().Get("Retry-After") != tc.wantRetry {
			t.Fatalf("%s: status=%d retry-after=%q, want %d %q (body=%q)", tc.path, w.Code, w.Header().Get("Retry-After"), tc.wantStatus, tc.wantRetry, w.Body.String())
		}
	}
}

func TestPocketBaseRegisterSiteEffectiveConfigAcquireTimeout(t *testing.T) {
	for _, tc := range []struct {
		name string
		cfg  pbssr.Config
		want time.Duration
	}{
		{"default 2s", pbssr.Config{}, 2 * time.Second},
		{"custom positive", pbssr.Config{
			Runtime: runtime.Config{
				AcquireTimeout: 300 * time.Millisecond,
			},
		}, 300 * time.Millisecond},
		{"explicit immediate-fail flat", pbssr.Config{
			Runtime: runtime.Config{
				AcquireTimeout: -1,
			},
		}, -1},
		{"explicit immediate-fail nested", pbssr.Config{Runtime: runtime.Config{AcquireTimeout: -1}}, -1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, err := tests.NewTestApp()
			if err != nil {
				t.Fatal(err)
			}
			defer app.Cleanup()

			var got time.Duration
			called := false
			pbadapter.RegisterSite(app, pbadapter.SiteConfig{
				PublicFS: pbBurstSiteFS(),
				Renderer: tc.cfg,
				OnReady: func(site *pbadapter.Site) {
					called = true
					got = site.Renderer().EffectiveConfig().Runtime.AcquireTimeout
				},
			})
			_ = buildTestMux(t, app)
			if !called {
				t.Fatal("OnReady was not called")
			}
			if got != tc.want {
				t.Fatalf("EffectiveConfig().Runtime.AcquireTimeout = %v, want %v", got, tc.want)
			}
		})
	}
}
