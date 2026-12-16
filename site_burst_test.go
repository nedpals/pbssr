package pbssr_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/nedpals/playground/pbssr"
	"github.com/nedpals/playground/pbssr/fetch"
	"github.com/nedpals/playground/pbssr/runtime"
)

const burstTestBundle = `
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
    if (u.pathname === "/boom") {
      throw new Error("render failure");
    }
    return new Response("ok:" + u.pathname, {
      status: 200,
      headers: { "Content-Type": "text/html; charset=utf-8" }
    });
  }
};
`

func burstSiteFS() fstest.MapFS {
	return fstest.MapFS{
		"index.html":              {Data: []byte("<html><body>shell</body></html>")},
		"server/ssr/entry-server.cjs": {Data: []byte(burstTestBundle)},
	}
}

func TestSiteBurstAcquireTimeoutDefaultSucceeds(t *testing.T) {
	hold1Entered := make(chan struct{})
	hold2Entered := make(chan struct{})
	release1 := make(chan struct{})
	release2 := make(chan struct{})
	firstBurstEntered := make(chan struct{})
	var firstBurstOnce sync.Once

	const burstCount = 6
	burstEntering := make(chan struct{}, burstCount)

	apiMux := http.NewServeMux()
	apiMux.HandleFunc("GET /api/hold", func(w http.ResponseWriter, r *http.Request) {
		slot := r.URL.Query().Get("slot")
		release := release1
		if slot == "1" {
			close(hold1Entered)
		} else {
			close(hold2Entered)
			release = release2
		}
		select {
		case <-release:
			_, _ = io.WriteString(w, slot)
		case <-r.Context().Done():
		}
	})
	apiMux.HandleFunc("GET /api/burst", func(w http.ResponseWriter, r *http.Request) {
		firstBurstOnce.Do(func() { close(firstBurstEntered) })
		select {
		case <-release2:
			_, _ = io.WriteString(w, r.URL.Query().Get("id"))
		case <-r.Context().Done():
		}
	})

	allow, err := fetch.AllowRoutes("GET /api/hold", "GET /api/burst")
	if err != nil {
		t.Fatal(err)
	}

	site, err := pbssr.NewSite(pbssr.SiteConfig{
		PublicFS: burstSiteFS(),
		Origin:   "https://example.test",
		Handler:  apiMux,
		Renderer: pbssr.Config{
			Runtime: runtime.Config{
				MaxConcurrent: 2,
			},
			Fetch: fetch.Config{
				AllowFetch: allow,
			},
		},
		Options: func(req *http.Request) (pbssr.FetchOptions, error) {
			if req.URL.Path == "/burst" {
				burstEntering <- struct{}{}
			}
			return pbssr.FetchOptions{}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = site.Close() })

	if got := site.Renderer().EffectiveConfig().Runtime.AcquireTimeout; got != 2*time.Second {
		t.Fatalf("default Site AcquireTimeout = %v, want 2s", got)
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
			site.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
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

	// Free slot 1 while slot 2 stays held; the first burst request claims slot 1
	// and blocks on release2, ensuring remaining burst requests queue behind both full slots.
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

func TestSiteBurstAcquireTimeoutExplicitFailFast(t *testing.T) {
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
			name: "nested Runtime negative AcquireTimeout overrides flat",
			cfg: pbssr.Config{
				Runtime: runtime.Config{
					AcquireTimeout: -1,
					MaxConcurrent:  1,
				},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			entered := make(chan struct{})
			release := make(chan struct{})

			apiMux := http.NewServeMux()
			apiMux.HandleFunc("GET /api/hold", func(w http.ResponseWriter, r *http.Request) {
				close(entered)
				select {
				case <-release:
					_, _ = io.WriteString(w, "1")
				case <-r.Context().Done():
				}
			})

			allow, err := fetch.AllowRoutes("GET /api/hold")
			if err != nil {
				t.Fatal(err)
			}
			tc.cfg.Fetch.AllowFetch = allow

			site, err := pbssr.NewSite(pbssr.SiteConfig{
				PublicFS: burstSiteFS(),
				Origin:   "https://example.test",
				Handler:  apiMux,
				Renderer: tc.cfg,
			})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = site.Close() })

			if got := site.Renderer().EffectiveConfig().Runtime.AcquireTimeout; got != -1 {
				t.Fatalf("EffectiveConfig().Runtime.AcquireTimeout = %v, want -1", got)
			}

			holderDone := make(chan *httptest.ResponseRecorder, 1)
			go func() {
				w := httptest.NewRecorder()
				site.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/hold?slot=1", nil))
				holderDone <- w
			}()
			<-entered

			// Default busy 503 sets Retry-After: 1 immediately.
			busyRec := httptest.NewRecorder()
			site.ServeHTTP(busyRec, httptest.NewRequest(http.MethodGet, "/second", nil))
			if busyRec.Code != http.StatusServiceUnavailable {
				t.Fatalf("busy status = %d, want 503", busyRec.Code)
			}
			if got := busyRec.Header().Get("Retry-After"); got != "1" {
				t.Fatalf("busy Retry-After = %q, want %q", got, "1")
			}

			// Preserve host-set Retry-After header on busy 503.
			customRec := httptest.NewRecorder()
			customRec.Header().Set("Retry-After", "7")
			site.ServeHTTP(customRec, httptest.NewRequest(http.MethodGet, "/third", nil))
			if customRec.Code != http.StatusServiceUnavailable {
				t.Fatalf("custom busy status = %d, want 503", customRec.Code)
			}
			if got := customRec.Header().Get("Retry-After"); got != "7" {
				t.Fatalf("custom busy Retry-After = %q, want %q", got, "7")
			}

			close(release)
			if holder := <-holderDone; holder.Code != http.StatusOK {
				t.Fatalf("holder status = %d, want 200", holder.Code)
			}
		})
	}
}

