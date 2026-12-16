package fetchtest_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nedpals/playground/pbssr"
	"github.com/nedpals/playground/pbssr/fetch"
	"github.com/nedpals/playground/pbssr/fetch/fetchtest"
	"github.com/nedpals/playground/pbssr/runtime"
)

func newTestRenderer(t *testing.T, cfg pbssr.Config) *pbssr.Renderer {
	t.Helper()
	r := pbssr.New(cfg)
	t.Cleanup(func() { _ = r.Close() })
	return r
}

func mustAllowRoutes(t *testing.T, patterns ...string) func(*http.Request) bool {
	t.Helper()
	allow, err := fetch.AllowRoutes(patterns...)
	if err != nil {
		t.Fatalf("fetch.AllowRoutes(%v): %v", patterns, err)
	}
	return allow
}

// TestGojaSSRResponseCacheMissHitAndCoalescing exercises real Goja SSR with
// pbssr.New, pbssr.NewResponseCache, pbssr.Handler, and httptest:
//   - Cache miss invokes the in-process fixture once.
//   - Subsequent cache hit does not invoke the fixture (count remains 1).
//   - Concurrent misses on a cold cache coalesce via singleflight (count remains 1).
func TestGojaSSRResponseCacheMissHitAndCoalescing(t *testing.T) {
	t.Parallel()

	type post struct {
		ID    int    `json:"id"`
		Title string `json:"title"`
	}

	const bundle = `
		globalThis.__PB_SSR__ = {
			async fetch() {
				const res = await fetch('/api/posts');
				if (!res.ok) {
					return new Response('upstream ' + res.status, { status: 502 });
				}
				const posts = await res.json();
				return new Response('<h1>' + posts.map(p => p.title).join(',') + '</h1>', {
					status: 200,
					headers: { 'content-type': 'text/html; charset=utf-8' },
				});
			},
		};
	`

	t.Run("cache miss then cache hit keeps loader fetch count at 1", func(t *testing.T) {
		t.Parallel()

		api := fetchtest.New(t)
		api.JSON("GET /api/posts", []post{{ID: 1, Title: "Hello"}})

		renderer := newTestRenderer(t, pbssr.Config{
			Runtime: runtime.Config{
				Bundle: runtime.BundleBytes("posts.cjs", []byte(bundle)),
			},
			Fetch: fetch.Config{
				Handler:    api,
				AllowFetch: mustAllowRoutes(t, "GET /api/posts"),
			},
		})

		cache := pbssr.NewResponseCache(renderer, pbssr.CacheConfig{TTL: time.Minute})
		t.Cleanup(func() { _ = cache.Close() })

		pageHandler := pbssr.Handler(renderer, pbssr.HandlerOptions{
			Origin: "https://app.example",
			Cache:  cache,
			Options: func(*http.Request) (pbssr.FetchOptions, error) {
				return pbssr.FetchOptions{Policy: pbssr.RenderPolicy{Visibility: pbssr.Public}}, nil
			},
		})

		// First request: cache MISS -> real Goja fetches /api/posts once.
		rec1 := httptest.NewRecorder()
		pageHandler.ServeHTTP(rec1, httptest.NewRequest(http.MethodGet, "https://app.example/posts", nil))
		if rec1.Code != http.StatusOK || rec1.Body.String() != "<h1>Hello</h1>" {
			t.Fatalf("miss response: %d %q", rec1.Code, rec1.Body.String())
		}
		api.AssertCalled("GET /api/posts", 1)

		// Second request: cache HIT -> fixture handler must NOT be called again.
		rec2 := httptest.NewRecorder()
		pageHandler.ServeHTTP(rec2, httptest.NewRequest(http.MethodGet, "https://app.example/posts", nil))
		if rec2.Code != http.StatusOK || rec2.Body.String() != "<h1>Hello</h1>" {
			t.Fatalf("hit response: %d %q", rec2.Code, rec2.Body.String())
		}
		api.AssertCalled("GET /api/posts", 1)
		api.AssertNotCalled("POST /api/posts")

		if stats := cache.Stats(); stats.Misses != 1 || stats.Hits != 1 {
			t.Fatalf("cache stats = %+v, want Misses=1 Hits=1", stats)
		}
	})

	t.Run("concurrent cold misses coalesce with barrier to 1 upstream fetch", func(t *testing.T) {
		t.Parallel()

		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()

		barrier := fetchtest.NewBarrier()
		api := fetchtest.New(t)
		api.JSON("GET /api/posts", []post{{ID: 1, Title: "Coalesced"}}).WithBarrier(barrier)

		renderer := newTestRenderer(t, pbssr.Config{
			Runtime: runtime.Config{
				Bundle: runtime.BundleBytes("posts-coalesce.cjs", []byte(bundle)),
			},
			Fetch: fetch.Config{
				Handler:    api,
				AllowFetch: mustAllowRoutes(t, "GET /api/posts"),
			},
		})

		cache := pbssr.NewResponseCache(renderer, pbssr.CacheConfig{TTL: time.Minute})
		t.Cleanup(func() { _ = cache.Close() })

		const callers = 3
		statuses := make([]pbssr.CacheStatus, callers)
		bodies := make([]string, callers)
		errs := make([]error, callers)

		var wg sync.WaitGroup
		wg.Add(callers)
		for i := range callers {
			go func(idx int) {
				defer wg.Done()
				req := httptest.NewRequest(http.MethodGet, "https://app.example/posts", nil).WithContext(ctx)
				res, status, err := cache.FetchWithStatus(req, pbssr.FetchOptions{
					Origin: "https://app.example",
					Policy: pbssr.RenderPolicy{Visibility: pbssr.Public},
				})
				if err != nil {
					errs[idx] = err
					return
				}
				defer res.Body.Close()
				raw, readErr := io.ReadAll(res.Body)
				if readErr != nil {
					errs[idx] = readErr
					return
				}
				statuses[idx] = status
				bodies[idx] = string(raw)
			}(i)
		}

		if err := barrier.WaitStarted(ctx); err != nil {
			t.Fatalf("WaitStarted: %v", err)
		}
		barrier.Release()
		wg.Wait()

		for i := range callers {
			if errs[i] != nil {
				t.Fatalf("caller %d error: %v", i, errs[i])
			}
			if bodies[i] != "<h1>Coalesced</h1>" {
				t.Fatalf("caller %d body = %q, want <h1>Coalesced</h1>", i, bodies[i])
			}
		}
		api.AssertCalled("GET /api/posts", 1)
	})
}

