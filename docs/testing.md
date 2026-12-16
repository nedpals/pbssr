# Testing guide

Use this guide to pick the right test layer for a `pbssr` application, extension, or contribution. Each section is a task with a command or runnable example.

## Choose the test boundary

| What you want to verify | Run it with | What it does not cover |
| --- | --- | --- |
| Go handlers, SSR output, headers, cache behavior, and Fetch policy | `go test` with `net/http/httptest` and a prebuilt or in-memory bundle | Browser hydration, Vite dev middleware, real SMTP or provider delivery |
| SSR and email assertions in Go tests | `pbssrtest` and `emailtest` helpers over real Goja | Browser layout, interactive DOM behavior, mail delivery |
| Fetch routes, redirects, credentials, budgets, cancellation, and cache hits | `fetch/fetchtest` fixtures plus real renderer or runtime tests | Live network services and upstream behavior |
| Custom Go modules and native imports | `runtime/runtimetest` and `go test -race` | Production HTTP wiring and permission review |
| JavaScript document, hydration, React, and email helpers | Vitest, with jsdom when DOM APIs are needed | Goja compatibility of bundled server code |
| Compiled SSR and library bundles | `pbssr-check -dir ./dist` | Browser hydration, CSS rendering, and live delivery |
| Hydration, forms, service workers, and browser interactions | Playwright or another browser runner against the built bundle or dev server | Go handler policy and Goja syntax limits unless both are covered |
| Real network delivery (SMTP, Resend, PocketBase mailer) | Fake client or fake transport tests in Go, plus a separate integration environment | Rendering correctness when isolated from the sender |

Go tests run against prebuilt bundles with no Node process, browser, Vite server, or listening socket started by the helper packages. Build frontend bundles first, or use in-memory `fstest.MapFS` / `BundleBytes` fixtures for fast tests. Keep real delivery tests outside the default suite; the [email delivery examples](../examples/email-delivery/README.md) show offline transport tests.

The repository's own fixtures use Playwright for browser hydration checks. `pbssr-check` runs the compiled bundle in real Goja, and the browser suite covers client behavior that Goja cannot exercise.

## Build bundles separately from Go tests

The helper packages read the same prebuilt bundle layout that production uses:

1. **Vite app build:** run your frontend build, such as `pnpm run build`. The output contains `dist/client/index.html`, `dist/server/ssr/entry-server.cjs`, and `dist/server/ssr/pbssr-manifest.json`. Embed the tree with `//go:embed all:web/dist` or read it with `os.DirFS`.
2. **Email build:** `pbssr({ email: true })` writes `dist/server/email/entry-email.cjs` and `dist/server/email/pbssr-manifest.json` (no `index.html` required). Build it before running Go email tests or starting the Go binary.
3. **Library build:** `pbssr({ library: { ... } })` writes `dist/server/library/entry-library.cjs` and a `kind: "library"` manifest at `dist/server/library/pbssr-manifest.json` with no template or client assets.
4. **In-memory fixtures:** tests that only need Goja behavior can use `runtime.BundleBytes`, `runtimetest.BundleSource`, `pbssrtest.SiteFS`, `pbssrtest.MapFS`, `emailtest.MapFS`, or `fetchtest` fixtures. These skip Node and Vite during `go test`.

Build output is private under `dist/server/`. Do not serve it from a static directory. In a repository check, set `PBSSR_REQUIRE_FIXTURES=1` when missing frontend builds should fail instead of causing skips.

```sh
# Build the frontend once, then run Go tests against the built output.
cd web && pnpm run build && cd ..
go test -race ./...
```

## Go application tests with `testing` and `httptest`

A plain Go test can construct a real `*pbssr.Site` or `*pbssr.Renderer`, send requests with `httptest.NewRequest` and `httptest.NewRecorder`, and inspect the response. This example uses an in-memory split build so it runs without Node or a build directory.

```go
package site_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/nedpals/playground/pbssr"
)

const testManifest = `{
  "version": 2,
  "kind": "ssr",
  "clientDir": "client",
  "entry": "server/ssr/entry-server.cjs",
  "global": "__PB_SSR__",
  "template": "client/index.html"
}`

const testIndex = `<!doctype html><html><head><title>Shell</title></head><body><div id="root"></div></body></html>`

const testBundle = `
globalThis.__PB_SSR__ = {
  fetch(req, ctx) {
    const html = ctx.template.replace(
      '<div id="root"></div>',
      '<div id="root"><h1>Hello from Goja</h1></div>'
    );
    return new Response(html, {
      headers: { 'content-type': 'text/html; charset=utf-8' },
    });
  },
};
`

func TestSiteRendersPage(t *testing.T) {
	files := fstest.MapFS{
		"client/index.html":          {Data: []byte(testIndex)},
		"server/ssr/entry-server.cjs":    {Data: []byte(testBundle)},
		"server/ssr/pbssr-manifest.json": {Data: []byte(testManifest)},
	}

	site, err := pbssr.NewSite(pbssr.SiteConfig{
		PublicFS: files,
		Origin:   "https://example.test",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = site.Close() }()

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "https://example.test/", nil)
	site.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "<h1>Hello from Goja</h1>") {
		t.Fatalf("missing rendered heading: %s", rec.Body.String())
	}
}
```

