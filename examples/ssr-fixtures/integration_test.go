package ssrfixtures_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/nedpals/playground/pbssr/fetch"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nedpals/playground/pbssr"
	"github.com/nedpals/playground/pbssr/pbssrtest"
	pbssrruntime "github.com/nedpals/playground/pbssr/runtime"
	"golang.org/x/net/html"
)

var requiredBundles = []string{
	"dist/vue-app.cjs",
	"dist/react-string.cjs",
	"dist/react-stream.cjs",
	"dist/react-prod.cjs",
	"dist/preact-app.cjs",
	"dist/web-platform.cjs",
	"dist/react-document-modes.cjs",
	"dist/items-1000.cjs",
	"dist/items-1000-app.cjs",
	"dist/items-1000-preact.cjs",
	"dist/items-1000-plain.cjs",
	"dist/items-1000-stream.cjs",
	"dist/svelte/server/ssr/entry-server.cjs",
	"dist/svelte/client/index.html",
	"dist/solid/server/ssr/entry-server.cjs",
	"dist/solid/client/index.html",
}

func ensureBuilt(tb testing.TB) {
	tb.Helper()
	missing := false
	for _, p := range requiredBundles {
		if _, err := os.Stat(p); err != nil {
			missing = true
			break
		}
	}
	if !missing {
		return
	}
	if _, err := os.Stat("node_modules"); err != nil {
		if os.Getenv("PBSSR_REQUIRE_FIXTURES") == "1" {
			tb.Fatal("SSR fixtures are required; run pnpm install && pnpm run build")
		}
		tb.Skip("node_modules not installed; run `pnpm install && pnpm run build` in pbssr/examples/ssr-fixtures")
	}
	cmd := exec.Command("node", "build.mjs")
	out, err := cmd.CombinedOutput()
	if err != nil {
		tb.Fatalf("failed to build SSR fixtures: %v\n%s", err, string(out))
	}
	for _, p := range requiredBundles {
		if _, err := os.Stat(filepath.Clean(p)); err != nil {
			tb.Fatalf("expected bundle %s after build: %v", p, err)
		}
	}
}

func readBody(tb testing.TB, resp *http.Response) []byte {
	tb.Helper()
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		tb.Fatalf("read response body: %v", err)
	}
	return b
}

func newReactStringHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/articles" {
			http.NotFound(w, r)
			return
		}
		topic := r.URL.Query().Get("topic")
		if topic == "" {
			topic = "default"
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"title": fmt.Sprintf(`<Tech & "%s">`, topic),
			"articles": []map[string]string{
				{
					"id":      "art-" + topic,
					"title":   "Deep Dive: " + topic,
					"summary": "SSR summary for " + topic,
				},
			},
			"xssPayload": "</script><img src=x onerror=alert(1)>",
		})
	})
}

func TestReact19RenderToString(t *testing.T) {
	ensureBuilt(t)

	r := pbssr.New(pbssr.Config{
		Runtime: pbssrruntime.Config{
			Bundle:        pbssrruntime.BundleFile("dist/react-string.cjs").WithDevReload(),
			MaxConcurrent: 16,
		},
		Fetch: fetch.Config{
			AllowFetch: allowFixtureRoutes("GET /api/articles"),
			Handler:    newReactStringHandler(),
		},
	})
	defer r.Close()

	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/?topic=goja", nil)
	resp, err := r.Fetch(req, pbssr.FetchOptions{})
	if err != nil {
		t.Fatalf("Fetch failed: %v", err)
	}
	body := string(readBody(t, resp))

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", resp.StatusCode, body)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.Contains(ct, "text/html") {
		t.Fatalf("unexpected Content-Type: %q", ct)
	}
	if !strings.Contains(body, `<title>&lt;Tech &amp; &quot;goja&quot;&gt;</title>`) {
		t.Fatalf("expected escaped title in HTML, got:\n%s", body)
	}
	if !strings.Contains(body, `data-ssr="true"`) {
		t.Fatalf("expected data-ssr=\"true\" in HTML, got:\n%s", body)
	}
	if !strings.Contains(body, `data-request-url="/?topic=goja"`) {
		t.Fatalf("expected data-request-url in HTML, got:\n%s", body)
	}
	if !strings.Contains(body, `Deep Dive: goja`) {
		t.Fatalf("expected rendered article title in HTML, got:\n%s", body)
	}
	if strings.Contains(body, `</script><img`) {
		t.Fatalf("unescaped XSS payload found in HTML:\n%s", body)
	}
	if !strings.Contains(body, `\u003c/script\u003e\u003cimg`) {
		t.Fatalf("expected escaped script JSON payload, got:\n%s", body)
	}

	const workers = 16
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for i := range workers {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			topic := fmt.Sprintf("worker-%d", id)
			wReq := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/?topic="+topic, nil)
			wResp, err := r.Fetch(wReq, pbssr.FetchOptions{})
			if err != nil {
				errs <- fmt.Errorf("worker %d fetch: %w", id, err)
				return
			}
			defer wResp.Body.Close()
			b, err := io.ReadAll(wResp.Body)
			if err != nil {
				errs <- fmt.Errorf("worker %d read: %w", id, err)
				return
			}
			html := string(b)
			if !strings.Contains(html, "Deep Dive: "+topic) {
				errs <- fmt.Errorf("worker %d missing own topic %q", id, topic)
				return
			}
			for j := range workers {
				if j == id {
					continue
				}
				other := fmt.Sprintf("Deep Dive: worker-%d<", j)
				if strings.Contains(html, other) {
					errs <- fmt.Errorf("worker %d saw state bleed from worker %d", id, j)
					return
				}
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
}

func newReactStreamHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/article" {
			http.NotFound(w, r)
			return
		}
		id := r.URL.Query().Get("id")
		if id == "" {
			id = "stream-1"
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{
			"id":    id,
			"title": "Streamed Title " + id,
			"body":  "Streamed async body for " + id,
		})
	})
}