// TestGojaSSRCredentialForwardingAndDefaultStripping verifies that fetchtest
// preserves production credential policy:
//   - By default (AllowJSCredentials: false), JS-supplied Cookie/Authorization
//     headers are rejected before reaching the fixture handler, and incoming
//     request cookies are not forwarded unless explicitly selected via
//     FetchOptions.SubrequestHeaders.
//   - When host SubrequestHeaders or AllowJSCredentials are explicitly enabled,
//     tests can inspect the exact forwarded credentials via Calls() while
//     default diagnostics remain redacted.
func TestGojaSSRCredentialForwardingAndDefaultStripping(t *testing.T) {
	t.Parallel()

	const bundle = `
		globalThis.__PB_SSR__ = {
			async fetch(req) {
				const u = new URL(req.url);
				const init = {};
				if (u.searchParams.get('js_auth') === '1') {
					init.headers = {
						Authorization: 'Bearer js-token',
						Cookie: 'js=1',
					};
				}
				try {
					const res = await fetch('/api/me', init);
					return new Response(await res.text(), { status: res.status });
				} catch (e) {
					return new Response('blocked:' + e.name, { status: 403 });
				}
			},
		};
	`

	t.Run("default policy blocks JS credentials and strips ambient incoming cookies", func(t *testing.T) {
		t.Parallel()

		api := fetchtest.New(t)
		api.JSON("GET /api/me", map[string]string{"user": "anon"})

		renderer := newTestRenderer(t, pbssr.Config{
			Runtime: runtime.Config{
				Bundle: runtime.BundleBytes("creds-default.cjs", []byte(bundle)),
			},
			Fetch: fetch.Config{
				Handler:    api,
				AllowFetch: mustAllowRoutes(t, "GET /api/me"),
			},
		})

		// 1. JS attempts to supply Authorization/Cookie -> denied before reaching api.
		req1 := httptest.NewRequest(http.MethodGet, "https://app.example/profile?js_auth=1", nil)
		res1, err := renderer.Fetch(req1, pbssr.FetchOptions{Origin: "https://app.example"})
		if err != nil {
			t.Fatalf("Fetch(js_auth): %v", err)
		}
		body1, _ := io.ReadAll(res1.Body)
		res1.Body.Close()
		if res1.StatusCode != http.StatusForbidden || string(body1) != "blocked:TypeError" {
			t.Fatalf("js_auth response = %d %q, want 403 blocked:TypeError", res1.StatusCode, string(body1))
		}
		api.AssertNotCalled("GET /api/me")

		// 2. Incoming page request carries Cookie/Authorization, but host did NOT
		// pass SubrequestHeaders -> subrequest reaches api with NO credentials.
		req2 := httptest.NewRequest(http.MethodGet, "https://app.example/profile", nil)
		req2.Header.Set("Cookie", "session=incoming-only")
		req2.Header.Set("Authorization", "Bearer incoming-only")
		res2, err := renderer.Fetch(req2, pbssr.FetchOptions{Origin: "https://app.example"})
		if err != nil {
			t.Fatalf("Fetch(ambient): %v", err)
		}
		res2.Body.Close()

		api.AssertCalled("GET /api/me", 1)
		call := api.Calls()[0]
		if call.Headers.Get("Cookie") != "" || call.Headers.Get("Authorization") != "" {
			t.Fatalf("ambient incoming credentials leaked to subrequest: %v", call.Headers)
		}
	})

	t.Run("explicit SubrequestHeaders forwarding and AllowJSCredentials", func(t *testing.T) {
		t.Parallel()

		api := fetchtest.New(t)
		api.JSON("GET /api/me", map[string]string{"user": "alice"})

		renderer := newTestRenderer(t, pbssr.Config{
			Runtime: runtime.Config{
				Bundle: runtime.BundleBytes("creds-allowed.cjs", []byte(bundle)),
			},
			Fetch: fetch.Config{
				Handler:            api,
				AllowFetch:         mustAllowRoutes(t, "GET /api/me"),
				AllowJSCredentials: true,
			},
		})

		// Host SubrequestHeaders take precedence over JS-supplied credentials on Cookie,
		// while JS Authorization is permitted when AllowJSCredentials is explicitly true.
		req := httptest.NewRequest(http.MethodGet, "https://app.example/profile?js_auth=1", nil)
		res, err := renderer.Fetch(req, pbssr.FetchOptions{
			Origin: "https://app.example",
			SubrequestHeaders: http.Header{
				"Cookie": {"host-session=SECRET_HOST_SID"},
			},
		})
		if err != nil {
			t.Fatalf("Fetch(forwarded): %v", err)
		}
		res.Body.Close()

		api.AssertCalled("GET /api/me", 1)
		call := api.Calls()[0]
		if got := call.Headers.Get("Cookie"); got != "host-session=SECRET_HOST_SID" {
			t.Fatalf("forwarded Cookie = %q, want host-session=SECRET_HOST_SID", got)
		}
		if got := call.Headers.Get("Authorization"); got != "Bearer js-token" {
			t.Fatalf("JS Authorization = %q, want Bearer js-token", got)
		}
		// Redacted view never leaks either credential.
		redacted := call.RedactedHeaders()
		if redacted.Get("Cookie") != "[REDACTED]" || redacted.Get("Authorization") != "[REDACTED]" {
			t.Fatalf("expected redacted credential headers, got %v", redacted)
		}
	})
}