Use `httptest.NewRequest` with a real path and host for route tests, and call `pbssr.NewSite` with the same middleware chain your server uses. For testing one SSR route inside an existing mux, wrap a `*pbssr.Renderer` with `pbssr.Handler` and send the request to that handler. Use `pbssr.New` directly when you want to test only `Renderer.Fetch` or `ServeFetch`.

## SSR helpers (`pbssrtest`)

The optional `github.com/nedpals/playground/pbssr/pbssrtest` package wraps real `*pbssr.Site`, `*pbssr.Renderer`, and `*pbssr.ResponseCache` values with `testing.TB` cleanup, validation, HTML inspection, observer wiring, and explicit fresh versus pooled scenario checks. It never replaces Goja or relaxes production privacy defaults.

Use `pbssrtest.SiteFS(indexHTML, entryServerJS)` for a minimal split build, `pbssrtest.MapFS` for arbitrary files, and `pbssrtest.SiteFS` overlays for extra assets or manifests. `NewSite`, `NewRenderer`, `NewCache`, `NewObserver`, `Context`, `ContextWithTimeout`, `ValidateSite`, `ValidateRenderer`, and `WarmupRenderer` register cleanup and fail the test on validation errors.

The inspection helpers parse HTML with `golang.org/x/net/html`:

| Helper | Use |
| --- | --- |
| `RequireStatus`, `RequireHeader`, `RequireHeaderContains`, `RequirePrivateHeaders` | Check status and response headers, including `Cache-Control: private, no-store` for private renders |
| `ExtractTitle`, `RequireTitle` | Parse the first `<title>` |
| `ExtractMeta`, `MetaContent`, `RequireMeta` | Read `<meta>` tags by name or property |
| `ExtractBootstrapRaw`, `UnmarshalBootstrap`, `Bootstrap[T]`, `RequireNoBootstrap` | Read or validate the `application/json` bootstrap script |
| `ReadBody` | Read and close an `*http.Response` body |
| `RunRendererScenarios`, `PublicScenarios`, `ScenarioFresh` | Exercise explicit SSR VM lifecycle modes |

For a real route with cache and observer checks:

```go
package site_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nedpals/playground/pbssr"
	"github.com/nedpals/playground/pbssr/fetch"
	"github.com/nedpals/playground/pbssr/pbssrtest"
)

const newsletterTemplate = `<!doctype html>
<html>
<head><title>Newsletter</title></head>
<body><div id="root"></div></body>
</html>`

const newsletterBundle = `
globalThis.__PB_SSR__ = {
  async fetch(req) {
    const slug = new URL(req.url).pathname.split('/').pop();
    const res = await fetch('/api/issues/' + slug);
    const issue = await res.json();
    const html = '<!doctype html><html><head><title>' + issue.title + '</title>' +
      '<meta name="description" content="' + issue.summary + '"></head>' +
      '<body><div id="root"><h1>' + issue.title + '</h1></div>' +
      '<script id="__PB_SSR_DATA__" type="application/json">' +
      JSON.stringify({ slug: issue.slug }) + '</script></body></html>';
    return new Response(html, {
      headers: {
        'content-type': 'text/html; charset=utf-8',
        'cache-control': 'public, max-age=60',
      },
    });
  },
};
`

func TestPublicNewsletterCacheWithHelpers(t *testing.T) {
	var loaderCalls atomic.Int32
	api := http.NewServeMux()
	api.HandleFunc("GET /api/issues/{slug}", func(w http.ResponseWriter, r *http.Request) {
		loaderCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{
			"slug":    r.PathValue("slug"),
			"title":   "Issue #1",
			"summary": "Fixtures and cache checks",
		})
	})

	allow, err := fetch.AllowRoutes("GET /api/issues/{slug}")
	if err != nil {
		t.Fatal(err)
	}

	cfg, obs := pbssrtest.WithSiteObserver(pbssr.SiteConfig{
		PublicFS: pbssrtest.SiteFS(newsletterTemplate, newsletterBundle),
		Origin:   "https://example.test",
		Handler:  api,
		Cache:    &pbssr.CacheConfig{TTL: time.Minute},
		Renderer: pbssr.Config{Fetch: fetch.Config{AllowFetch: allow}},
		Options: func(*http.Request) (pbssr.FetchOptions, error) {
			return pbssr.FetchOptions{Policy: pbssr.RenderPolicy{Visibility: pbssr.Public}}, nil
		},
	})
	site := pbssrtest.NewSite(t, cfg)

	rec := httptest.NewRecorder()
	site.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "https://example.test/newsletter/issue-1", nil))

	pbssrtest.RequireStatus(t, rec.Code, http.StatusOK)
	pbssrtest.RequireTitle(t, rec.Body.String(), "Issue #1")
	pbssrtest.RequireMeta(t, rec.Body.String(), "description", "Fixtures and cache checks")
	data := pbssrtest.Bootstrap[map[string]string](t, rec.Body.String(), "")
	if data["slug"] != "issue-1" {
		t.Fatalf("bootstrap slug = %q, want issue-1", data["slug"])
	}
	if got := loaderCalls.Load(); got != 1 {
		t.Fatalf("loader calls after miss = %d, want 1", got)
	}

	recHit := httptest.NewRecorder()
	site.ServeHTTP(recHit, httptest.NewRequest(http.MethodGet, "https://example.test/newsletter/issue-1", nil))
	pbssrtest.RequireStatus(t, recHit.Code, http.StatusOK)
	if got := loaderCalls.Load(); got != 1 {
		t.Fatalf("loader calls after hit = %d, want 1", got)
	}
	if !obs.Has(pbssr.EventCacheDecision, "miss", "not_found") || !obs.Has(pbssr.EventCacheDecision, "hit", "fresh") {
		t.Fatalf("expected cache miss and hit events: %+v", obs.Events())
	}
}
```