func TestReact19RenderToReadableStream(t *testing.T) {
	ensureBuilt(t)

	r := pbssr.New(pbssr.Config{
		Runtime: pbssrruntime.Config{
			Bundle:        pbssrruntime.BundleFile("dist/react-stream.cjs").WithDevReload(),
			MaxConcurrent: 16,
		},
		Fetch: fetch.Config{
			AllowFetch: allowFixtureRoutes("GET /api/article"),
			Handler:    newReactStreamHandler(),
		},
	})
	defer r.Close()

	for _, mode := range []string{"allReady", "direct"} {
		t.Run("mode="+mode, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/?id=42&mode="+mode, nil)
			resp, err := r.Fetch(req, pbssr.FetchOptions{})
			if err != nil {
				t.Fatalf("Fetch (%s) failed: %v", mode, err)
			}
			body := string(readBody(t, resp))

			if resp.StatusCode != http.StatusOK {
				t.Fatalf("expected 200, got %d: %s", resp.StatusCode, body)
			}
			if !strings.Contains(body, `data-article-id="42"`) {
				t.Fatalf("expected resolved Suspense article id in HTML (%s), got:\n%s", mode, body)
			}
			if !strings.Contains(body, `Streamed Title 42`) {
				t.Fatalf("expected resolved Suspense title in HTML (%s), got:\n%s", mode, body)
			}
			if !strings.Contains(body, `Streamed async body for 42`) {
				t.Fatalf("expected resolved Suspense body in HTML (%s), got:\n%s", mode, body)
			}
			if mode == "allReady" && strings.Contains(body, `Loading article...`) {
				t.Fatalf("allReady mode should not contain Suspense fallback, got:\n%s", body)
			}
		})
	}

	const workers = 12
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for i := range workers {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			artID := fmt.Sprintf("concurrent-%d", id)
			wReq := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/?id="+artID, nil)
			wResp, err := r.Fetch(wReq, pbssr.FetchOptions{})
			if err != nil {
				errs <- fmt.Errorf("worker %d fetch: %w", id, err)
				return
			}
			defer wResp.Body.Close()
			b, err := io.ReadAll(wResp.Body)
			if err != nil {
				errs <- fmt.Errorf("worker %d read: %w", id, err)
				return
			}
			html := string(b)
			if !strings.Contains(html, "Streamed Title "+artID) {
				errs <- fmt.Errorf("worker %d missing resolved title for %s", id, artID)
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
}

func TestPreactSSRAndPostActions(t *testing.T) {
	ensureBuilt(t)

	type item struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	var mu sync.Mutex
	items := []item{
		{ID: "item-1", Name: "Alpha"},
	}

	apiHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/items" {
			http.NotFound(w, r)
			return
		}
		switch r.Method {
		case http.MethodGet:
			mu.Lock()
			snapshot := append([]item(nil), items...)
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(snapshot)
		case http.MethodPost:
			var input struct {
				Name string `json:"name"`
			}
			if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			mu.Lock()
			created := item{
				ID:   fmt.Sprintf("item-%d", len(items)+1),
				Name: input.Name,
			}
			items = append(items, created)
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(created)
		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
	})

	r := pbssr.New(pbssr.Config{
		Runtime: pbssrruntime.Config{
			Bundle: pbssrruntime.BundleFile("dist/preact-app.cjs").WithDevReload(),
		},
		Fetch: fetch.Config{
			AllowFetch: allowFixtureRoutes("GET /api/items", "POST /api/items"),
			Handler:    apiHandler,
		},
	})
	defer r.Close()

	// 1. Initial GET /
	getReq := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/", nil)
	getResp, err := r.Fetch(getReq, pbssr.FetchOptions{})
	if err != nil {
		t.Fatalf("GET / failed: %v", err)
	}
	getBody := string(readBody(t, getResp))
	if getResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", getResp.StatusCode)
	}
	if !strings.Contains(getBody, "Alpha") {
		t.Fatalf("expected initial item Alpha in HTML, got:\n%s", getBody)
	}
	if cookie := getResp.Header.Get("Set-Cookie"); !strings.Contains(cookie, "pbssr_preact=visited") {
		t.Fatalf("expected Set-Cookie pbssr_preact=visited, got %q", cookie)
	}

	// 2. POST /submit with form-urlencoded body
	form := url.Values{}
	form.Set("name", "New Widget")
	postReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/submit", strings.NewReader(form.Encode()))
	postReqHeaders := http.Header{
		"Content-Type": []string{"application/x-www-form-urlencoded"},
	}
	postResp, err := r.Fetch(postReq, pbssr.FetchOptions{
		RequestHeaders: postReqHeaders,
	})
	if err != nil {
		t.Fatalf("POST /submit failed: %v", err)
	}
	_ = readBody(t, postResp)
	if postResp.StatusCode != http.StatusSeeOther {
		t.Fatalf("expected 303 See Other, got %d", postResp.StatusCode)
	}
	if loc := postResp.Header.Get("Location"); loc != "/?created=New%20Widget" {
		t.Fatalf("expected Location /?created=New%%20Widget, got %q", loc)
	}
	if cookie := postResp.Header.Get("Set-Cookie"); !strings.Contains(cookie, "last_created=item-2") {
		t.Fatalf("expected Set-Cookie last_created=item-2, got %q", cookie)
	}

	// 3. GET /?created=New%20Widget reflects persisted item
	afterReq := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/?created=New%20Widget", nil)
	afterResp, err := r.Fetch(afterReq, pbssr.FetchOptions{})
	if err != nil {
		t.Fatalf("GET after POST failed: %v", err)
	}
	afterBody := string(readBody(t, afterResp))
	if !strings.Contains(afterBody, "New Widget") {
		t.Fatalf("expected persisted item New Widget in HTML, got:\n%s", afterBody)
	}

	// 4. POST /json
	jsonReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/json", strings.NewReader(`{"hello":"world","count":3}`))
	jsonResp, err := r.Fetch(jsonReq, pbssr.FetchOptions{
		RequestHeaders: http.Header{
			"Content-Type": []string{"application/json"},
		},
	})
	if err != nil {
		t.Fatalf("POST /json failed: %v", err)
	}
	var jsonOut struct {
		Received map[string]any `json:"received"`
		SSR      bool           `json:"ssr"`
	}
	if err := json.Unmarshal(readBody(t, jsonResp), &jsonOut); err != nil {
		t.Fatalf("decode /json response: %v", err)
	}
	if !jsonOut.SSR || jsonOut.Received["hello"] != "world" {
		t.Fatalf("unexpected /json output: %+v", jsonOut)
	}
}