// TestGojaSSRDeniedRoutesNeverReachFixture verifies that fetch.AllowRoutes
// denies unpermitted routes and methods before requests ever reach the fixture
// handler.
func TestGojaSSRDeniedRoutesNeverReachFixture(t *testing.T) {
	t.Parallel()

	api := fetchtest.New(t)
	api.JSON("GET /api/public", map[string]string{"status": "ok"})
	// Even though these routes exist on the fixture handler, AllowFetch must
	// block them before dispatch.
	api.JSON("GET /api/secret", map[string]string{"secret": "nope"})
	api.Status("POST /api/public", http.StatusCreated)

	const bundle = `
		globalThis.__PB_SSR__ = {
			async fetch() {
				const okRes = await fetch('/api/public');
				const deniedSecret = await fetch('/api/secret').then(() => 'allowed', e => e.name);
				const deniedPost = await fetch('/api/public', { method: 'POST' }).then(() => 'allowed', e => e.name);
				return new Response(JSON.stringify({
					publicStatus: okRes.status,
					deniedSecret,
					deniedPost,
				}), {
					status: 200,
					headers: { 'content-type': 'application/json' },
				});
			},
		};
	`

	renderer := newTestRenderer(t, pbssr.Config{
		Runtime: runtime.Config{
			Bundle: runtime.BundleBytes("routes.cjs", []byte(bundle)),
		},
		Fetch: fetch.Config{
			Handler:    api,
			AllowFetch: mustAllowRoutes(t, "GET /api/public"),
		},
	})

	req := httptest.NewRequest(http.MethodGet, "https://app.example/", nil)
	res, err := renderer.Fetch(req, pbssr.FetchOptions{Origin: "https://app.example"})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	defer res.Body.Close()

	var result struct {
		PublicStatus int    `json:"publicStatus"`
		DeniedSecret string `json:"deniedSecret"`
		DeniedPost   string `json:"deniedPost"`
	}
	if err := json.NewDecoder(res.Body).Decode(&result); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if result.PublicStatus != 200 || result.DeniedSecret != "TypeError" || result.DeniedPost != "TypeError" {
		t.Fatalf("unexpected result: %+v", result)
	}

	api.AssertCalled("GET /api/public", 1)
	api.AssertNotCalled("GET /api/secret")
	api.AssertNotCalled("POST /api/public")
	api.AssertNoUnexpected()
}

