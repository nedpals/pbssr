package main

import (
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"testing/fstest"

	pbadapter "github.com/nedpals/playground/pbssr/pocketbase"
	"github.com/pocketbase/pocketbase"
	"github.com/pocketbase/pocketbase/apis"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tests"
)

func buildTestMux(t *testing.T, app core.App) http.Handler {
	t.Helper()
	baseRouter, err := apis.NewRouter(app)
	if err != nil {
		t.Fatalf("apis.NewRouter: %v", err)
	}
	serveEvent := &core.ServeEvent{App: app, Router: baseRouter}
	var mux http.Handler
	if err := app.OnServe().Trigger(serveEvent, func(event *core.ServeEvent) error {
		built, err := event.Router.BuildMux()
		if err != nil {
			return err
		}
		mux = built
		return nil
	}); err != nil {
		t.Fatalf("OnServe trigger: %v", err)
	}
	return mux
}

func assertTitle(t *testing.T, body, title string) {
	t.Helper()
	if !strings.Contains(body, ">"+title+"</title>") {
		t.Fatalf("expected title %q in HTML:\n%s", title, body)
	}
}

func assertMeta(t *testing.T, body, attr, value string) {
	t.Helper()
	tagPattern := regexp.MustCompile(`<meta\b[^>]*` + regexp.QuoteMeta(attr) + `[^>]*>`)
	for _, tag := range tagPattern.FindAllString(body, -1) {
		if strings.Contains(tag, `content="`+value+`"`) {
			return
		}
	}
	t.Fatalf("expected meta tag with %s and content=%q in HTML:\n%s", attr, value, body)
}