func TestSiteBurstAcquireTimeoutExpiryAndCancel(t *testing.T) {
	t.Run("AcquireTimeout expiry returns 503 with Retry-After", func(t *testing.T) {
		entered := make(chan struct{})
		release := make(chan struct{})

		apiMux := http.NewServeMux()
		apiMux.HandleFunc("GET /api/hold", func(w http.ResponseWriter, r *http.Request) {
			close(entered)
			select {
			case <-release:
				_, _ = io.WriteString(w, "1")
			case <-r.Context().Done():
			}
		})
		allow, err := fetch.AllowRoutes("GET /api/hold")
		if err != nil {
			t.Fatal(err)
		}

		site, err := pbssr.NewSite(pbssr.SiteConfig{
			PublicFS: burstSiteFS(),
			Origin:   "https://example.test",
			Handler:  apiMux,
			Renderer: pbssr.Config{
				Runtime: runtime.Config{
					MaxConcurrent:  1,
					AcquireTimeout: 40 * time.Millisecond,
					RenderTimeout:  5 * time.Second,
				},
				Fetch: fetch.Config{
					AllowFetch: allow,
				},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = site.Close() })

		holderDone := make(chan int, 1)
		go func() {
			w := httptest.NewRecorder()
			site.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/hold?slot=1", nil))
			holderDone <- w.Code
		}()
		<-entered

		waitRec := httptest.NewRecorder()
		site.ServeHTTP(waitRec, httptest.NewRequest(http.MethodGet, "/queued", nil))
		close(release)

		if code := <-holderDone; code != http.StatusOK {
			t.Fatalf("holder status = %d, want 200", code)
		}
		if waitRec.Code != http.StatusServiceUnavailable {
			t.Fatalf("expired wait status = %d, want 503", waitRec.Code)
		}
		if got := waitRec.Header().Get("Retry-After"); got != "1" {
			t.Fatalf("expired wait Retry-After = %q, want %q", got, "1")
		}
	})

	t.Run("request context cancellation exits promptly without Retry-After", func(t *testing.T) {
		entered := make(chan struct{})
		release := make(chan struct{})
		waiterEntering := make(chan struct{})
		errCh := make(chan error, 1)

		apiMux := http.NewServeMux()
		apiMux.HandleFunc("GET /api/hold", func(w http.ResponseWriter, r *http.Request) {
			close(entered)
			select {
			case <-release:
				_, _ = io.WriteString(w, "1")
			case <-r.Context().Done():
			}
		})
		allow, err := fetch.AllowRoutes("GET /api/hold")
		if err != nil {
			t.Fatal(err)
		}

		site, err := pbssr.NewSite(pbssr.SiteConfig{
			PublicFS: burstSiteFS(),
			Origin:   "https://example.test",
			Handler:  apiMux,
			Renderer: pbssr.Config{
				Runtime: runtime.Config{
					MaxConcurrent:  1,
					AcquireTimeout: 5 * time.Second,
					RenderTimeout:  10 * time.Second,
				},
				Fetch: fetch.Config{
					AllowFetch: allow,
				},
			},
			Options: func(req *http.Request) (pbssr.FetchOptions, error) {
				if req.URL.Path == "/cancel-me" {
					close(waiterEntering)
				}
				return pbssr.FetchOptions{}, nil
			},
			OnError: func(req *http.Request, err error) {
				if req.URL.Path == "/cancel-me" {
					errCh <- err
				}
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = site.Close() })

		holderDone := make(chan int, 1)
		go func() {
			w := httptest.NewRecorder()
			site.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/hold?slot=1", nil))
			holderDone <- w.Code
		}()
		<-entered

		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		waitDone := make(chan *httptest.ResponseRecorder, 1)
		go func() {
			w := httptest.NewRecorder()
			site.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/cancel-me", nil).WithContext(ctx))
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

func TestHandlerAndSiteRetryAfterHeaders(t *testing.T) {
	t.Run("Site sets Retry-After only on ErrBusy", func(t *testing.T) {
		for _, tc := range []struct {
			name       string
			err        error
			wantStatus int
			wantRetry  string
		}{
			{"ErrBusy", pbssr.ErrBusy, http.StatusServiceUnavailable, "1"},
			{"ErrClosed", pbssr.ErrClosed, http.StatusServiceUnavailable, ""},
			{"ErrBundleNotFound", pbssr.ErrBundleNotFound, http.StatusServiceUnavailable, ""},
			{"DeadlineExceeded", context.DeadlineExceeded, http.StatusGatewayTimeout, ""},
			{"generic 500", errors.New("boom"), http.StatusInternalServerError, ""},
		} {
			t.Run(tc.name, func(t *testing.T) {
				site, err := pbssr.NewSite(pbssr.SiteConfig{
					PublicFS: burstSiteFS(),
					Origin:   "https://example.test",
					Options: func(*http.Request) (pbssr.FetchOptions, error) {
						return pbssr.FetchOptions{}, tc.err
					},
				})
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = site.Close() })

				w := httptest.NewRecorder()
				site.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/", nil))
				if w.Code != tc.wantStatus || w.Header().Get("Retry-After") != tc.wantRetry {
					t.Fatalf("status=%d retry-after=%q, want %d %q", w.Code, w.Header().Get("Retry-After"), tc.wantStatus, tc.wantRetry)
				}
			})
		}
	})

	t.Run("Handler streaming and buffered ErrBusy set Retry-After", func(t *testing.T) {
		for _, stream := range []bool{false, true} {
			t.Run(fmt.Sprintf("stream=%v", stream), func(t *testing.T) {
				entered := make(chan struct{})
				release := make(chan struct{})

				allow, err := fetch.AllowRoutes("GET /api/hold")
				if err != nil {
					t.Fatal(err)
				}
				r := pbssr.New(pbssr.Config{
					Runtime: runtime.Config{
						Bundle:         runtime.BundleBytes("", []byte(burstTestBundle)).WithDevReload(),
						MaxConcurrent:  1,
						AcquireTimeout: -1,
					},
					Fetch: fetch.Config{
						AllowFetch: allow,
						Handler: http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
							close(entered)
							select {
							case <-release:
								_, _ = io.WriteString(w, "1")
							case <-req.Context().Done():
							}
						}),
					},
				})
				t.Cleanup(func() { _ = r.Close() })

				h := pbssr.Handler(r, pbssr.HandlerOptions{
					Origin: "https://example.test",
					Stream: stream,
				})

				holderDone := make(chan int, 1)
				go func() {
					w := httptest.NewRecorder()
					h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/hold?slot=1", nil))
					holderDone <- w.Code
				}()
				<-entered

				busyRec := httptest.NewRecorder()
				h.ServeHTTP(busyRec, httptest.NewRequest(http.MethodGet, "/busy", nil))
				if busyRec.Code != http.StatusServiceUnavailable || busyRec.Header().Get("Retry-After") != "1" {
					t.Fatalf("busy status=%d retry-after=%q, want 503 %q", busyRec.Code, busyRec.Header().Get("Retry-After"), "1")
				}

				customRec := httptest.NewRecorder()
				customRec.Header().Set("Retry-After", "12")
				h.ServeHTTP(customRec, httptest.NewRequest(http.MethodGet, "/busy-custom", nil))
				if customRec.Code != http.StatusServiceUnavailable || customRec.Header().Get("Retry-After") != "12" {
					t.Fatalf("custom busy status=%d retry-after=%q, want 503 %q", customRec.Code, customRec.Header().Get("Retry-After"), "12")
				}

				close(release)
				if code := <-holderDone; code != http.StatusOK {
					t.Fatalf("holder status = %d, want 200", code)
				}
			})
		}
	})
}

func TestSiteEffectiveConfigAcquireTimeout(t *testing.T) {
	for _, tc := range []struct {
		name string
		cfg  pbssr.Config
		want time.Duration
	}{
		{
			name: "Site default bounded wait",
			cfg:  pbssr.Config{},
			want: 2 * time.Second,
		},
		{
			name: "custom positive flat AcquireTimeout",
			cfg: pbssr.Config{
				Runtime: runtime.Config{
					AcquireTimeout: 350 * time.Millisecond,
				},
			},
			want: 350 * time.Millisecond,
		},
		{
			name: "custom positive nested AcquireTimeout",
			cfg:  pbssr.Config{Runtime: runtime.Config{AcquireTimeout: 450 * time.Millisecond}},
			want: 450 * time.Millisecond,
		},
		{
			name: "explicit immediate-fail flat sentinel",
			cfg: pbssr.Config{
				Runtime: runtime.Config{
					AcquireTimeout: -1,
				},
			},
			want: -1,
		},
		{
			name: "explicit immediate-fail nested sentinel",
			cfg:  pbssr.Config{Runtime: runtime.Config{AcquireTimeout: -1}},
			want: -1,
		},
		{
			name: "nested sentinel overrides positive flat AcquireTimeout",
			cfg: pbssr.Config{
				Runtime: runtime.Config{
					AcquireTimeout: -1,
				},
			},
			want: -1,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			site, err := pbssr.NewSite(pbssr.SiteConfig{
				PublicFS: burstSiteFS(),
				Renderer: tc.cfg,
			})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = site.Close() })

			if got := site.Renderer().EffectiveConfig().Runtime.AcquireTimeout; got != tc.want {
				t.Fatalf("EffectiveConfig().Runtime.AcquireTimeout = %v, want %v", got, tc.want)
			}
		})
	}

	// Verify pbssr.New retains backward-compatible zero AcquireTimeout.
	r := pbssr.New(pbssr.Config{})
	t.Cleanup(func() { _ = r.Close() })
	if got := r.EffectiveConfig().Runtime.AcquireTimeout; got != 0 {
		t.Fatalf("pbssr.New default AcquireTimeout = %v, want 0", got)
	}
}