// TestGojaOutboundTransportInjection demonstrates native fetch.Config.Transport
// injection with fetchtest.NewTransport (zero real network), preserving
// AllowOutboundFetch and failing deterministically on unmatched outbound URLs.
func TestGojaOutboundTransportInjection(t *testing.T) {
	t.Parallel()

	tr := fetchtest.NewTransport(t, fetchtest.WithAllowUnexpected())
	tr.JSON("GET https://api.cms.example/posts", []map[string]any{
		{"id": 1, "title": "From Fake Transport"},
	})

	const bundle = `
		globalThis.__PB_SSR__ = {
			async fetch() {
				const okRes = await fetch('https://api.cms.example/posts');
				const posts = await okRes.json();
				const deniedHost = await fetch('https://blocked.example/secret').then(() => 'allowed', e => e.name);
				const unmatched = await fetch('https://api.cms.example/unregistered?tok=SUPER_SECRET').then(() => 'allowed', e => String(e));
				return new Response(JSON.stringify({
					title: posts[0].title,
					deniedHost,
					unmatched,
				}), {
					status: 200,
					headers: { 'content-type': 'application/json' },
				});
			},
		};
	`

	renderer := newTestRenderer(t, pbssr.Config{
		Runtime: runtime.Config{
			Bundle: runtime.BundleBytes("outbound.cjs", []byte(bundle)),
		},
		Fetch: fetch.Config{
			Transport: tr,
			AllowOutboundFetch: func(r *http.Request) bool {
				return r.Method == http.MethodGet && r.URL.Scheme == "https" && r.URL.Host == "api.cms.example"
			},
		},
	})

	req := httptest.NewRequest(http.MethodGet, "https://app.example/", nil)
	res, err := renderer.Fetch(req, pbssr.FetchOptions{Origin: "https://app.example"})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	defer res.Body.Close()

	var result struct {
		Title      string `json:"title"`
		DeniedHost string `json:"deniedHost"`
		Unmatched  string `json:"unmatched"`
	}
	if err := json.NewDecoder(res.Body).Decode(&result); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if result.Title != "From Fake Transport" {
		t.Fatalf("title = %q, want From Fake Transport", result.Title)
	}
	if result.DeniedHost != "TypeError" {
		t.Fatalf("deniedHost = %q, want TypeError", result.DeniedHost)
	}
	if !strings.Contains(result.Unmatched, "fetchtest: unexpected request GET https://api.cms.example/unregistered?tok=[REDACTED]") {
		t.Fatalf("unmatched = %q, want redacted fetchtest unexpected request error", result.Unmatched)
	}

	tr.AssertCalled("GET https://api.cms.example/posts", 1)
	tr.AssertNotCalled("GET https://blocked.example/secret")
	unexp := tr.UnexpectedCalls()
	if len(unexp) != 1 {
		t.Fatalf("UnexpectedCalls = %d, want 1", len(unexp))
	}
	if strings.Contains(unexp[0].String(), "SUPER_SECRET") {
		t.Fatalf("unexpected call diagnostic leaked query secret: %q", unexp[0].String())
	}
}