func TestPocketBaseReactSSR(t *testing.T) {
	for _, path := range []string{
		filepath.Join("web", "dist", "server", "ssr", "entry-server.cjs"),
		filepath.Join("web", "dist", "server", "ssr", "pbssr-manifest.json"),
	} {
		if _, err := os.Stat(path); err != nil {
			if os.IsNotExist(err) && os.Getenv("PBSSR_REQUIRE_FIXTURES") != "1" {
				t.Skipf("skipping integration test: %s not built (run make build)", path)
			}
			t.Fatalf("missing built frontend file %s: %v (run make build)", path, err)
		}
	}

	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatalf("NewTestApp: %v", err)
	}
	defer app.Cleanup()

	var site *pbadapter.Site
	if err := registerStarter(app, fs.FS(distFS), func(current *pbadapter.Site) {
		site = current
	}); err != nil {
		t.Fatalf("registerStarter: %v", err)
	}
	mux := buildTestMux(t, app)

	get := func(path string) (int, string) {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "http://example.test"+path, nil))
		return rec.Code, rec.Body.String()
	}

	// List page renders seeded records, title, description, and Open Graph tags.
	status, body := get("/")
	if status != http.StatusOK {
		t.Fatalf("GET /: status = %d, want 200\n%s", status, body)
	}
	assertTitle(t, body, "Field notes | PBSSR + PocketBase")
	assertMeta(t, body, `name="description"`, "Notes on shipping a single-binary PocketBase and React 19 application.")
	assertMeta(t, body, `property="og:title"`, "Field notes | PBSSR + PocketBase")
	assertMeta(t, body, `property="og:description"`, "Notes on shipping a single-binary PocketBase and React 19 application.")
	assertMeta(t, body, `property="og:type"`, "website")
	for _, want := range []string{
		"One binary, one deploy",
		"Server-rendered React in Goja",
		"Cache pages and invalidate on change",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("GET /: missing seeded post %q in HTML:\n%s", want, body)
		}
	}

	// Detail page renders record content with record-specific head tags.
	const slug = "one-binary-pocketbase"
	status, body = get("/posts/" + slug)
	if status != http.StatusOK {
		t.Fatalf("GET /posts/%s: status = %d, want 200\n%s", slug, status, body)
	}
	assertTitle(t, body, "One binary, one deploy | Field notes")
	assertMeta(t, body, `name="description"`, "Embed the React build and ship a single CGO-free executable.")
	assertMeta(t, body, `property="og:title"`, "One binary, one deploy | Field notes")
	assertMeta(t, body, `property="og:description"`, "Embed the React build and ship a single CGO-free executable.")
	assertMeta(t, body, `property="og:type"`, "article")
	if !strings.Contains(body, "Run make build to typecheck the Vite app") {
		t.Fatalf("GET /posts/%s: missing post body in HTML:\n%s", slug, body)
	}

	// Unknown slugs render a clean 404 document.
	status, body = get("/posts/does-not-exist")
	if status != http.StatusNotFound {
		t.Fatalf("GET /posts/does-not-exist: status = %d, want 404\n%s", status, body)
	}
	assertTitle(t, body, "Post not found | Field notes")
	if !strings.Contains(body, "Post not found") {
		t.Fatalf("GET /posts/does-not-exist: missing 404 content:\n%s", body)
	}

	// Private server artifacts stay hidden.
	for _, privatePath := range []string{
		"/server/ssr/entry-server.cjs",
		"/server/ssr/pbssr-manifest.json",
		"/server/ssr/entry-server.cjs.map",
	} {
		status, body = get(privatePath)
		if status != http.StatusNotFound {
			t.Fatalf("GET %s: status = %d, want 404\n%s", privatePath, status, body)
		}
	}

	// Public SSR pages are cached in production and invalidated by record updates.
	if site == nil || site.Cache() == nil {
		t.Fatal("expected production site with an active response cache")
	}
	status, body = get("/posts/" + slug)
	if status != http.StatusOK || !strings.Contains(body, "One binary, one deploy") {
		t.Fatalf("GET /posts/%s cached miss failed: status=%d\n%s", slug, status, body)
	}
	if got := site.Cache().Stats().Hits; got < 1 {
		t.Fatalf("expected cached detail render to hit the response cache, hits = %d", got)
	}

	record, err := app.FindFirstRecordByData("posts", "slug", slug)
	if err != nil {
		t.Fatalf("find seeded post: %v", err)
	}
	const updatedTitle = "One binary, updated on save"
	const updatedSummary = "Saving a PocketBase record purges cached SSR pages."
	record.Set("title", updatedTitle)
	record.Set("summary", updatedSummary)
	if err := app.Save(record); err != nil {
		t.Fatalf("update seeded post: %v", err)
	}

	status, body = get("/posts/" + slug)
	if status != http.StatusOK {
		t.Fatalf("GET /posts/%s after update: status = %d, want 200\n%s", slug, status, body)
	}
	if !strings.Contains(body, updatedTitle) || !strings.Contains(body, updatedSummary) {
		t.Fatalf("GET /posts/%s after update did not reflect new record data:\n%s", slug, body)
	}
	if strings.Contains(body, "One binary, one deploy") {
		t.Fatalf("GET /posts/%s after update still served stale cached title:\n%s", slug, body)
	}

	// The list page is invalidated by the same record hook.
	status, body = get("/")
	if status != http.StatusOK || !strings.Contains(body, updatedTitle) {
		t.Fatalf("GET / after update did not reflect new title: status=%d\n%s", status, body)
	}
}

func TestPocketBaseReactDevModeAllowsMissingEmbeddedBuild(t *testing.T) {
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatalf("NewTestApp: %v", err)
	}
	defer app.Cleanup()
	if err := registerStarter(app, fstest.MapFS{}, nil); err == nil || !strings.Contains(err.Error(), "make build") {
		t.Fatalf("expected actionable missing-manifest error in prod mode, got: %v", err)
	}

	devApp := pocketbase.NewWithConfig(pocketbase.Config{
		DefaultDev:     true,
		DefaultDataDir: t.TempDir(),
	})
	if err := devApp.Bootstrap(); err != nil {
		t.Fatalf("devApp.Bootstrap: %v", err)
	}
	defer devApp.ResetBootstrapState()
	if err := registerStarter(devApp, fstest.MapFS{}, nil); err != nil {
		t.Fatalf("expected dev mode to allow missing embedded dist, got: %v", err)
	}
}
