# Consumer SSR & Email Testing (`pbssrtest` and `email/emailtest`)

`pbssr` provides two thin, strictly optional Go test helper packages that execute real Goja bundles with standard `testing` and `net/http/httptest`—without inventing a test framework, mocking Goja, weakening production security defaults, or requiring Node, a browser, or a listening HTTP server during `go test`:

- `github.com/nedpals/playground/pbssr/pbssrtest` — SSR `Renderer`, `Site`, and `ResponseCache` helpers.
- `github.com/nedpals/playground/pbssr/email/emailtest` — offline `email.Renderer` and `email.Message` helpers.

Both packages have independent imports and are never imported by production `pbssr` or `pbssr/email` code.

## When plain `testing`/`httptest` is enough vs when helpers help

Prefer plain `testing`, `net/http/httptest`, `pbssr.New`, and `email.New` when a test only constructs one instance and checks basic status codes or substrings:

```go
r := email.New(email.Config{Dir: "./web/dist"})
t.Cleanup(func() { _ = r.Close() })
msg, err := r.Render(t.Context(), "welcome", props)
```

Reach for `pbssrtest` or `emailtest` when repeated tests benefit from:

- **Deterministic shutdown cleanup** (`pbssrtest.NewRenderer`, `pbssrtest.NewSite`, `pbssrtest.NewCache`, `emailtest.New`): validates bundles up front and drains active renders, idle VMs (`OnDispose`), caches, and static roots via `tb.Cleanup` even when a test fails early.
- **HTML5-parsed SSR inspection** (`pbssrtest.ExtractTitle`/`RequireTitle`, `ExtractMeta`/`MetaContent`/`RequireMeta`, `ExtractBootstrapRaw`/`UnmarshalBootstrap`/`Bootstrap`/`RequireNoBootstrap`, `RequirePrivateHeaders`): parses `<title>`, `<meta>`, and XSS-safe `<script type="application/json" id="...">` payloads with `golang.org/x/net/html` rather than brittle string/regex matching.
- **Explicit fresh vs warm vs pooled SSR lifecycle checks** (`pbssrtest.RunRendererScenarios`, `WithRendererObserver`, `WithSiteObserver`): verifies `FreshVM`, cold startup, warmed pools, VM reuse, and concurrent execution through public `Stats` and `DecisionObserver` contracts without bypassing request privacy defaults.
- **Offline email content checks** (`emailtest.RequireTemplates`, `Render[P]`, `RenderByName`, `RequireParts`, `RequireLink`, `Links`, `RequireEscaped`, `RequireNoUnescaped`): verifies required template registration, HTML + plain-text alternatives, `<a href>` and plain-text URLs, and HTML entity escaping across fresh VMs.

## Build prerequisites (kept separate from `go test`)

Go consumer tests run offline against **prebuilt bundles**—no Node process, Vite dev server, browser, or listening TCP socket is started by `pbssrtest` or `emailtest`:

1. **Real Vite / React / React Email consumer builds:** run your frontend build (for example `pnpm run build`) first so `dist/` (containing `client/index.html`, `server/entry-server.cjs`, `server/entry-email.cjs`, and `server/pbssr-manifest.json`) is on disk or embedded via `//go:embed`. Then pass `PublicDir`, `PublicFS` (`os.DirFS`/`embed.FS`), or `email.Config{Dir / FS}` into `pbssrtest.NewSite` / `emailtest.New`.
2. **Self-contained unit fixtures:** use `pbssrtest.SiteFS`, `pbssrtest.MapFS`, `emailtest.MapFS`, or `BundleBytes` for fast in-memory tests that require no build step at all.

## Testing boundaries

- **Browser tests stay in the browser:** `pbssrtest` verifies real Goja SSR output, status codes, headers, privacy/cache isolation, loader counts, and bootstrap JSON. Keep Playwright/Chromium tests for client hydration, service workers, and interactive DOM behavior.
- **Mail delivery stays separate:** `emailtest` renders transport-independent `email.Message` (`Subject`, `HTML`, `Text`) values in fresh VMs. Keep PocketBase mail client, Resend HTTP transport, SMTP, and MIME serialization in separate offline fake-client or fake-transport tests. See [email.md](email.md) and the pinned external module [examples/email-delivery](../examples/email-delivery/README.md) for tested go-mail, stdlib MIME, PocketBase, and Resend recipes.
- **No arbitrary TypeScript schema validation claim:** `email.Template[P]` and `emailtest.Render[P]` provide Go compile-time prop typing; they do not validate arbitrary TypeScript runtime prop schemas inside the JavaScript bundle without an explicit contract.

## Examples

### SSR site test (`httptest` + in-process `http.Handler`)

```go
func TestNewsletterIssuePage(t *testing.T) {
	allowFetch, err := fetch.AllowRoutes("GET /api/issues/{slug}")
	if err != nil {
		t.Fatal(err)
	}

	cfg, obs := pbssrtest.WithSiteObserver(pbssr.SiteConfig{
		PublicFS: distFS, // embed.FS, os.DirFS, or pbssrtest.SiteFS(...)
		Origin:   "https://example.test",
		Handler:  apiMux,
		Cache:    &pbssr.CacheConfig{TTL: time.Minute},
		Renderer: pbssr.Config{AllowFetch: allowFetch},
		Options: func(*http.Request) (pbssr.FetchOptions, error) {
			return pbssr.FetchOptions{Visibility: pbssr.Public, AllowPooledVM: true}, nil
		},
	})
	site := pbssrtest.NewSite(t, cfg)

	rec := httptest.NewRecorder()
	site.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/newsletter/issue-1", nil))

	pbssrtest.RequireStatus(t, rec.Code, http.StatusOK)
	pbssrtest.RequireTitle(t, rec.Body.String(), "Issue #1")
	boot := pbssrtest.Bootstrap[IssueData](t, rec.Body.String(), "")
	if boot.Slug != "issue-1" {
		t.Fatalf("unexpected bootstrap: %+v", boot)
	}
	if !obs.Has(pbssr.EventCacheDecision, "miss", "not_found") {
		t.Fatalf("expected cache miss event: %+v", obs.Events())
	}
}
```

### Offline email test (`email.Template[P]` + `emailtest`)

```go
func TestWelcomeEmail(t *testing.T) {
	r := emailtest.New(t, email.Config{Dir: "./web/dist"})
	emailtest.RequireTemplates(t, r, WelcomeEmail.Name)

	msg := emailtest.Render(t, r, WelcomeEmail, WelcomeProps{
		Name: "Ada <Admin>",
		URL:  "https://example.test/start",
	})
	emailtest.RequireParts(t, msg)
	emailtest.RequireLink(t, msg, "https://example.test/start")
	emailtest.RequireEscaped(t, msg.HTML, "Ada <Admin>")
}
```

See runnable examples in `pbssr/pbssrtest/example_test.go`, `pbssr/email/emailtest/example_test.go`, and the offline delivery module `pbssr/examples/email-delivery`.