// TestGojaCancellationAndConcurrentFetchBudgets verifies channel barriers
// against real Goja for request cancellation (both Go context and JS
// AbortController) and MaxConcurrentFetches budgets without time.Sleep.
func TestGojaCancellationAndConcurrentFetchBudgets(t *testing.T) {
	t.Parallel()

	t.Run("Go context cancellation unblocks barrier-gated subrequest", func(t *testing.T) {
		t.Parallel()

		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()

		barrier := fetchtest.NewBarrier()
		api := fetchtest.New(t)
		api.Text("GET /api/slow", "never").WithBarrier(barrier)

		renderer := newTestRenderer(t, pbssr.Config{
			Runtime: runtime.Config{
				Bundle: runtime.BundleBytes("cancel.cjs", []byte(`
					globalThis.__PB_SSR__ = {
						async fetch() {
							const res = await fetch('/api/slow');
							return new Response(await res.text());
						},
					};
				`)),
			},
			Fetch: fetch.Config{
				Handler:    api,
				AllowFetch: mustAllowRoutes(t, "GET /api/slow"),
			},
		})

		reqCtx, reqCancel := context.WithCancel(ctx)
		errCh := make(chan error, 1)
		go func() {
			req := httptest.NewRequest(http.MethodGet, "https://app.example/", nil).WithContext(reqCtx)
			res, err := renderer.Fetch(req, pbssr.FetchOptions{Origin: "https://app.example"})
			if res != nil {
				res.Body.Close()
			}
			errCh <- err
		}()

		if err := barrier.WaitStarted(ctx); err != nil {
			t.Fatalf("WaitStarted: %v", err)
		}
		reqCancel()
		if err := barrier.WaitCanceled(ctx); err != nil {
			t.Fatalf("WaitCanceled: %v", err)
		}
		if err := <-errCh; !errors.Is(err, context.Canceled) {
			t.Fatalf("Fetch err = %v, want context.Canceled", err)
		}
		api.AssertCalled("GET /api/slow", 1)
	})

	t.Run("JS AbortController cancels barrier-gated subrequest deterministically", func(t *testing.T) {
		t.Parallel()

		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()

		barrier := fetchtest.NewBarrier()
		api := fetchtest.New(t)
		api.Text("GET /api/slow", "never").WithBarrier(barrier)
		api.HandleFunc("GET /api/wait-started", func(w http.ResponseWriter, r *http.Request) {
			if err := barrier.WaitStarted(r.Context()); err != nil {
				http.Error(w, err.Error(), http.StatusRequestTimeout)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		})

		renderer := newTestRenderer(t, pbssr.Config{
			Runtime: runtime.Config{
				Bundle: runtime.BundleBytes("abort.cjs", []byte(`
					globalThis.__PB_SSR__ = {
						async fetch() {
							const ac = new AbortController();
							const slow = fetch('/api/slow', { signal: ac.signal });
							await fetch('/api/wait-started');
							ac.abort();
							try {
								await slow;
								return new Response('unexpected success', { status: 500 });
							} catch (e) {
								return new Response('aborted:' + String(e), { status: 200 });
							}
						},
					};
				`)),
			},
			Fetch: fetch.Config{
				Handler:    api,
				AllowFetch: mustAllowRoutes(t, "GET /api/slow", "GET /api/wait-started"),
			},
		})

		req := httptest.NewRequest(http.MethodGet, "https://app.example/", nil).WithContext(ctx)
		res, err := renderer.Fetch(req, pbssr.FetchOptions{Origin: "https://app.example"})
		if err != nil {
			t.Fatalf("Fetch: %v", err)
		}
		defer res.Body.Close()
		body, _ := io.ReadAll(res.Body)
		if res.StatusCode != http.StatusOK || !strings.HasPrefix(string(body), "aborted:") {
			t.Fatalf("got %d %q, want 200 aborted:...", res.StatusCode, string(body))
		}
		if err := barrier.WaitCanceled(ctx); err != nil {
			t.Fatalf("WaitCanceled: %v", err)
		}
		api.AssertCalled("GET /api/slow", 1)
		api.AssertCalled("GET /api/wait-started", 1)
	})

	t.Run("concurrent subrequests and MaxConcurrentFetches budget with Barrier", func(t *testing.T) {
		t.Parallel()

		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()

		barrier := fetchtest.NewBarrier()
		api := fetchtest.New(t)
		api.Text("GET /api/a", "A").WithBarrier(barrier)
		api.Text("GET /api/b", "B").WithBarrier(barrier)
		api.Text("GET /api/c", "C")

		renderer := newTestRenderer(t, pbssr.Config{
			Runtime: runtime.Config{
				Bundle: runtime.BundleBytes("concurrent.cjs", []byte(`
					globalThis.__PB_SSR__ = {
						async fetch() {
							const pA = fetch('/api/a').then(r => r.text());
							const pB = fetch('/api/b').then(r => r.text());
							let thirdErr = '';
							try {
								await fetch('/api/c');
							} catch (e) {
								thirdErr = String(e);
							}
							const [a, b] = await Promise.all([pA, pB]);
							return new Response(JSON.stringify({ a, b, thirdErr }), {
								status: 200,
								headers: { 'content-type': 'application/json' },
							});
						},
					};
				`)),
			},
			Fetch: fetch.Config{
				Handler:              api,
				AllowFetch:           mustAllowRoutes(t, "GET /api/a", "GET /api/b", "GET /api/c"),
				MaxConcurrentFetches: 2,
			},
		})

		type out struct {
			A        string `json:"a"`
			B        string `json:"b"`
			ThirdErr string `json:"thirdErr"`
		}
		resCh := make(chan out, 1)
		errCh := make(chan error, 1)

		go func() {
			req := httptest.NewRequest(http.MethodGet, "https://app.example/", nil).WithContext(ctx)
			res, err := renderer.Fetch(req, pbssr.FetchOptions{Origin: "https://app.example"})
			if err != nil {
				errCh <- err
				return
			}
			defer res.Body.Close()
			var got out
			if err := json.NewDecoder(res.Body).Decode(&got); err != nil {
				errCh <- err
				return
			}
			resCh <- got
		}()

		// Deterministically wait until both /api/a and /api/b are simultaneously
		// in-flight, then release them.
		if err := barrier.WaitInFlight(ctx, 2); err != nil {
			t.Fatalf("WaitInFlight(2): %v", err)
		}
		barrier.Release()

		select {
		case err := <-errCh:
			t.Fatalf("Fetch failed: %v", err)
		case got := <-resCh:
			if got.A != "A" || got.B != "B" {
				t.Fatalf("got A=%q B=%q, want A B", got.A, got.B)
			}
			if !strings.Contains(got.ThirdErr, "concurrent fetch limit") {
				t.Fatalf("thirdErr = %q, want concurrent fetch limit error", got.ThirdErr)
			}
		case <-ctx.Done():
			t.Fatalf("timed out waiting for render: %v", ctx.Err())
		}

		api.AssertCalled("GET /api/a", 1)
		api.AssertCalled("GET /api/b", 1)
		api.AssertNotCalled("GET /api/c")
		api.AssertNoUnexpected()
	})
}

func ExampleNew() {
	api := fetchtest.New(nil)
	api.JSON("GET /api/posts", []map[string]any{{"id": 1, "title": "Hello"}})

	rec := httptest.NewRecorder()
	api.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/posts", nil))
	fmt.Println(rec.Code, rec.Body.String(), api.Count("GET", "/api/posts"))
	// Output:
	// 200 [{"id":1,"title":"Hello"}] 1
}
