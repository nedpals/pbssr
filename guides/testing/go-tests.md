# Test Go applications and fixtures

Use Go's `testing` package and `net/http/httptest` alongside PBSSR's optional test helper packages (`pbssrtest`, `fetch/fetchtest`, `email/emailtest`, and `runtime/runtimetest`) to test handlers, SSR output, Fetch policies, caches, email templates, and Go extensions directly against real Goja VMs.

All Go helper packages run in-process with real Goja and production security defaults intact. They start no Node process, Vite server, browser, or network listener.

## Choose the right test boundary

| What you want to verify | Tool | What it does not cover |
| --- | --- | --- |
| Go handlers, SSR HTML, headers, cache behavior, and Fetch policy | `go test` with `httptest` and a prebuilt or in-memory bundle | Browser hydration, Vite dev middleware, real mail delivery |
| SSR HTML assertions, privacy headers, bootstrap JSON, and VM modes | `pbssrtest` over real Goja | Browser layout, interactive DOM, mail delivery |
| Fetch routes, redirects, credentials, budgets, cancellation, and cache hits | `fetch/fetchtest` fixtures and channel barriers | Live external HTTP services |
| Email template rendering, parts, links, and HTML escaping | `email/emailtest` over real Goja | Real SMTP or provider API delivery |
| Custom `runtime.Module` extensions and native imports | `runtime/runtimetest` with `go test -race` | HTTP wiring and host authorization |
| JS document, hydration, React, and email helpers | Vitest (with `jsdom` for DOM tests) | Goja runtime compatibility of built bundles |
| Compiled SSR, email, and library bundles in Goja | `pbssr-check -dir ./dist` | Browser hydration, CSS, live mail delivery |
| Hydration, forms, service workers, and client navigation | Playwright or another browser runner | Goja bundle limits unless paired with Go tests |