func TestWebPlatformBinaryAndStreams(t *testing.T) {
	ensureBuilt(t)

	r := pbssr.New(pbssr.Config{
		Runtime: pbssrruntime.Config{
			Bundle: pbssrruntime.BundleFile("dist/web-platform.cjs").WithDevReload(),
		},
	})
	defer r.Close()

	// 1. /binary
	binReq := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/binary", nil)
	binResp, err := r.Fetch(binReq, pbssr.FetchOptions{})
	if err != nil {
		t.Fatalf("GET /binary failed: %v", err)
	}
	binBytes := readBody(t, binResp)
	if ct := binResp.Header.Get("Content-Type"); ct != "image/png" {
		t.Fatalf("expected image/png, got %q", ct)
	}
	wantPNG := []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A, 0xFF, 0x00}
	if !bytes.Equal(binBytes, wantPNG) {
		t.Fatalf("binary mismatch: got %x, want %x", binBytes, wantPNG)
	}

	// 2. /stream-transform
	streamReq := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/stream-transform", nil)
	streamResp, err := r.Fetch(streamReq, pbssr.FetchOptions{})
	if err != nil {
		t.Fatalf("GET /stream-transform failed: %v", err)
	}
	streamBody := string(readBody(t, streamResp))
	if streamBody != "HELLO PBSSR STREAMS" {
		t.Fatalf("expected %q, got %q", "HELLO PBSSR STREAMS", streamBody)
	}

	// 3. /checks
	checksReq := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/checks", nil)
	checksResp, err := r.Fetch(checksReq, pbssr.FetchOptions{})
	if err != nil {
		t.Fatalf("GET /checks failed: %v", err)
	}
	var report map[string]bool
	rawChecks := readBody(t, checksResp)
	if err := json.Unmarshal(rawChecks, &report); err != nil {
		t.Fatalf("decode /checks JSON: %v (%s)", err, string(rawChecks))
	}
	if !report["ok"] {
		t.Fatalf("web platform checks failed: %s", string(rawChecks))
	}
}

func TestDocumentEncodingInGoja(t *testing.T) {
	ensureBuilt(t)

	rawValues, err := os.ReadFile("testdata/document-values.json")
	if err != nil {
		t.Fatal(err)
	}
	var values struct {
		RootID      string          `json:"rootId"`
		BootstrapID string          `json:"bootstrapId"`
		Bootstrap   json.RawMessage `json:"bootstrap"`
	}
	if err := json.Unmarshal(rawValues, &values); err != nil {
		t.Fatal(err)
	}

	r := pbssr.New(pbssr.Config{
		Runtime: pbssrruntime.Config{
			Bundle: pbssrruntime.BundleFile("dist/web-platform.cjs").WithDevReload(),
		},
	})
	defer r.Close()
	resp, err := r.Fetch(httptest.NewRequest(http.MethodGet, "http://127.0.0.1/document-encoding", nil), pbssr.FetchOptions{})
	if err != nil {
		t.Fatalf("GET /document-encoding failed: %v", err)
	}
	body := string(readBody(t, resp))
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "text/html; charset=utf-8" {
		t.Fatalf("response status=%d content-type=%q", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	if got := resp.Header.Get("Content-Security-Policy"); got != "default-src 'none'" {
		t.Fatalf("Content-Security-Policy = %q, want default-src 'none'", got)
	}

	doc, err := html.Parse(strings.NewReader(body))
	if err != nil {
		t.Fatalf("parse HTML: %v", err)
	}
	var rootID string
	var elementCounts = map[string]int{}
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode {
			elementCounts[n.Data]++
			for _, attr := range n.Attr {
				if n.Data == "div" && attr.Key == "id" {
					rootID = attr.Val
				}
			}
		}
		for child := n.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(doc)
	if rootID != values.RootID {
		t.Fatalf("root id = %q, want %q", rootID, values.RootID)
	}
	if elementCounts["script"] != 1 || elementCounts["span"] != 0 || elementCounts["img"] != 0 {
		t.Fatalf("unexpected parsed elements: %v\n%s", elementCounts, body)
	}

	bootstrapRaw, err := pbssrtest.ExtractBootstrapRaw(body, values.BootstrapID)
	if err != nil {
		t.Fatalf("extract bootstrap: %v", err)
	}
	var gotBootstrap, wantBootstrap any
	if err := json.Unmarshal(bootstrapRaw, &gotBootstrap); err != nil {
		t.Fatalf("decode rendered bootstrap: %v", err)
	}
	if err := json.Unmarshal(values.Bootstrap, &wantBootstrap); err != nil {
		t.Fatalf("decode fixture bootstrap: %v", err)
	}
	if !reflect.DeepEqual(gotBootstrap, wantBootstrap) {
		t.Fatalf("bootstrap = %#v, want %#v", gotBootstrap, wantBootstrap)
	}
	if strings.Contains(body, "</ScRiPt ><span") || strings.Contains(body, "<!--pbssr-head-->") {
		t.Fatalf("raw hostile markup or template marker leaked into output:\n%s", body)
	}
}

func BenchmarkReact19RenderToStringWarm(b *testing.B) {
	ensureBuilt(b)

	r := pbssr.New(pbssr.Config{
		Runtime: pbssrruntime.Config{
			Bundle:        pbssrruntime.BundleFile("dist/react-string.cjs").WithDevReload(),
			MaxConcurrent: 16,
		},
		Fetch: fetch.Config{
			AllowFetch: allowFixtureRoutes("GET /api/articles"),
			Handler:    newReactStringHandler(),
		},
	})
	defer r.Close()

	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/?topic=bench", nil)
	// Warm up VM pool before timing.
	resp, err := r.Fetch(req, pbssr.FetchOptions{})
	if err != nil {
		b.Fatalf("warmup failed: %v", err)
	}
	_ = readBody(b, resp)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := r.Fetch(req, pbssr.FetchOptions{})
		if err != nil {
			b.Fatalf("Fetch failed: %v", err)
		}
		_, _ = io.Copy(io.Discard, res.Body)
		_ = res.Body.Close()
	}
}

func BenchmarkReact19RenderToReadableStreamWarm(b *testing.B) {
	ensureBuilt(b)

	r := pbssr.New(pbssr.Config{
		Runtime: pbssrruntime.Config{
			Bundle:        pbssrruntime.BundleFile("dist/react-stream.cjs").WithDevReload(),
			MaxConcurrent: 16,
		},
		Fetch: fetch.Config{
			AllowFetch: allowFixtureRoutes("GET /api/article"),
			Handler:    newReactStreamHandler(),
		},
	})
	defer r.Close()

	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/?id=bench", nil)
	resp, err := r.Fetch(req, pbssr.FetchOptions{})
	if err != nil {
		b.Fatalf("warmup failed: %v", err)
	}
	_ = readBody(b, resp)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := r.Fetch(req, pbssr.FetchOptions{})
		if err != nil {
			b.Fatalf("Fetch failed: %v", err)
		}
		_, _ = io.Copy(io.Discard, res.Body)
		_ = res.Body.Close()
	}
}