`WithSiteObserver` and `WithRendererObserver` attach a thread-safe observer to the renderer, runtime, Fetch, and cache without replacing existing observers. `obs.Events()`, `obs.Has`, and `obs.Count` inspect the structured decisions described in [structured decision observer](../DOCS.md#structured-decision-observer).

For a private route, assert `pbssrtest.RequirePrivateHeaders(t, rec.Header())` and verify that credentials, sensitive paths, unclassified context, and restrictive host headers bypass shared cache. `pbssrtest.RunRendererScenarios` creates an isolated renderer for each requested lifecycle mode. Pass `[]pbssrtest.Scenario{pbssrtest.ScenarioFresh}` for sensitive workloads and `pbssrtest.PublicScenarios()` only for an audited pure public workload:

```go
package site_test

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/nedpals/playground/pbssr"
	"github.com/nedpals/playground/pbssr/pbssrtest"
	"github.com/nedpals/playground/pbssr/runtime"
)

func TestRendererScenarios(t *testing.T) {
	cfg := pbssr.Config{
		Runtime: runtime.Config{
			Bundle: runtime.BundleBytes("scenario.cjs", []byte(`
globalThis.__PB_SSR__ = {
  fetch() {
    return new Response('<p>ok</p>', {
      headers: { 'content-type': 'text/html; charset=utf-8' },
    });
  },
};
`)),
		},
	}

	pbssrtest.RunRendererScenarios(t, cfg, []pbssrtest.Scenario{
		pbssrtest.ScenarioFresh,
		pbssrtest.ScenarioPooled,
	}, func(ctx context.Context, r *pbssr.Renderer, opts pbssr.FetchOptions) error {
		req := httptest.NewRequest(http.MethodGet, "https://example.test/", nil).WithContext(ctx)
		res, err := r.Fetch(req, opts)
		if err != nil {
			return err
		}
		defer res.Body.Close()
		if res.StatusCode != http.StatusOK {
			return fmt.Errorf("status = %d", res.StatusCode)
		}
		_, err = io.Copy(io.Discard, res.Body)
		return err
	})
}
```

`ScenarioFresh` verifies a fresh VM per render and no idle VM left behind. `ScenarioPooled` verifies reuse on a `PoolSize=1` renderer. `ScenarioWarm` and `ScenarioCold` cover warmup and publication, and `ScenarioConcurrent` releases barrier-synchronized renders. Use `pbssrtest.StatsDelta` with `r.Stats()` when you need explicit counters.

## Fetch helpers (`fetch/fetchtest`)

The optional `github.com/nedpals/playground/pbssr/fetch/fetchtest` package provides strict `http.Handler` and `http.RoundTripper` fixtures with request recording. `fetchtest.New(tb)` returns a `*fetchtest.Handler` for in-process `fetch()` dispatch or `httptest.NewServer`. `fetchtest.NewTransport(tb)` returns a `*fetchtest.Transport` for outbound `fetch.Config.Transport` injection. Both keep production `AllowFetch`, `AllowOutboundFetch`, and `AllowJSCredentials` checks in place.

Unmatched requests never reach the network. By default the handler writes `501 Not Implemented`, the transport returns `*fetchtest.UnexpectedRequestError` wrapping `fetchtest.ErrUnexpectedRequest`, and `tb.Cleanup` fails the test on the test goroutine. Neither seam calls `testing.TB` from worker goroutines. Use `fetchtest.WithAllowUnexpected()` only when a test intentionally exercises an unmatched request. Captured bodies are bounded to `DefaultMaxRecordedBodyBytes` (64 KiB), and default diagnostics redact credentials, URL userinfo, and query values; explicit tests can inspect `call.Headers`.

Register fixtures with `JSON`, `Text`, `Bytes`, `Status`, `Respond`, `Handle`, `HandleFunc`, `Match`, or `MatchFunc`. `LoadJSON`, `LoadFS`, `LoadFile`, and `ParseFixtures` accept the same `{ "status", "headers", "body" }` fixture schema as `pbssr-check`. Matching is strict on method, path, and query string; `WithPathFallback()` enables `pbssr-check`-style query fallback. Snapshot and assertion methods include `Calls`, `UnexpectedCalls`, `Count`, `CountPattern`, `AssertCalled`, `AssertNotCalled`, `AssertNoUnexpected`, and `Reset`.

```go
package fetchtest_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/nedpals/playground/pbssr"
	"github.com/nedpals/playground/pbssr/fetch"
	"github.com/nedpals/playground/pbssr/fetch/fetchtest"
	"github.com/nedpals/playground/pbssr/pbssrtest"
	"github.com/nedpals/playground/pbssr/runtime"
)

const postsBundle = `
globalThis.__PB_SSR__ = {
  async fetch() {
    const res = await fetch('/api/posts');
    const posts = await res.json();
    return new Response('<h1>' + posts[0].title + '</h1>', {
      headers: { 'content-type': 'text/html; charset=utf-8' },
    });
  },
};
`

func TestInProcessFetchFixture(t *testing.T) {
	api := fetchtest.New(t)
	api.JSON("GET /api/posts", []map[string]string{
		{"id": "1", "title": "Fixture post"},
	})

	allow, err := fetch.AllowRoutes("GET /api/posts")
	if err != nil {
		t.Fatal(err)
	}
	renderer := pbssrtest.NewRenderer(t, pbssr.Config{
		Runtime: runtime.Config{
			Bundle: runtime.BundleBytes("posts.cjs", []byte(postsBundle)),
		},
		Fetch: fetch.Config{Handler: api, AllowFetch: allow},
	})

	handler := pbssr.Handler(renderer, pbssr.HandlerOptions{Origin: "https://app.test"})
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "https://app.test/posts", nil))

	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "<h1>Fixture post</h1>") {
		t.Fatalf("response = %d %q", rec.Code, rec.Body.String())
	}
	api.AssertCalled("GET /api/posts", 1)
	api.AssertNotCalled("POST /api/posts")
	api.AssertNoUnexpected()
}

func TestOutboundFetchFixture(t *testing.T) {
	outbound := fetchtest.NewTransport(t)
	outbound.JSON("GET https://api.cms.test/posts", []map[string]string{
		{"title": "From fake transport"},
	})

	allowOutbound := func(req *http.Request) bool {
		return req.Method == http.MethodGet && req.URL.Scheme == "https" && req.URL.Host == "api.cms.test"
	}
	renderer := pbssrtest.NewRenderer(t, pbssr.Config{
		Runtime: runtime.Config{
			Bundle: runtime.BundleBytes("outbound.cjs", []byte(`
globalThis.__PB_SSR__ = {
  async fetch() {
    const res = await fetch('https://api.cms.test/posts');
    const posts = await res.json();
    return new Response(posts[0].title, {
      headers: { 'content-type': 'text/plain; charset=utf-8' },
    });
  },
};
`)),
		},
		Fetch: fetch.Config{
			Transport:          outbound,
			AllowOutboundFetch: allowOutbound,
		},
	})

	req := httptest.NewRequest(http.MethodGet, "https://app.test/", nil)
	res, err := renderer.Fetch(req, pbssr.FetchOptions{Origin: "https://app.test"})
	if err != nil {
		t.Fatal(err)
	}
	body := pbssrtest.ReadBody(t, res)
	if body != "From fake transport" {
		t.Fatalf("body = %q, want From fake transport", body)
	}
	outbound.AssertCalled("GET https://api.cms.test/posts", 1)
	outbound.AssertNoUnexpected()
}
```

Use `fetchtest.NewBarrier()` with `.WithBarrier(barrier)` on a route to coordinate concurrent requests, cache coalescing, `AbortController`, and cancellation with `WaitStarted`, `WaitArrivals`, `WaitInFlight`, `WaitCanceled`, `ReleaseOne`, and `Release`. These barriers remove the need for `time.Sleep` in concurrency tests. See [Fetch testing](../DOCS.md#testing-fetch-with-deterministic-fixtures-fetchfetchtest) for the full API.

## Email helpers

The optional `github.com/nedpals/playground/pbssr/email/emailtest` package runs real `email.Renderer` bundles in fresh Goja VMs and inspects transport-independent `email.Message` values. It never sends mail and never requires Node, SMTP, a provider SDK, or a listening socket. Use `emailtest.New(tb, email.Config{...})` for cleanup and validation, `RequireTemplates` for required template names, `Render[P]` or `RenderByName` for rendering, and `RequireParts`, `RequireSubject`, `RequireLink`, `Links`, `RequireEscaped`, and `RequireNoUnescaped` for assertions.

```go
package emailtest_test

import (
	"testing"

	"github.com/nedpals/playground/pbssr/email"
	"github.com/nedpals/playground/pbssr/email/emailtest"
)

type welcomeProps struct {
	Name string `json:"name"`
}

const welcomeEmailBundle = `
globalThis.__PB_EMAIL__ = {
  render(name, props) {
    if (name !== 'welcome') {
      throw Object.assign(new Error('unknown template'), { code: 'PBSSR_EMAIL_TEMPLATE_NOT_FOUND' });
    }
    const displayName = props && props.name ? String(props.name) : 'friend';
    const escaped = displayName.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;');
    return {
      html: '<h1>Hello ' + escaped + '</h1><p><a href="https://example.test/start">Start</a></p>',
      text: 'Hello ' + displayName + '\nhttps://example.test/start',
      subject: 'Welcome ' + displayName,
    };
  },
  list() {
    return [{ name: 'welcome' }];
  },
};
`

func TestWelcomeEmailWithHelpers(t *testing.T) {
	r := emailtest.New(t, email.Config{
		FS: emailtest.MapFS(map[string]string{
			"server/email/entry-email.cjs": welcomeEmailBundle,
		}),
	})
	tpl := email.NewTemplate[welcomeProps]("welcome")
	emailtest.RequireTemplates(t, r, tpl.Name)

	msg := emailtest.Render(t, r, tpl, welcomeProps{Name: "Ada <Admin>"})
	emailtest.RequireParts(t, msg)
	emailtest.RequireSubject(t, msg, "Welcome Ada <Admin>")
	emailtest.RequireLink(t, msg, "https://example.test/start")
	emailtest.RequireEscaped(t, msg.HTML, "Ada <Admin>")
	emailtest.RequireNoUnescaped(t, msg.HTML, "<Admin>")
}
```

For a production-style test, pass `email.Config{Dir: "./web/dist"}` or `email.Config{FS: distFS}` instead of an inline bundle. Renderer errors prevent delivery, and a delivery error should propagate without rendering a second time. Keep delivery tests separate from `emailtest`: use a fake sender interface, PocketBase's `tests.TestApp` fake mailer, or a fake `http.RoundTripper` as shown in the [email delivery examples](../examples/email-delivery/README.md). See the [email guide](email.md) for `Template[P]`, `ValidateTemplates`, subject fallback, and pinned stdlib MIME, `go-mail`, PocketBase, and Resend recipes.

`email.Template[P]` and `emailtest.Render[P]` constrain Go props at compile time. They do not validate arbitrary TypeScript runtime prop schemas inside the compiled bundle; add explicit checks in the template or a Go-side contract when needed.

## Runtime and native extension tests (`runtime/runtimetest`)

The optional `github.com/nedpals/playground/pbssr/runtime/runtimetest` package tests `runtime.Runtime` bundles, snippets, and custom `runtime.Module` extensions against real Goja VMs without HTTP, Node, or a browser. `runtimetest.New(tb, cfg)` registers deterministic shutdown cleanup and preserves production defaults. Use `BundleSource` or `SnippetBundle` for inline JavaScript, `Eval[T]` / `EvalBytes` / `Exec` for explicit async snippets, `CallFresh` / `CallPooled` / `InvokeFresh` / `InvokePooled` / `CallBytesFresh` / `CallBytesPooled` for bundle entrypoints, `Gate` and `RunConcurrent` for barrier-controlled concurrency, and `WithObserver` with `StatsDelta` for public lifecycle checks.

Choose fresh versus pooled deliberately:

- `CallFresh`, `InvokeFresh`, `CallBytesFresh`, `Eval`, `Exec`, and `ScenarioFresh` use a single-use VM. Use them for sensitive, authenticated, or tenant-scoped workloads and for testing `OnDispose`.
- `CallPooled`, `InvokePooled`, `CallBytesPooled`, `ScenarioCold`, `ScenarioWarm`, `ScenarioReused`, and `ScenarioConcurrent` reuse VMs. Use them only for audited stateless workloads and for checking `OnReset`, global cleanup, warmup, and recycling. Go stores shared by a module remain shared across both modes.
- `runtimetest.RunScenarios(t, cfg, scenarios, workload)` runs the requested modes and checks `Stats` and observer events. Pass `runtimetest.AllScenarios()` for a pure workload or `[]runtimetest.Scenario{runtimetest.ScenarioFresh}` for sensitive work.

```go
package runtimetest_test

import (
	"strings"
	"sync/atomic"
	"testing"

	"github.com/nedpals/playground/pbssr/runtime"
	"github.com/nedpals/playground/pbssr/runtime/runtimetest"
)

func TestGreetingExtension(t *testing.T) {
	var disposed atomic.Int32
	rt := runtimetest.New(t, runtime.Config{
		Bundle: runtimetest.BundleSource("greeting.cjs", `
			globalThis.__PB_SSR__ = {
				async greet(name) { return hostGreet(name); },
			};
		`),
		Modules: []runtime.Module{
			runtime.ModuleFunc(func(v *runtime.VM) error {
				v.OnDispose(func() { disposed.Add(1) })
				return v.Goja().Set("hostGreet", func(name string) string {
					return "Hello, " + name
				})
			}),
		},
	})

	ctx := runtimetest.Context(t)
	got, err := runtimetest.CallFresh[string](rt, ctx, "greet", "Ada")
	if err != nil {
		t.Fatal(err)
	}
	if got != "Hello, Ada" {
		t.Fatalf("got %q, want Hello, Ada", got)
	}
	if !strings.Contains(got, "Ada") {
		t.Fatalf("unexpected greeting %q", got)
	}
	if disposed.Load() < 1 {
		t.Fatalf("OnDispose calls = %d, want at least 1", disposed.Load())
	}

	out, err := runtimetest.Eval[string](t, nil, runtime.Config{
		Modules: []runtime.Module{
			runtime.ModuleFunc(func(v *runtime.VM) error {
				return v.Goja().Set("hostGreet", func(name string) string { return "Hi, " + name })
			}),
		},
	}, `return await hostGreet("Goja");`)
	if err != nil {
		t.Fatal(err)
	}
	if out != "Hi, Goja" {
		t.Fatalf("eval result = %q", out)
	}
}
```

Async extensions must use `VM.DispatchAsync` and never touch the `*goja.Runtime`, `*runtime.VM`, or `goja.Value` from a worker goroutine. Follow the single-owner threading rules, register `OnDispose` as soon as a resource is acquired, and test cancellation with barriers rather than sleeps. The standalone [extension examples](../examples/extensions/README.md) include synchronous, asynchronous, and named native import modules with `runtimetest` tests. The [extension guide](extensions.md) documents module composition, lifecycle hooks, async admission, native privileges, and `pbssr/nodejs` `NativeModules` testing.

## Frontend developers

### Vitest unit tests

Vitest tests JavaScript helpers in Node. Use the `jsdom` environment for `pbssr/client` DOM mounting and `pbssr/react` hydration tests; keep server document and email helper tests in Node unless they read DOM APIs. The repository's private `js-test/` workspace runs its Vitest suite with `pnpm test` from `pbssr/` and tests document assembly, bootstrap escaping, React hydration, email rendering, and Vite plugin builds.

A consumer Vitest test for the server document helper and client mount seam:

```ts
// src/document.test.ts
// @vitest-environment jsdom
import { afterEach, describe, expect, it } from 'vitest';
import { renderDocument } from 'pbssr/server';
import { mountDocument } from 'pbssr/client';

afterEach(() => {
  document.head.innerHTML = '';
  document.body.innerHTML = '';
});

describe('document helpers', () => {
  it('assembles SSR markup and hydrates the root', async () => {
    const response = renderDocument(
      '<!doctype html><html><head><!--pbssr-head--></head><body><div id="root"></div></body></html>',
      {
        html: '<p>Ready</p>',
        headHtml: '<title>Ready</title>',
        bootstrap: { ready: true },
      },
    );
    const html = await response.text();
    expect(html).toContain('<title>Ready</title>');
    expect(html).toContain('id="__PB_SSR_DATA__"');

    document.body.innerHTML =
      '<div id="root"><p>Ready</p></div><script id="__PB_SSR_DATA__" type="application/json">{"ready":true}</script>';
    const mode = await mountDocument({
      parse: (raw) => JSON.parse(raw) as { ready: boolean },
      hydrate: (root, state) => {
        expect(root.textContent).toBe('Ready');
        expect(state.ready).toBe(true);
        return 'hydrated' as const;
      },
      render: () => 'client' as const,
    });
    expect(mode).toBe('hydrated');
  });
});
```

Vitest runs the document helper and client mount code in Node or jsdom, not in Goja. Use it for fast unit coverage of `pbssr/server`, `pbssr/client`, `pbssr/react`, `pbssr/react-server`, `pbssr/email`, and Vite plugin configuration. Vite plugin tests can call Vite's `build` API and then run `pbssr-check` as the repository's `js-test/vite.test.ts` does. Browser tests remain necessary for layout, real CSS, form submissions, service workers, and hydration mismatches.

### Bundle smoke tests with `pbssr-check`

`pbssr-check` is the Go CLI that executes a built bundle in real Goja. Run it after `vite build` and before deployment or in CI. From `pbssr/` in this repository:

```sh
# Full render using the manifest and an in-process fixture:
go run ./cmd/pbssr-check -dir ../myapp/web/dist \
  -url https://example.com/ -fixture ../myapp/fixtures.json

# Validate manifest, template, bundle initialization, and callable entry without rendering:
go run ./cmd/pbssr-check -dir ../myapp/web/dist -compile-only

# Library bundle from pbssr({ library: ... }): no -url accepted.
go run ./cmd/pbssr-check -dir ../myapp/lib/dist -target library
```

A fixture JSON file maps routes to responses. `pbssr-check` allows only `GET` and `HEAD` fixture requests and denies outbound Fetch:

```json
{
  "/api/hello": {
    "status": 200,
    "headers": { "Content-Type": "application/json" },
    "body": { "message": "Hello from fixture" }
  }
}
```

Fixture keys for `pbssr-check` are exact request URIs or paths. A string `body` is served as raw UTF-8 bytes. Any other JSON body is served as trimmed JSON and defaults `Content-Type` to `application/json` when no header is set. Lookup tries the exact request URI first and then the path, so `"/api/hello"` also covers a request with a query string. `fetchtest` reads the same file schema, adds method-qualified patterns such as `"GET /api/hello"` and `"POST /api/posts"`, and matches path and query strictly by default.

Useful flags:

- `-dir` reads a per-target manifest (`server/ssr/pbssr-manifest.json`, `server/email/pbssr-manifest.json`, or `server/library/pbssr-manifest.json`) using `-target ssr|email|library` (or auto-detects a single target / prefers SSR in a co-hosted build) and uses the manifest's effective generation entry, template, global, and per-target capability requirements. Without `-dir`, pass `-bundle` and optionally `-template`; the default SSR bundle path is `dist/server/ssr/entry-server.cjs`. The CLI accepts SSR, `"kind": "email"`, and `"kind": "library"` manifests; mismatched target kinds are rejected with a `manifest:` error. Library and email manifests reject `-url`.
- `-url` sets one or more GET URLs. Repeat the flag or comma-separate values; the default is `http://127.0.0.1/`. Library manifests reject `-url`.
- `-fixture` loads a JSON fixture map for permitted in-process `GET` and `HEAD` subrequests. The CLI disables outbound Fetch when a fixture handler is set.
- `-status` sets the expected status code (default `200`); `-timeout` sets the maximum render duration (default `3s`).
- `-compile-only` validates the manifest and initializes the bundle and manifest capabilities without rendering a URL.
- `-bundle` and `-template` override the resolved paths for custom layouts.

`pbssr-check` prints `PASS: Goja rendered HTTP 200 (...)` on success, or a stage-labeled error (`manifest:`, `bundle:`, `fixture:`, `render:`, `status:`) and exits non-zero. It forwards console warnings and errors, reports partially supported manifest capabilities as `[capability.partial]`, and maps JS stack frames through the private source map when available. It does not run a browser, start Vite dev, test real mail delivery, or replace application Go tests. Use [frameworks browser fixtures](../examples/ssr-fixtures/document_browser_test.go) or Playwright for hydration checks.

## Testing execution-scoped timers

Timer tests use two layers; scheduler advancement uses the deterministic clock seam, while small real-clock checks only verify production integration:

- **Deterministic scheduler clock (`runtime/timers_clock_test.go`):** An internal test-only seam implements `timerClock` (`now() time.Time` / `newTimer(d time.Duration)`) and drives the single reusable Go deadline timer. There is no public clock API on `runtime.Config` or `VM`. These tests cover positive-delay `setTimeout`, equal-deadline insertion order, delay conversion/clamping, callback arguments, clearing and interval capacity, self-clearing/rescheduling intervals, no catch-up bursts, cumulative `MaxTimerTicks` / `ErrTimerTickLimit`, `MaxPendingTimers` across timer kinds, timer/host-completion multiplexing, init/warmup/validation/reload/shutdown/cancellation cleanup, pooled reuse, `AbortSignal.timeout`, and stream pulls/cancellation.
- **Small real-clock integration (`runtime/timers_test.go`, `fetch/fetch_test.go`, `asynccontext/asynccontext_test.go`, `timers_test.go`):** Short positive delays (a few milliseconds to a couple hundred milliseconds, bounded by context timeouts) verify the production `time.Timer` path, `AbortSignal.timeout(ms)` aborting an in-flight Fetch subrequest, normal Fetch completion discarding the timeout, AsyncLocalStorage propagation across delayed timers/intervals and independent Promise branches, and streamed responses consumed through `renderer.Fetch`/`ServeFetch`. Prefer `errors.Is(err, runtime.ErrTimerTickLimit)` and barrier/channel synchronization over elapsed-time assertions.
- **Benchmarks:** `go test -run '^$' -bench=Timer -benchmem ./runtime` measures the synchronous fast path, zero-delay timers, a 1 ms positive-delay timer, and a `DispatchAsync` host completion. Compare with the root render benchmarks when changing the scheduler fast path.

Timer callbacks must execute only on the owning Goja goroutine. Do not add per-timer goroutines, Node `ref`/`unref` handle APIs, detached JS tasks/`waitUntil`, or a persistent event loop to extension tests.

## Security reviewers

Security checks combine policy unit tests, real-Goja integration tests, race detection, and fuzzing. From `pbssr/`:

```sh
# Core module, optional adapters, and runnable examples:
for module in . nodejs pocketbase examples/vanilla examples/extensions examples/email-delivery; do
  (cd "$module" && go vet ./... && go test -race -count=1 ./...)
done

# Fuzz targets with two workers per target (default duration 3s):
./scripts/fuzz.sh 3s

# Full local check including built Vite fixtures and the React/Vite build:
./scripts/check.sh
```

The default `go test -race ./...` suite includes the policy tests and their seeds; `scripts/fuzz.sh` runs the ten fuzz targets:

```text
FuzzLoadBuildManifestRawJSON    FuzzLoadSSRManifestPaths
FuzzSiteMountPaths              FuzzCopyPageHeaders
FuzzCacheKeyAndPartition        FuzzNormalizeFetchURL
FuzzExtractHeadersAndBody       FuzzURLResolution
FuzzParseAndStringifyJSON       FuzzNativeArgConversion
```

Useful test groups when reviewing a change:

- Request privacy, VM choice, cache bypass, and host header precedence: `privacy_test.go`, `security_test.go`, `cache_privacy_test.go`, `origin_test.go`.
- Cache sharing, coalescing, invalidation, revision changes, and stale responses: `cache_test.go`, `cache_revision_test.go`, `cache_state_test.go`.
- Fetch authorization, canonical targets, outbound address checks, and credentials: `fetch/authorization_test.go`, `fetch/outbound_test.go`, `fetch/routes_test.go`, `fetch/budget_test.go`.
- VM ownership, shutdown, retirement, async context, timers, and cancellation: `runtime/shutdown_test.go`, `runtime/retirement_test.go`, `runtime/async_test.go`, `runtime/asynccontext_test.go`, `runtime/timers_test.go`, `runtime/timers_clock_test.go`, `runtime/timers_bench_test.go`, `fetch/fetch_test.go` (`AbortSignal.timeout` races), `asynccontext/asynccontext_test.go`, and `timers_test.go` (stream timers/cancellation).
- Response headers, static containment, fallback, and redaction: `response_headers_test.go`, `client_root_test.go`, `effective_config_test.go`, `pocketbase/redaction_test.go`.

Write deterministic tests for new policy behavior. Use `pbssrtest.WithSiteObserver` / `WithRendererObserver` to assert isolation and cache decisions, `fetchtest.NewBarrier` to hold concurrent requests and cancellation without sleeps, and `runtimetest.Gate` / `RunConcurrent` for extension workers. Assert that denied routes never reach a fixture handler, that default diagnostics redact credentials and query values, and that private renders return `Cache-Control: private, no-store`.

The [security model](security-model.md) and [application security guide](security.md) define the current trust boundaries. The [security traceability matrix](security-traceability.md) maps the invariant tests to files, release blockers and open maintainer questions. PBSSR runs trusted application bundles and extensions in the Go process. A fresh VM separates JavaScript state for one execution, while Go memory, native modules, and application services remain shared. Do not treat `pbssr` testing helpers, pooled VMs, or `AsyncLocalStorage` as a boundary for untrusted code or as a hard per-VM heap limit. See [SECURITY.md](../SECURITY.md) for the current disclosure and reporting status.

For browser output review, the standalone document fixture and the Svelte 5/Solid 1 fixture can exercise Chromium with Playwright when dependencies are installed. The Solid fixture includes sync, async (`renderToStringAsync` with a positive-delay resource loader), and streaming (`renderToStream`) routes covered by `TestSolidAsyncSSRInGoja`, `TestSolidStreamingSSRInGoja`, and the browser `TestSvelteSolidBrowser` cases. Follow [CONTRIBUTING.md](../CONTRIBUTING.md#running-checks) for the exact commands and fixture build steps.

## Contributors

Repository checks run from a checkout with Go 1.27+, Node 24, and pnpm 11.9.0. Supported toolchain versions and fixture versions are listed in [COMPATIBILITY.md](../COMPATIBILITY.md).

```sh
# Full local gate: Go vet and race tests for all modules, npm build/tests,
# required SSR fixtures, React/Vite build, and pbssr-check smoke tests.
./pbssr/scripts/check.sh

# Clean tarball consumer check:
./pbssr/scripts/verify-pack.sh

# Fuzz targets:
./pbssr/scripts/fuzz.sh 3s
```

`check.sh` runs `go vet` and `go test -race ./...` in `pbssr`, `pbssr/nodejs`, `pbssr/pocketbase`, `examples/vanilla`, `examples/extensions`, and `examples/email-delivery`. It checks that provider mail SDKs stay out of the core module and runtime test helpers, installs the frozen pnpm workspace, runs typecheck, builds and tests the npm package, builds and tests `examples/ssr-fixtures` with `PBSSR_REQUIRE_FIXTURES=1`, builds `examples/react-vite/web`, runs its Go tests and `pbssr-check` fixture and compile-only checks, and builds and checks `examples/routing` with Go tests and `pbssr-check` route and 404 fixtures. CI also runs the routing example's Playwright checks.

`verify-pack.sh` builds and packs the npm tarball, checks that Go and source/test files did not leak into it, installs the tarball into a temporary external consumer, runs `tsc`, `vite build`, and `pbssr-check`, verifies the pinned email delivery examples offline, and reruns the core provider SDK leak check.

The repository CI workflow runs Go vet and `go test -race` across the Go module matrix, native core jobs on macOS and Windows, the framework fixtures, React/Vite, routing, and TanStack Router fixtures with browser checks, the packed tarball consumer check, and a Vite 5, 6, 7, and 8 matrix. The fuzz workflow runs the ten targets on pull requests and on a weekly schedule. Browser tests require Playwright browsers; the document fixture command in [CONTRIBUTING.md](../CONTRIBUTING.md#running-checks) explains the manual Chromium setup.

When adding a test, keep it deterministic. Avoid `time.Sleep` when a barrier, observer event, or `testing.TB` cleanup can express the condition. Use `-race` for concurrent code. Keep frontend bundle builds separate from Go unit tests unless the test is explicitly a fixture or integration test. Update [COMPATIBILITY.md](../COMPATIBILITY.md) when a supported version, fixture version, capability status, or limit changes.