See [Test frontend code and built bundles](frontend-and-cli.md) for Vitest, `pbssr-check`, and browser E2E testing, and [Write Go runtime extensions](../runtime/extensions.md#8-test-extensions-with-runtimetest) for `runtimetest`.

## Build bundles separately from `go test`

Go tests read the same built layout that production serves:

1. **Vite SSR, email, or library build:** Run `pnpm run build` in your frontend directory first, then run `go test -race ./...` against `dist/` (via `os.DirFS` or `//go:embed all:web/dist`).
2. **In-memory fixtures:** For fast unit and integration tests without a frontend build step, construct bundles in memory with `runtime.BundleBytes`, `pbssrtest.SiteFS`, `pbssrtest.MapFS`, `emailtest.MapFS`, `runtimetest.BundleSource`, or `fetchtest` fixtures.

```sh
cd web && pnpm run build && cd ..
go test -race ./...
```

In repository fixture suites, set `PBSSR_REQUIRE_FIXTURES=1` so missing frontend builds fail instead of skipping.

## Plain `testing` and `httptest`

You can test `*pbssr.Site`, `pbssr.Handler`, or `*pbssr.Renderer` directly with `httptest.NewRequest` and `httptest.NewRecorder` using an in-memory `fstest.MapFS`:

```go
package site_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/nedpals/pbssr"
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
		"client/index.html":              {Data: []byte(testIndex)},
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

## SSR helpers (`pbssrtest`)

`github.com/nedpals/pbssr/pbssrtest` wraps real `*pbssr.Site`, `*pbssr.Renderer`, and `*pbssr.ResponseCache` instances with `tb.Cleanup` shutdown, validation, `golang.org/x/net/html` inspection, observer recording, and explicit VM lifecycle scenarios. See [GoDoc `pbssrtest`](https://pkg.go.dev/github.com/nedpals/pbssr/pbssrtest).

| Helper group | Purpose |
| --- | --- |
| `SiteFS`, `MapFS`, `NewSite`, `NewRenderer`, `NewCache` | Construct in-memory builds and validated instances with automatic cleanup |
| `WithSiteObserver`, `WithRendererObserver`, `NewObserver` | Capture redacted `DecisionEvent` records without replacing existing observers |
| `RequireStatus`, `RequireHeader`, `RequireHeaderContains`, `RequirePrivateHeaders` | Assert HTTP status and headers, including `Cache-Control: private, no-store` |
| `ExtractTitle`, `RequireTitle`, `ExtractMeta`, `MetaContent`, `RequireMeta` | Parse `<title>` and `<meta>` tags from rendered HTML |
| `ExtractBootstrapRaw`, `UnmarshalBootstrap`, `Bootstrap[T]`, `RequireNoBootstrap` | Inspect or forbid the `__PB_SSR_DATA__` JSON script |
| `ReadBody`, `StatsDelta` | Read/close `*http.Response` bodies and diff `renderer.Stats()` counters |
| `RunRendererScenarios`, `PublicScenarios`, `ScenarioFresh`, `ScenarioPooled` | Exercise fresh, pooled, cold, warm, and barrier-synchronized concurrent VM modes |

Example testing a cached public route with observer assertions:

```go
package site_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nedpals/pbssr"
	"github.com/nedpals/pbssr/fetch"
	"github.com/nedpals/pbssr/pbssrtest"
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

For private routes, assert `pbssrtest.RequirePrivateHeaders(t, rec.Header())`. Use `pbssrtest.RunRendererScenarios` with `[]pbssrtest.Scenario{pbssrtest.ScenarioFresh}` for sensitive workloads, or add `pbssrtest.ScenarioPooled` / `pbssrtest.PublicScenarios()` only for audited stateless public bundles.

## Fetch helpers (`fetch/fetchtest`)

`github.com/nedpals/pbssr/fetch/fetchtest` provides strict in-process (`*fetchtest.Handler`) and outbound (`*fetchtest.Transport`) fixtures that keep production `AllowFetch`, `AllowOutboundFetch`, and `AllowJSCredentials` checks active. See [GoDoc `fetchtest`](https://pkg.go.dev/github.com/nedpals/pbssr/fetch/fetchtest).

Key behaviors:

- **Strict default:** Unmatched requests never touch the network. `Handler` returns `501 Not Implemented`, `Transport` returns `*fetchtest.UnexpectedRequestError` wrapping `fetchtest.ErrUnexpectedRequest`, and `tb.Cleanup` fails the test safely on the test goroutine. Opt out per test with `fetchtest.WithAllowUnexpected()`.
- **Route registration and `pbssr-check` compatibility:** Register handlers with `JSON`, `Text`, `Bytes`, `Status`, `Respond`, `Handle`, `HandleFunc`, `Match`, `MatchFunc`, or `Transport.Error`, or load `pbssr-check` JSON fixtures via `LoadJSON`, `LoadFS`, `LoadFile`, or `ParseFixtures`. Matching is strict on method, path, and query string by default (`WithPathFallback()` enables `pbssr-check`-style query fallback).
- **Redacted diagnostics:** Recorded bodies cap at `DefaultMaxRecordedBodyBytes` (64 KiB). Failure messages, `Request.String()`, and `RedactHeaders` redact credentials, URL userinfo, and query values; tests can still inspect `call.Headers` directly.
- **Channel barriers:** Attach `fetchtest.NewBarrier()` via `.WithBarrier(b)` and coordinate with `WaitStarted`, `WaitArrivals`, `WaitInFlight`, `WaitCanceled`, `ReleaseOne`, and `Release` to test cancellation, singleflight coalescing, and `MaxConcurrentFetches` deterministically without `time.Sleep`.

```go
package fetchtest_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/nedpals/pbssr"
	"github.com/nedpals/pbssr/fetch"
	"github.com/nedpals/pbssr/fetch/fetchtest"
	"github.com/nedpals/pbssr/pbssrtest"
	"github.com/nedpals/pbssr/runtime"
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

## Email helpers (`email/emailtest`)

`github.com/nedpals/pbssr/email/emailtest` runs real `email.Renderer` bundles in fresh Goja VMs and inspects rendered `email.Message` values without sending mail. See [GoDoc `emailtest`](https://pkg.go.dev/github.com/nedpals/pbssr/email/emailtest).

```go
package emailtest_test

import (
	"testing"

	"github.com/nedpals/pbssr/email"
	"github.com/nedpals/pbssr/email/emailtest"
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

Pass `email.Config{Dir: "./web/dist"}` or `email.Config{FS: distFS}` to test a compiled email bundle. Keep delivery tests separate using a fake sender interface, PocketBase's `tests.TestApp` fake mailer, or a fake `http.RoundTripper` as shown in the [email guide](../runtime/email.md) and [offline delivery examples](../../examples/email-delivery/README.md). Note that `email.Template[P]` checks Go types at compile time; validate runtime TypeScript prop schemas inside the bundle or in Go if needed.

## Runtime and extension helpers (`runtime/runtimetest`)

To test direct `runtime.Runtime` bundles, inline async snippets (`Eval[T]`, `Exec`), and custom `runtime.Module` extensions with `Gate` and `RunConcurrent`, see [Test extensions with `runtimetest`](../runtime/extensions.md#8-test-extensions-with-runtimetest) and [GoDoc `runtimetest`](https://pkg.go.dev/github.com/nedpals/pbssr/runtime/runtimetest).

## Next steps

- [Test frontend code and built bundles](frontend-and-cli.md) for Vitest unit tests, `pbssr-check`, and Playwright browser tests.
- [Deploy a PBSSR application](../deployment.md) for CI bundle checks before packaging.