func BenchmarkPreactRenderWarm(b *testing.B) {
	ensureBuilt(b)

	apiHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[{"id":"1","name":"Bench Item"}]`))
	})

	r := pbssr.New(pbssr.Config{
		Runtime: pbssrruntime.Config{
			Bundle: pbssrruntime.BundleFile("dist/preact-app.cjs").WithDevReload(),
		},
		Fetch: fetch.Config{
			AllowFetch: allowFixtureRoutes("GET /api/items"),
			Handler:    apiHandler,
		},
	})
	defer r.Close()

	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/", nil)
	resp, err := r.Fetch(req, pbssr.FetchOptions{})
	if err != nil {
		b.Fatalf("warmup failed: %v", err)
	}
	_ = readBody(b, resp)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := r.Fetch(req, pbssr.FetchOptions{})
		if err != nil {
			b.Fatalf("Fetch failed: %v", err)
		}
		_, _ = io.Copy(io.Discard, res.Body)
		_ = res.Body.Close()
	}
}

type flushingRecorder struct {
	mu           sync.Mutex
	header       http.Header
	statusCode   int
	buf          bytes.Buffer
	shellFlushed chan struct{}
	notifyOnce   sync.Once
}

func newFlushingRecorder() *flushingRecorder {
	return &flushingRecorder{
		header:       make(http.Header),
		shellFlushed: make(chan struct{}),
	}
}

func (f *flushingRecorder) Header() http.Header {
	return f.header
}

func (f *flushingRecorder) WriteHeader(statusCode int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.statusCode == 0 {
		f.statusCode = statusCode
	}
}

func (f *flushingRecorder) Write(p []byte) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.statusCode == 0 {
		f.statusCode = http.StatusOK
	}
	return f.buf.Write(p)
}

func (f *flushingRecorder) Flush() {
	f.mu.Lock()
	hasShell := strings.Contains(f.buf.String(), "Loading article...")
	f.mu.Unlock()
	if hasShell {
		f.notifyOnce.Do(func() {
			close(f.shellFlushed)
		})
	}
}

func (f *flushingRecorder) snapshot() (int, string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.statusCode, f.buf.String()
}

func TestReact19IncrementalStreaming(t *testing.T) {
	ensureBuilt(t)

	releaseArticle := make(chan struct{})
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/article" {
			http.NotFound(w, r)
			return
		}
		select {
		case <-releaseArticle:
		case <-r.Context().Done():
			return
		}
		id := r.URL.Query().Get("id")
		if id == "" {
			id = "99"
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{
			"id":    id,
			"title": "Streamed Title " + id,
			"body":  "Streamed async body for " + id,
		})
	})

	r := pbssr.New(pbssr.Config{
		Runtime: pbssrruntime.Config{
			Bundle: pbssrruntime.BundleFile("dist/react-stream.cjs").WithDevReload(),
		},
		Fetch: fetch.Config{
			AllowFetch: allowFixtureRoutes("GET /api/article"),
			Handler:    handler,
		},
	})
	defer r.Close()

	rec := newFlushingRecorder()
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/?id=99&mode=direct", nil)

	serveErr := make(chan error, 1)
	go func() {
		serveErr <- r.ServeFetch(rec, req, pbssr.FetchOptions{})
	}()

	select {
	case <-rec.shellFlushed:
	case err := <-serveErr:
		t.Fatalf("ServeFetch finished before shell was flushed: err=%v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for Suspense shell chunk to flush")
	}

	select {
	case <-releaseArticle:
		t.Fatal("releaseArticle was already closed before unblocking")
	default:
	}
	close(releaseArticle)

	select {
	case err := <-serveErr:
		if err != nil {
			t.Fatalf("ServeFetch returned error: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for ServeFetch to complete")
	}

	status, body := rec.snapshot()
	if status != http.StatusOK {
		t.Fatalf("expected status 200, got %d", status)
	}
	if !strings.Contains(body, `Loading article...`) {
		t.Fatalf("expected initial Suspense fallback in streamed output, got:\n%s", body)
	}
	if !strings.Contains(body, `Streamed Title 99`) || !strings.Contains(body, `Streamed async body for 99`) {
		t.Fatalf("expected resolved Suspense article in streamed output, got:\n%s", body)
	}
}

func TestReact19ParallelFetchIntlAndCrypto(t *testing.T) {
	ensureBuilt(t)

	var arrived atomic.Int32
	allArrived := make(chan struct{})
	var barrierOnce sync.Once

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var label string
		switch r.URL.Path {
		case "/api/a":
			label = "parallel-alpha"
		case "/api/b":
			label = "parallel-beta"
		case "/api/c":
			label = "parallel-gamma"
		default:
			http.NotFound(w, r)
			return
		}

		if arrived.Add(1) == 3 {
			barrierOnce.Do(func() { close(allArrived) })
		}
		select {
		case <-allArrived:
		case <-time.After(3 * time.Second):
			http.Error(w, "3-way parallel fetch barrier timed out", http.StatusGatewayTimeout)
			return
		}

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"label": label})
	})

	r := pbssr.New(pbssr.Config{
		Runtime: pbssrruntime.Config{
			Bundle: pbssrruntime.BundleFile("dist/react-prod.cjs").WithDevReload(),
		},
		Fetch: fetch.Config{
			AllowFetch: allowFixtureRoutes("GET /api/a", "GET /api/b", "GET /api/c"),
			Handler:    handler,
		},
	})
	defer r.Close()

	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/prod/dashboard?tab=overview", nil)
	resp, err := r.Fetch(req, pbssr.FetchOptions{})
	if err != nil {
		t.Fatalf("Fetch failed: %v", err)
	}
	body := string(readBody(t, resp))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected status 200, got %d:\n%s", resp.StatusCode, body)
	}

	for _, want := range []string{"parallel-alpha", "parallel-beta", "parallel-gamma"} {
		if !strings.Contains(body, want) {
			t.Fatalf("expected parallel fetch result %q in HTML, got:\n%s", want, body)
		}
	}

	// Fixed UTC: 2026-07-15T16:30:00Z -> Asia/Manila is Jul 16, 2026, 12:30 AM; America/New_York is Jul 15, 2026, 12:30 PM.
	if !strings.Contains(body, `data-tz="Asia/Manila">Jul 16, 2026`) || !strings.Contains(body, `12:30 AM`) {
		t.Fatalf("expected Asia/Manila formatted timestamp (Jul 16, 2026, 12:30 AM), got:\n%s", body)
	}
	if !strings.Contains(body, `data-tz="America/New_York">Jul 15, 2026`) || !strings.Contains(body, `12:30 PM`) {
		t.Fatalf("expected America/New_York formatted timestamp (Jul 15, 2026, 12:30 PM), got:\n%s", body)
	}

	if !strings.Contains(body, `data-currency="USD">$1,234.50</p>`) {
		t.Fatalf("expected en-US USD currency $1,234.50, got:\n%s", body)
	}
	if !strings.Contains(body, `data-currency="EUR">1.234,50 €</p>`) {
		t.Fatalf("expected de-DE EUR currency 1.234,50 €, got:\n%s", body)
	}

	if !strings.Contains(body, `data-ordinal="two"`) {
		t.Fatalf("expected PluralRules ordinal 'two', got:\n%s", body)
	}
	if !strings.Contains(body, `data-ar-dir="rtl"`) {
		t.Fatalf("expected Intl.Locale('ar-SA') direction 'rtl', got:\n%s", body)
	}

	sum := sha256.Sum256([]byte("/prod/dashboard"))
	wantHash := hex.EncodeToString(sum[:])
	if !strings.Contains(body, fmt.Sprintf(`data-path-hash="%s"`, wantHash)) {
		t.Fatalf("expected data-path-hash=%q in HTML, got:\n%s", wantHash, body)
	}
}

func TestReact19ResponseCacheSingleflight(t *testing.T) {
	ensureBuilt(t)

	var apiHits atomic.Int64
	base := newReactStringHandler()
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		apiHits.Add(1)
		base.ServeHTTP(w, r)
	})

	r := pbssr.New(pbssr.Config{
		Runtime: pbssrruntime.Config{
			Bundle: pbssrruntime.BundleFile("dist/react-string.cjs").WithDevReload(),
		},
		Fetch: fetch.Config{
			AllowFetch: allowFixtureRoutes("GET /api/articles"),
			Handler:    handler,
		},
	})
	defer r.Close()

	cache := pbssr.NewResponseCache(r, pbssr.CacheConfig{
		TTL: time.Minute,
	})
	defer cache.Close()

	const callers = 32
	start := make(chan struct{})
	var wg sync.WaitGroup
	errs := make(chan error, callers)

	for i := range callers {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			<-start
			req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/?topic=singleflight", nil)
			resp, err := cache.Fetch(req, pbssr.FetchOptions{Policy: pbssr.RenderPolicy{Visibility: pbssr.Public}})
			if err != nil {
				errs <- fmt.Errorf("caller %d fetch: %w", id, err)
				return
			}
			body := string(readBody(t, resp))
			if resp.StatusCode != http.StatusOK || !strings.Contains(body, "Deep Dive: singleflight") {
				errs <- fmt.Errorf("caller %d invalid response (%d): %s", id, resp.StatusCode, body)
			}
		}(i)
	}

	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}

	if hits := apiHits.Load(); hits != 1 {
		t.Fatalf("expected underlying /api/articles handler to be hit exactly once, got %d", hits)
	}
}

func TestReact19MemoryPerVMAndSustainedLoad(t *testing.T) {
	ensureBuilt(t)

	runtime.GC()
	var before runtime.MemStats
	runtime.ReadMemStats(&before)

	const poolSize = 4
	r := pbssr.New(pbssr.Config{
		Runtime: pbssrruntime.Config{
			Bundle:          pbssrruntime.BundleFile("dist/react-string.cjs").WithDevReload(),
			PoolSize:        poolSize,
			MaxConcurrent:   poolSize,
			AcquireTimeout:  5 * time.Second,
			MaxRendersPerVM: 50,
		},
		Fetch: fetch.Config{
			AllowFetch: allowFixtureRoutes("GET /api/articles"),
			Handler:    newReactStringHandler(),
		},
	})
	defer r.Close()

	// Warm all 4 VMs concurrently using a barrier so each VM in the pool is initialized.
	warmBarrier := make(chan struct{})
	var warmArrived atomic.Int32
	var warmOnce sync.Once
	warmHandler := http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if warmArrived.Add(1) == poolSize {
			warmOnce.Do(func() { close(warmBarrier) })
		}
		select {
		case <-warmBarrier:
		case <-time.After(5 * time.Second):
		}
		newReactStringHandler().ServeHTTP(w, req)
	})

	var warmWg sync.WaitGroup
	for i := range poolSize {
		warmWg.Add(1)
		go func(id int) {
			defer warmWg.Done()
			req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("http://127.0.0.1/?topic=warm-%d", id), nil)
			resp, err := r.Fetch(req, pbssr.FetchOptions{Policy: pbssr.RenderPolicy{Visibility: pbssr.Public, Isolation: pbssr.IsolationAllowPooled}, Handler: warmHandler})
			if err != nil {
				t.Errorf("warm %d failed: %v", id, err)
				return
			}
			_ = readBody(t, resp)
		}(i)
	}
	warmWg.Wait()

	runtime.GC()
	var afterWarm runtime.MemStats
	runtime.ReadMemStats(&afterWarm)

	heapDeltaBytes := int64(afterWarm.HeapAlloc) - int64(before.HeapAlloc)
	mibPerVM := float64(heapDeltaBytes) / float64(poolSize) / (1024 * 1024)
	t.Logf("React 19 warm pool (%d VMs): HeapAlloc before=%.2f MiB, after=%.2f MiB, delta=%.2f MiB (%.2f MiB/VM)",
		poolSize,
		float64(before.HeapAlloc)/(1024*1024),
		float64(afterWarm.HeapAlloc)/(1024*1024),
		float64(heapDeltaBytes)/(1024*1024),
		mibPerVM,
	)

	const totalRenders = 480
	const workers = 8
	perWorker := totalRenders / workers

	var wg sync.WaitGroup
	errs := make(chan error, totalRenders)
	for w := range workers {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()
			for i := range perWorker {
				req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("http://127.0.0.1/?topic=load-%d-%d", workerID, i), nil)
				resp, err := r.Fetch(req, pbssr.FetchOptions{Policy: pbssr.RenderPolicy{Visibility: pbssr.Public, Isolation: pbssr.IsolationAllowPooled}})
				if err != nil {
					errs <- fmt.Errorf("worker %d iter %d: %w", workerID, i, err)
					return
				}
				body := string(readBody(t, resp))
				if resp.StatusCode != http.StatusOK || !strings.Contains(body, fmt.Sprintf("Deep Dive: load-%d-%d", workerID, i)) {
					errs <- fmt.Errorf("worker %d iter %d unexpected body/status %d", workerID, i, resp.StatusCode)
					return
				}
			}
		}(w)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}

	stats := r.Stats()
	if stats.VMRecycles == 0 {
		t.Fatalf("expected VMRecycles > 0 after %d renders with MaxRendersPerVM=50, got %+v", totalRenders, stats)
	}

	runtime.GC()
	var postLoad runtime.MemStats
	runtime.ReadMemStats(&postLoad)
	t.Logf("React 19 post-load (%d renders, %d VM recycles): HeapAlloc=%.2f MiB, HeapInuse=%.2f MiB",
		totalRenders,
		stats.VMRecycles,
		float64(postLoad.HeapAlloc)/(1024*1024),
		float64(postLoad.HeapInuse)/(1024*1024),
	)
}

type discardResponseWriter struct {
	header http.Header
}

func (d *discardResponseWriter) Header() http.Header         { return d.header }
func (d *discardResponseWriter) Write(p []byte) (int, error) { return len(p), nil }
func (d *discardResponseWriter) WriteHeader(int)             {}
func (d *discardResponseWriter) Flush()                      {}

func BenchmarkReact19ServeFetchStreamingWarm(b *testing.B) {
	ensureBuilt(b)

	r := pbssr.New(pbssr.Config{
		Runtime: pbssrruntime.Config{
			Bundle:        pbssrruntime.BundleFile("dist/react-stream.cjs").WithDevReload(),
			MaxConcurrent: 16,
		},
		Fetch: fetch.Config{
			AllowFetch: allowFixtureRoutes("GET /api/article"),
			Handler:    newReactStreamHandler(),
		},
	})
	defer r.Close()

	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/?id=bench&mode=direct", nil)
	w := &discardResponseWriter{header: make(http.Header)}
	if err := r.ServeFetch(w, req, pbssr.FetchOptions{}); err != nil {
		b.Fatalf("warmup failed: %v", err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		clear(w.header)
		if err := r.ServeFetch(w, req, pbssr.FetchOptions{}); err != nil {
			b.Fatalf("ServeFetch failed: %v", err)
		}
	}
}

func BenchmarkReact19CachedHit(b *testing.B) {
	ensureBuilt(b)

	r := pbssr.New(pbssr.Config{
		Runtime: pbssrruntime.Config{
			Bundle:        pbssrruntime.BundleFile("dist/react-string.cjs").WithDevReload(),
			MaxConcurrent: 16,
		},
		Fetch: fetch.Config{
			AllowFetch: allowFixtureRoutes("GET /api/articles"),
			Handler:    newReactStringHandler(),
		},
	})
	defer r.Close()

	cache := pbssr.NewResponseCache(r, pbssr.CacheConfig{
		TTL: time.Minute,
	})
	defer cache.Close()

	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/?topic=bench-cache", nil)
	resp, err := cache.Fetch(req, pbssr.FetchOptions{Policy: pbssr.RenderPolicy{Visibility: pbssr.Public}})
	if err != nil {
		b.Fatalf("warmup failed: %v", err)
	}
	_ = readBody(b, resp)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := cache.Fetch(req, pbssr.FetchOptions{Policy: pbssr.RenderPolicy{Visibility: pbssr.Public}})
		if err != nil {
			b.Fatalf("Fetch failed: %v", err)
		}
		_, _ = io.Copy(io.Discard, res.Body)
		_ = res.Body.Close()
	}
}

func TestVueSSRInPooledVM(t *testing.T) {
	ensureBuilt(t)
	var count atomic.Int64
	renderer := pbssr.New(pbssr.Config{
		Runtime: pbssrruntime.Config{
			Bundle:   pbssrruntime.BundleFile("dist/vue-app.cjs").WithDevReload(),
			PoolSize: 1,
		},
		Fetch: fetch.Config{
			AllowFetch: allowFixtureRoutes("GET /api/message"),
			Handler: http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]string{"message": fmt.Sprintf("<message %d>", count.Add(1))})
			}),
		},
	})
	defer renderer.Close()
	for i := 1; i <= 2; i++ {
		response, err := renderer.Fetch(httptest.NewRequest("GET", fmt.Sprintf("/vue/%d", i), nil), pbssr.FetchOptions{Policy: pbssr.RenderPolicy{Visibility: pbssr.Public, Isolation: pbssr.IsolationAllowPooled}})
		if err != nil {
			t.Fatal(err)
		}
		body := string(readBody(t, response))
		if !strings.Contains(body, fmt.Sprintf(`data-path="/vue/%d"`, i)) || !strings.Contains(body, fmt.Sprintf("&lt;message %d&gt;", i)) {
			t.Fatalf("unexpected Vue output: %s", body)
		}
	}
	if renderer.Stats().VMCreations != 1 {
		t.Fatalf("pooled VM was not reused: %+v", renderer.Stats())
	}
}

func TestReactDocumentAssetsAndRenderModes(t *testing.T) {
	ensureBuilt(t)

	r := pbssr.New(pbssr.Config{
		Runtime: pbssrruntime.Config{
			Bundle: pbssrruntime.BundleFile("dist/react-document-modes.cjs").WithDevReload(),
		},
	})
	defer r.Close()

	prodTemplate := `<!doctype html>
<html lang="en">
  <head>
    <meta charset="utf-8" />
    <!--pbssr-head--><title>Brand Shell Fallback</title><meta name="robots" content="noindex"><!--/pbssr-head-->
    <script type="module" crossorigin src="/assets/index-ABC123.js"></script>
    <link rel="modulepreload" crossorigin href="/assets/vendor-DEF456.js" />
    <link rel="stylesheet" crossorigin integrity="sha384-css" media="screen" href="/assets/index-GHI789.css" />
  </head>
  <body>
    <div id="root"><!--ssr-outlet--></div>
  </body>
</html>`

	devTemplate := `<!doctype html>
<html lang="en">
  <head>
    <script type="module">import RefreshRuntime from "/@react-refresh"; RefreshRuntime.injectIntoGlobalHook(window);</script>
    <script type="module" src="/@vite/client"></script>
    <link rel="stylesheet" href="/src/index.css" />
  </head>
  <body>
    <div id="root"></div>
    <script type="module" src="/src/main.tsx"></script>
  </body>
</html>`

	t.Run("full-document prod assets and CSP nonce in Goja", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/doc-prod", nil)
		resp, err := r.Fetch(req, pbssr.FetchOptions{
			Context: map[string]any{"template": prodTemplate, "nonce": "goja-nonce-42"},
		})
		if err != nil {
			t.Fatalf("Fetch(/doc-prod) failed: %v", err)
		}
		body := string(readBody(t, resp))
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", resp.StatusCode, body)
		}
		if !strings.HasPrefix(body, "<!doctype html>") {
			t.Fatalf("expected doctype prefix, got:\n%s", body)
		}
		if resp.Header.Get("X-Doc-Kind") != "doc-prod" {
			t.Fatalf("expected X-Doc-Kind=doc-prod, got %q", resp.Header.Get("X-Doc-Kind"))
		}
		for _, want := range []string{
			`<title>Prod Document</title>`,
			`rel="stylesheet"`,
			`href="/assets/index-GHI789.css"`,
			`integrity="sha384-css"`,
			`media="screen"`,
			`rel="modulepreload"`,
			`href="/assets/vendor-DEF456.js"`,
			`src="/assets/index-ABC123.js"`,
			`nonce="goja-nonce-42"`,
			`data-stub-type="function"`,
		} {
			if !strings.Contains(body, want) {
				t.Fatalf("expected %q in prod output, got:\n%s", want, body)
			}
		}
		if strings.Count(body, `/assets/index-ABC123.js`) != 1 {
			t.Fatalf("expected single script insertion, got:\n%s", body)
		}
		if strings.Count(body, `/assets/index-GHI789.css`) != 1 {
			t.Fatalf("expected single stylesheet insertion, got:\n%s", body)
		}
	})

	t.Run("full-document Vite dev inline refresh script ordering in Goja", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/doc-dev", nil)
		resp, err := r.Fetch(req, pbssr.FetchOptions{
			Context: map[string]any{"template": devTemplate, "nonce": "dev-nonce"},
		})
		if err != nil {
			t.Fatalf("Fetch(/doc-dev) failed: %v", err)
		}
		body := string(readBody(t, resp))
		refreshIdx := strings.Index(body, "RefreshRuntime.injectIntoGlobalHook")
		viteClientIdx := strings.Index(body, `src="/@vite/client"`)
		mainIdx := strings.Index(body, `src="/src/main.tsx"`)
		if refreshIdx < 0 || viteClientIdx < 0 || mainIdx < 0 {
			t.Fatalf("missing dev scripts in output:\n%s", body)
		}
		if !(refreshIdx < viteClientIdx && viteClientIdx < mainIdx) {
			t.Fatalf("dev script order broken (refresh=%d, viteClient=%d, main=%d):\n%s", refreshIdx, viteClientIdx, mainIdx, body)
		}
		if !strings.Contains(body, `nonce="dev-nonce"`) {
			t.Fatalf("expected nonce on dev assets:\n%s", body)
		}
	})

	t.Run("renderDocumentMode full, head-only, and shell in Goja", func(t *testing.T) {
		fullResp, err := r.Fetch(httptest.NewRequest(http.MethodGet, "http://127.0.0.1/mode/full", nil), pbssr.FetchOptions{
			Context: map[string]any{"template": prodTemplate},
		})
		if err != nil {
			t.Fatalf("Fetch(/mode/full) failed: %v", err)
		}
		fullBody := string(readBody(t, fullResp))
		if fullResp.StatusCode != http.StatusOK || fullResp.Header.Get("X-Render-Mode") != "full" {
			t.Fatalf("unexpected full response: status=%d header=%q", fullResp.StatusCode, fullResp.Header.Get("X-Render-Mode"))
		}
		if !strings.Contains(fullBody, `<title>Full Mode</title>`) || !strings.Contains(fullBody, `<main>Full Goja Body</main>`) {
			t.Fatalf("unexpected full HTML:\n%s", fullBody)
		}
		if strings.Contains(fullBody, `</script><img`) || !strings.Contains(fullBody, `\u003c/script\u003e`) {
			t.Fatalf("expected escaped bootstrap JSON in full mode:\n%s", fullBody)
		}

		headResp, err := r.Fetch(httptest.NewRequest(http.MethodGet, "http://127.0.0.1/mode/head-only?missing=1", nil), pbssr.FetchOptions{
			Context: map[string]any{"template": prodTemplate},
		})
		if err != nil {
			t.Fatalf("Fetch(/mode/head-only) failed: %v", err)
		}
		headBody := string(readBody(t, headResp))
		if headResp.StatusCode != http.StatusNotFound || headResp.Header.Get("X-Robots-Tag") != "noindex, nofollow" {
			t.Fatalf("unexpected head-only status/headers: %d %v", headResp.StatusCode, headResp.Header)
		}
		if !strings.Contains(headBody, `<title>Private Invite</title>`) || !strings.Contains(headBody, `<div id="root"></div>`) {
			t.Fatalf("unexpected head-only HTML:\n%s", headBody)
		}
		for _, forbidden := range []string{"LEAKED_BODY", "LEAKED_SECRET", "__PB_SSR_DATA__", "Brand Shell Fallback"} {
			if strings.Contains(headBody, forbidden) {
				t.Fatalf("head-only output leaked %q:\n%s", forbidden, headBody)
			}
		}

		shellResp, err := r.Fetch(httptest.NewRequest(http.MethodGet, "http://127.0.0.1/mode/shell", nil), pbssr.FetchOptions{
			Context: map[string]any{"template": prodTemplate},
		})
		if err != nil {
			t.Fatalf("Fetch(/mode/shell) failed: %v", err)
		}
		shellBody := string(readBody(t, shellResp))
		if shellResp.StatusCode != http.StatusOK || shellResp.Header.Get("X-Render-Mode") != "shell" {
			t.Fatalf("unexpected shell status/headers: %d %v", shellResp.StatusCode, shellResp.Header)
		}
		if !strings.Contains(shellBody, `<title>Brand Shell Fallback</title>`) || !strings.Contains(shellBody, `<div id="root"></div>`) {
			t.Fatalf("unexpected shell HTML:\n%s", shellBody)
		}
		if strings.Contains(shellBody, "<!--ssr-outlet-->") || strings.Contains(shellBody, "__PB_SSR_DATA__") {
			t.Fatalf("shell HTML contained outlet or bootstrap:\n%s", shellBody)
		}
	})

	t.Run("fail-fast node:stream stub throws actionable error in Goja", func(t *testing.T) {
		for _, route := range []string{"/stream-fail", "/stream-static-fail"} {
			resp, err := r.Fetch(httptest.NewRequest(http.MethodGet, "http://127.0.0.1"+route, nil), pbssr.FetchOptions{})
			if resp != nil && resp.Body != nil {
				_ = resp.Body.Close()
			}
			if err == nil {
				t.Fatalf("expected fail-fast error on %s, got nil", route)
			}
			var jsErr *pbssrruntime.JSError
			if !errors.As(err, &jsErr) || jsErr.Code != "PBSSR_NODE_STREAM_UNSUPPORTED" {
				t.Fatalf("expected JSError with PBSSR_NODE_STREAM_UNSUPPORTED on %s, got: %v", route, err)
			}
			if !strings.Contains(jsErr.Message, "readable-stream") {
				t.Fatalf("expected actionable readable-stream guidance on %s, got: %s", route, jsErr.Message)
			}
		}
	})
}

// allowFixtureRoutes grants only the methods and paths exercised by a test bundle.
func allowFixtureRoutes(routes ...string) func(*http.Request) bool {
	return func(r *http.Request) bool {
		for _, route := range routes {
			if route == r.Method+" "+r.URL.Path {
				return true
			}
		}
		return false
	}
}
