package fetchtest_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/nedpals/playground/pbssr/fetch/fetchtest"
)

type fakeTB struct {
	testing.TB
	mu            sync.Mutex
	inWorker      atomic.Bool
	workerTBCalls atomic.Int32
	cleanups      []func()
	failed        bool
	logs          []string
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

func (f *fakeTB) noteCall() {
	if f.inWorker.Load() {
		f.workerTBCalls.Add(1)
	}
}

func (f *fakeTB) Fail() {
	f.noteCall()
	f.mu.Lock()
	f.failed = true
	f.mu.Unlock()
}

func (f *fakeTB) FailNow() {
	f.noteCall()
	f.mu.Lock()
	f.failed = true
	f.mu.Unlock()
	panic(errFakeFatal{})
}

func (f *fakeTB) Failed() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.failed
}

func (f *fakeTB) Error(args ...any) {
	f.noteCall()
	f.mu.Lock()
	f.failed = true
	f.logs = append(f.logs, fmt.Sprint(args...))
	f.mu.Unlock()
}

func (f *fakeTB) Errorf(format string, args ...any) {
	f.noteCall()
	f.mu.Lock()
	f.failed = true
	f.logs = append(f.logs, fmt.Sprintf(format, args...))
	f.mu.Unlock()
}

func (f *fakeTB) Fatal(args ...any) {
	f.Error(args...)
	panic(errFakeFatal{})
}

func (f *fakeTB) Fatalf(format string, args ...any) {
	f.Errorf(format, args...)
	panic(errFakeFatal{})
}

func (f *fakeTB) Log(args ...any) {
	f.noteCall()
	f.mu.Lock()
	f.logs = append(f.logs, fmt.Sprint(args...))
	f.mu.Unlock()
}

func (f *fakeTB) Logf(format string, args ...any) {
	f.noteCall()
	f.mu.Lock()
	f.logs = append(f.logs, fmt.Sprintf(format, args...))
	f.mu.Unlock()
}

func (f *fakeTB) allLogs() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.logs, "\n")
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

type errFakeFatal struct{}

func TestStrictUnmatchedHandlerReportsOnCleanupNotWorkerGoroutine(t *testing.T) {
	t.Parallel()

	t.Run("strict default records unexpected request and fails on cleanup", func(t *testing.T) {
		t.Parallel()
		fake := newFakeTB(t)
		h := fetchtest.New(fake)
		h.JSON("GET /api/posts", []string{"ok"})

		var rec *httptest.ResponseRecorder
		done := make(chan struct{})
		go func() {
			defer close(done)
			fake.inWorker.Store(true)
			defer fake.inWorker.Store(false)

			req := httptest.NewRequest(http.MethodGet, "/api/unregistered?secret=TOP_SECRET_VALUE", nil)
			req.Header.Set("Authorization", "Bearer TOP_SECRET_BEARER")
			rec = httptest.NewRecorder()
			h.ServeHTTP(rec, req)
		}()
		<-done

		if fake.workerTBCalls.Load() != 0 {
			t.Fatalf("testing.TB was called %d times from worker goroutine, want 0", fake.workerTBCalls.Load())
		}
		if fake.Failed() {
			t.Fatal("fakeTB should not be failed before cleanup")
		}
		if rec.Code != fetchtest.DefaultUnmatchedStatus {
			t.Fatalf("status = %d, want %d", rec.Code, fetchtest.DefaultUnmatchedStatus)
		}
		if strings.Contains(rec.Body.String(), "TOP_SECRET") {
			t.Fatalf("unmatched HTTP response leaked secret: %q", rec.Body.String())
		}
		if len(h.UnexpectedCalls()) != 1 {
			t.Fatalf("UnexpectedCalls = %d, want 1", len(h.UnexpectedCalls()))
		}
		if h.UnexpectedCalls()[0].Matched {
			t.Fatal("expected Matched=false on unexpected call")
		}

		// Cleanup runs on the test goroutine and reports the failure with redaction.
		fake.runCleanups()

		if !fake.Failed() {
			t.Fatal("expected cleanup to fail test on unexpected request")
		}
		logs := fake.allLogs()
		if !strings.Contains(logs, "1 unexpected HTTP request(s)") || !strings.Contains(logs, "GET /api/unregistered?secret=[REDACTED]") {
			t.Fatalf("unexpected cleanup diagnostic: %q", logs)
		}
		if strings.Contains(logs, "TOP_SECRET") {
			t.Fatalf("cleanup diagnostic leaked secret: %q", logs)
		}
	})

	t.Run("WithAllowUnexpected suppresses cleanup failure but still returns error status", func(t *testing.T) {
		t.Parallel()
		fake := newFakeTB(t)
		h := fetchtest.New(fake, fetchtest.WithAllowUnexpected(), fetchtest.WithUnmatchedStatus(http.StatusTeapot))

		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/missing", nil))

		if rec.Code != http.StatusTeapot {
			t.Fatalf("status = %d, want %d", rec.Code, http.StatusTeapot)
		}
		if len(h.UnexpectedCalls()) != 1 {
			t.Fatalf("UnexpectedCalls = %d, want 1", len(h.UnexpectedCalls()))
		}
		fake.runCleanups()
		if fake.Failed() {
			t.Fatalf("unexpected cleanup failure with WithAllowUnexpected: %s", fake.allLogs())
		}
	})
}

func TestStrictUnmatchedTransportNeverFallsThroughToNetwork(t *testing.T) {
	t.Parallel()

	fake := newFakeTB(t)
	tr := fetchtest.NewTransport(fake)
	tr.JSON("GET https://api.example/ok", map[string]bool{"ok": true})

	client := &http.Client{Transport: tr}

	var resp *http.Response
	var rtErr error
	done := make(chan struct{})
	go func() {
		defer close(done)
		fake.inWorker.Store(true)
		defer fake.inWorker.Store(false)

		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://unreachable.invalid/private?api_key=SECRET_KEY_123", nil)
		if err != nil {
			rtErr = err
			return
		}
		req.Header.Set("Cookie", "session=SECRET_COOKIE_456")
		resp, rtErr = client.Do(req)
	}()
	<-done

	if fake.workerTBCalls.Load() != 0 {
		t.Fatalf("testing.TB was called %d times from RoundTrip worker goroutine, want 0", fake.workerTBCalls.Load())
	}
	if resp != nil {
		resp.Body.Close()
		t.Fatal("expected nil response on unmatched outbound request")
	}
	if !errors.Is(rtErr, fetchtest.ErrUnexpectedRequest) {
		t.Fatalf("err = %v, want errors.Is(_, ErrUnexpectedRequest)", rtErr)
	}
	var unexpErr *fetchtest.UnexpectedRequestError
	if !errors.As(rtErr, &unexpErr) {
		t.Fatalf("err = %T (%v), want *UnexpectedRequestError", rtErr, rtErr)
	}
	if strings.Contains(unexpErr.Error(), "SECRET_KEY_123") || strings.Contains(unexpErr.Error(), "SECRET_COOKIE_456") {
		t.Fatalf("UnexpectedRequestError leaked secret: %q", unexpErr.Error())
	}
	if !strings.Contains(unexpErr.Error(), "api_key=[REDACTED]") {
		t.Fatalf("expected redacted query key in error: %q", unexpErr.Error())
	}

	fake.runCleanups()
	if !fake.Failed() {
		t.Fatal("expected cleanup failure for unexpected outbound request")
	}
	if strings.Contains(fake.allLogs(), "SECRET_") {
		t.Fatalf("cleanup diagnostic leaked secret: %q", fake.allLogs())
	}
}

func TestRouteMatchingStrictQueryMethodsAndOptions(t *testing.T) {
	t.Parallel()

	t.Run("strict path and query matching by default", func(t *testing.T) {
		t.Parallel()
		h := fetchtest.New(t, fetchtest.WithAllowUnexpected())
		h.JSON("GET /api/posts", []string{"all"}).WithHeader("X-Source", "exact")
		h.JSON("GET /api/posts?page=1", []string{"p1"}).WithStatus(http.StatusCreated)
		h.Text("/api/readonly", "read-only")

		check := func(method, target string, wantStatus int, wantBody string) {
			t.Helper()
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest(method, target, nil))
			if rec.Code != wantStatus {
				t.Fatalf("%s %s status = %d, want %d (body=%q)", method, target, rec.Code, wantStatus, rec.Body.String())
			}
			if wantBody != "" && rec.Body.String() != wantBody {
				t.Fatalf("%s %s body = %q, want %q", method, target, rec.Body.String(), wantBody)
			}
		}

		// Exact method + exact path (no query).
		check(http.MethodGet, "/api/posts", http.StatusOK, `["all"]`)
		// Explicit GET does not grant HEAD or POST.
		check(http.MethodHead, "/api/posts", fetchtest.DefaultUnmatchedStatus, "")
		check(http.MethodPost, "/api/posts", fetchtest.DefaultUnmatchedStatus, "")
		// Unexpected query string is rejected by default.
		check(http.MethodGet, "/api/posts?page=2", fetchtest.DefaultUnmatchedStatus, "")
		// Exact query match works.
		check(http.MethodGet, "/api/posts?page=1", http.StatusCreated, `["p1"]`)

		// Method-less route matches GET and HEAD (omitting body for HEAD), rejects POST.
		check(http.MethodGet, "/api/readonly", http.StatusOK, "read-only")
		recHead := httptest.NewRecorder()
		h.ServeHTTP(recHead, httptest.NewRequest(http.MethodHead, "/api/readonly", nil))
		if recHead.Code != http.StatusOK || recHead.Body.Len() != 0 {
			t.Fatalf("HEAD /api/readonly code=%d body=%q, want 200 empty", recHead.Code, recHead.Body.String())
		}
		check(http.MethodPost, "/api/readonly", fetchtest.DefaultUnmatchedStatus, "")
	})

	t.Run("WithPathFallback matches pbssr-check query fallback", func(t *testing.T) {
		t.Parallel()
		h := fetchtest.New(t, fetchtest.WithPathFallback())
		h.Text("/api/items", "default-items")
		h.Text("/api/items?page=2", "page-2")

		rec1 := httptest.NewRecorder()
		h.ServeHTTP(rec1, httptest.NewRequest(http.MethodGet, "/api/items?page=2", nil))
		if rec1.Code != http.StatusOK || rec1.Body.String() != "page-2" {
			t.Fatalf("exact query got %d %q, want 200 page-2", rec1.Code, rec1.Body.String())
		}

		rec2 := httptest.NewRecorder()
		h.ServeHTTP(rec2, httptest.NewRequest(http.MethodGet, "/api/items?page=99", nil))
		if rec2.Code != http.StatusOK || rec2.Body.String() != "default-items" {
			t.Fatalf("fallback query got %d %q, want 200 default-items", rec2.Code, rec2.Body.String())
		}
	})

	t.Run("absolute URL host normalization, custom matchers, and Transport.Error", func(t *testing.T) {
		t.Parallel()
		tr := fetchtest.NewTransport(t)
		tr.JSON("GET https://API.Example.COM:443/v1/items", map[string]int{"n": 3}).
			AddHeader("X-Multi", "a").
			AddHeader("X-Multi", "b")
		netErr := errors.New("simulated connection reset")
		tr.Error("POST https://api.example.com/v1/fail", netErr)
		tr.MatchFunc(func(r *http.Request) bool {
			return r.URL.Path == "/dynamic"
		}, func(r *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusAccepted,
				Header:     http.Header{"X-Dyn": {"yes"}},
				Body:       io.NopCloser(strings.NewReader("dyn:" + r.URL.RawQuery)),
				Request:    r,
			}, nil
		})

		req1, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://api.example.com/v1/items", nil)
		res1, err := tr.RoundTrip(req1)
		if err != nil {
			t.Fatalf("RoundTrip ok: %v", err)
		}
		defer res1.Body.Close()
		if res1.StatusCode != http.StatusOK || strings.Join(res1.Header.Values("X-Multi"), ",") != "a,b" {
			t.Fatalf("res1 status=%d headers=%v", res1.StatusCode, res1.Header)
		}

		req2, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, "https://api.example.com/v1/fail", strings.NewReader("payload"))
		if _, err := tr.RoundTrip(req2); !errors.Is(err, netErr) {
			t.Fatalf("RoundTrip error = %v, want %v", err, netErr)
		}

		req3, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://any.example/dynamic?k=v", nil)
		res3, err := tr.RoundTrip(req3)
		if err != nil {
			t.Fatalf("RoundTrip dynamic: %v", err)
		}
		defer res3.Body.Close()
		b, _ := io.ReadAll(res3.Body)
		if res3.StatusCode != http.StatusAccepted || string(b) != "dyn:k=v" {
			t.Fatalf("dynamic got %d %q", res3.StatusCode, string(b))
		}

		tr.AssertCalled("GET https://api.example.com/v1/items", 1)
		tr.AssertCalled("POST https://api.example.com/v1/fail", 1)
		tr.AssertNotCalled("DELETE https://api.example.com/v1/items")
	})
}

func TestPBSSRCheckJSONFixtureCompatibility(t *testing.T) {
	t.Parallel()

	fixtureJSON := `{
		"/api/text": {
			"status": 200,
			"headers": { "content-type": "text/plain" },
			"body": "hello-text"
		},
		"/api/posts": {
			"status": 201,
			"body": { "items": [{ "id": 1, "title": "First" }] }
		},
		"/api/default-status": {
			"body": [1, 2, 3]
		},
		"/api/empty": {
			"status": 204
		},
		"POST /api/items": {
			"status": 201,
			"headers": { "X-Created": "yes" },
			"body": { "id": 99 }
		}
	}`

	// 1. ParseFixtures + pure FixtureSet.Handler() (zero testing.TB coupling).
	set, err := fetchtest.ParseFixtures([]byte(fixtureJSON))
	if err != nil {
		t.Fatalf("ParseFixtures: %v", err)
	}
	if len(set.Fixtures()) != 5 {
		t.Fatalf("Fixtures len = %d, want 5", len(set.Fixtures()))
	}

	pureHandler := set.Handler()
	recText := httptest.NewRecorder()
	pureHandler.ServeHTTP(recText, httptest.NewRequest(http.MethodGet, "/api/text?ignored=1", nil))
	if recText.Code != http.StatusOK || recText.Header().Get("Content-Type") != "text/plain" || recText.Body.String() != "hello-text" {
		t.Fatalf("text fixture: code=%d ct=%q body=%q", recText.Code, recText.Header().Get("Content-Type"), recText.Body.String())
	}

	recPosts := httptest.NewRecorder()
	pureHandler.ServeHTTP(recPosts, httptest.NewRequest(http.MethodGet, "/api/posts", nil))
	if recPosts.Code != http.StatusCreated || recPosts.Header().Get("Content-Type") != "application/json" || !strings.Contains(recPosts.Body.String(), `"First"`) {
		t.Fatalf("posts fixture: code=%d ct=%q body=%q", recPosts.Code, recPosts.Header().Get("Content-Type"), recPosts.Body.String())
	}

	// Method-less entry matches GET and HEAD, not POST.
	if !set.MatchWithPathFallback(httptest.NewRequest(http.MethodGet, "/api/posts?q=1", nil)) {
		t.Fatal("expected GET /api/posts?q=1 to match with path fallback")
	}
	if !set.MatchWithPathFallback(httptest.NewRequest(http.MethodHead, "/api/posts", nil)) {
		t.Fatal("expected HEAD /api/posts to match")
	}
	if set.MatchWithPathFallback(httptest.NewRequest(http.MethodPost, "/api/posts", nil)) {
		t.Fatal("expected POST /api/posts NOT to match method-less fixture")
	}
	if !set.Match(httptest.NewRequest(http.MethodPost, "/api/items", nil)) {
		t.Fatal("expected POST /api/items to match explicit POST fixture")
	}

	// 2. LoadFS via fstest.MapFS and LoadFile from disk on Handler & Transport.
	mfs := fstest.MapFS{
		"fixtures.json": &fstest.MapFile{Data: []byte(fixtureJSON)},
	}
	hFS := fetchtest.New(t)
	hFS.LoadFS(mfs, "fixtures.json")

	recDefault := httptest.NewRecorder()
	hFS.ServeHTTP(recDefault, httptest.NewRequest(http.MethodGet, "/api/default-status", nil))
	if recDefault.Code != http.StatusOK || recDefault.Header().Get("Content-Type") != "application/json" || recDefault.Body.String() != "[1, 2, 3]" {
		t.Fatalf("default-status: code=%d ct=%q body=%q", recDefault.Code, recDefault.Header().Get("Content-Type"), recDefault.Body.String())
	}

	recEmpty := httptest.NewRecorder()
	hFS.ServeHTTP(recEmpty, httptest.NewRequest(http.MethodGet, "/api/empty", nil))
	if recEmpty.Code != http.StatusNoContent || recEmpty.Body.Len() != 0 {
		t.Fatalf("empty: code=%d body=%q", recEmpty.Code, recEmpty.Body.String())
	}

	filePath := filepath.Join(t.TempDir(), "fixtures.json")
	if err := os.WriteFile(filePath, []byte(fixtureJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	trFile := fetchtest.NewTransport(t)
	trFile.LoadFile(filePath)
	reqPost, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, "https://api.example/api/items", nil)
	resPost, err := trFile.RoundTrip(reqPost)
	if err != nil {
		t.Fatalf("Transport LoadFile POST: %v", err)
	}
	defer resPost.Body.Close()
	if resPost.StatusCode != http.StatusCreated || resPost.Header.Get("X-Created") != "yes" {
		t.Fatalf("POST /api/items got %d headers=%v", resPost.StatusCode, resPost.Header)
	}

	// 3. Invalid fixture inputs produce explicit errors.
	for _, bad := range []struct {
		name string
		json string
	}{
		{"invalid json", `{not-json`},
		{"null root", `null`},
		{"invalid status", `{"/a":{"status":999}}`},
		{"lowercase method", `{"get /a":{"status":200}}`},
		{"bad target", `{"GET relative":{"status":200}}`},
		{"fragment", `{"GET /a#frag":{"status":200}}`},
		{"userinfo", `{"GET https://user:pass@example.com/a":{"status":200}}`},
		{"duplicate normalized", `{"GET https://EXAMPLE.com:443/a":{},"GET https://example.com/a":{}}`},
	} {
		t.Run("invalid/"+bad.name, func(t *testing.T) {
			if _, err := fetchtest.ParseFixtures([]byte(bad.json)); err == nil {
				t.Fatalf("expected error for %s", bad.name)
			}
		})
	}
}

func TestConcurrentRecordingSnapshotsAndCounts(t *testing.T) {
	t.Parallel()

	h := fetchtest.New(t)
	h.JSON("GET /api/a", map[string]string{"v": "a"})
	h.JSON("POST /api/b", map[string]string{"v": "b"})

	const workers = 16
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := range workers {
		go func(i int) {
			defer wg.Done()
			if i%2 == 0 {
				rec := httptest.NewRecorder()
				req := httptest.NewRequest(http.MethodGet, "/api/a", nil)
				req.Header.Set("X-Worker", fmt.Sprintf("%d", i))
				h.ServeHTTP(rec, req)
			} else {
				rec := httptest.NewRecorder()
				req := httptest.NewRequest(http.MethodPost, "/api/b", strings.NewReader(fmt.Sprintf("body-%d", i)))
				h.ServeHTTP(rec, req)
			}
		}(i)
	}
	wg.Wait()

	h.AssertCalled("GET /api/a", workers/2)
	h.AssertCalled("POST /api/b", workers/2)
	h.AssertNotCalled("DELETE /api/a")
	if got := h.Count("GET", "/api/a"); got != workers/2 {
		t.Fatalf("Count(GET, /api/a) = %d, want %d", got, workers/2)
	}
	if got := h.Count("", "/api/b"); got != workers/2 {
		t.Fatalf("Count('', /api/b) = %d, want %d", got, workers/2)
	}

	calls := h.Calls()
	if len(calls) != workers {
		t.Fatalf("len(Calls) = %d, want %d", len(calls), workers)
	}
	// Mutating returned snapshot must not mutate internal state.
	calls[0].Headers.Set("X-Mutated", "yes")
	if len(calls[0].Body) > 0 {
		calls[0].Body[0] = '!'
	}
	again := h.Calls()
	if again[0].Headers.Get("X-Mutated") != "" {
		t.Fatal("mutating snapshot header affected recorder state")
	}

	h.Reset()
	if len(h.Calls()) != 0 {
		t.Fatalf("Calls after Reset = %d, want 0", len(h.Calls()))
	}
	// Fixtures remain registered after Reset.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/a", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status after Reset = %d, want 200", rec.Code)
	}
	h.AssertCalled("GET /api/a", 1)
}

func TestBoundedBodyCaptureAndCustomHandlerRestoration(t *testing.T) {
	t.Parallel()

	payload := bytes.Repeat([]byte("abcdefghij"), 10) // 100 bytes

	t.Run("Handler truncates snapshot at limit while custom handler reads full body", func(t *testing.T) {
		t.Parallel()
		h := fetchtest.New(t, fetchtest.WithMaxRecordedBodyBytes(16))
		h.Status("POST /static", http.StatusNoContent)

		var handlerSaw []byte
		h.HandleFunc("POST /custom", func(w http.ResponseWriter, r *http.Request) {
			var err error
			handlerSaw, err = io.ReadAll(r.Body)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			w.WriteHeader(http.StatusOK)
		})

		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/static", bytes.NewReader(payload)))
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/custom", bytes.NewReader(payload)))
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/static", strings.NewReader("short")))

		calls := h.Calls()
		if len(calls) != 3 {
			t.Fatalf("len(calls) = %d, want 3", len(calls))
		}
		if !calls[0].BodyTruncated || !bytes.Equal(calls[0].Body, payload[:16]) {
			t.Fatalf("static call body=%q truncated=%v, want %q true", calls[0].Body, calls[0].BodyTruncated, payload[:16])
		}
		if !calls[1].BodyTruncated || !bytes.Equal(calls[1].Body, payload[:16]) {
			t.Fatalf("custom call body=%q truncated=%v, want %q true", calls[1].Body, calls[1].BodyTruncated, payload[:16])
		}
		if !bytes.Equal(handlerSaw, payload) {
			t.Fatalf("custom handler saw %d bytes, want full %d bytes", len(handlerSaw), len(payload))
		}
		if calls[2].BodyTruncated || string(calls[2].Body) != "short" {
			t.Fatalf("short call body=%q truncated=%v, want 'short' false", calls[2].Body, calls[2].BodyTruncated)
		}
	})

	t.Run("Transport truncates snapshot while custom RoundTripFunc reads full body", func(t *testing.T) {
		t.Parallel()
		tr := fetchtest.NewTransport(t, fetchtest.WithMaxRecordedBodyBytes(0))
		var transportSaw []byte
		tr.HandleFunc("POST https://api.example/upload", func(r *http.Request) (*http.Response, error) {
			defer r.Body.Close()
			var err error
			transportSaw, err = io.ReadAll(r.Body)
			if err != nil {
				return nil, err
			}
			return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody, Request: r}, nil
		})

		req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, "https://api.example/upload", bytes.NewReader(payload))
		res, err := tr.RoundTrip(req)
		if err != nil {
			t.Fatalf("RoundTrip: %v", err)
		}
		res.Body.Close()

		if !bytes.Equal(transportSaw, payload) {
			t.Fatalf("transport saw %d bytes, want %d", len(transportSaw), len(payload))
		}
		calls := tr.Calls()
		if len(calls) != 1 || len(calls[0].Body) != 0 || !calls[0].BodyTruncated {
			t.Fatalf("zero-limit snapshot = len:%d truncated:%v, want 0 true", len(calls[0].Body), calls[0].BodyTruncated)
		}
	})
}

func TestRedactionInAllDefaultDiagnostics(t *testing.T) {
	t.Parallel()

	secrets := []string{
		"SECRET_COOKIE_VAL",
		"SECRET_COOKIE2_VAL",
		"SECRET_AUTH_TOKEN",
		"SECRET_PROXY_TOKEN",
		"SECRET_QUERY_VAL",
		"SECRET_BARE_QUERY",
		"SECRET_PATTERN_VAL",
	}

	fake := newFakeTB(t)
	h := fetchtest.New(fake)
	h.JSON("GET /api/ok?token=SECRET_QUERY_VAL&SECRET_BARE_QUERY", map[string]bool{"ok": true})

	// 1. Matched request with credentials + sensitive query.
	reqOK := httptest.NewRequest(http.MethodGet, "/api/ok?token=SECRET_QUERY_VAL&SECRET_BARE_QUERY", nil)
	reqOK.Header.Set("Cookie", "sid=SECRET_COOKIE_VAL")
	reqOK.Header.Set("Cookie2", "$Version=1; sid=SECRET_COOKIE2_VAL")
	reqOK.Header.Set("Authorization", "Bearer SECRET_AUTH_TOKEN")
	reqOK.Header.Set("Proxy-Authorization", "Basic SECRET_PROXY_TOKEN")
	reqOK.Header.Set("X-Safe", "visible-value")
	h.ServeHTTP(httptest.NewRecorder(), reqOK)

	// Explicit inspection of captured headers still exposes credentials for intentional assertions.
	calls := h.Calls()
	if len(calls) != 1 {
		t.Fatalf("len(calls) = %d, want 1", len(calls))
	}
	if calls[0].Headers.Get("Authorization") != "Bearer SECRET_AUTH_TOKEN" ||
		calls[0].Headers.Get("Cookie") != "sid=SECRET_COOKIE_VAL" ||
		calls[0].Headers.Get("Cookie2") != "$Version=1; sid=SECRET_COOKIE2_VAL" ||
		calls[0].Headers.Get("Proxy-Authorization") != "Basic SECRET_PROXY_TOKEN" {
		t.Fatalf("expected captured credentials to be explicitly inspectable, got %v", calls[0].Headers)
	}

	// RedactedHeaders strips all sensitive headers while keeping safe ones.
	redactedHdr := calls[0].RedactedHeaders()
	for _, k := range []string{"Cookie", "Cookie2", "Authorization", "Proxy-Authorization"} {
		if got := redactedHdr.Get(k); got != "[REDACTED]" {
			t.Errorf("RedactedHeaders[%q] = %q, want [REDACTED]", k, got)
		}
	}
	if got := redactedHdr.Get("X-Safe"); got != "visible-value" {
		t.Errorf("RedactedHeaders[X-Safe] = %q, want visible-value", got)
	}

	// Request.String() redacts query values and bare query tokens.
	if s := calls[0].String(); s != "GET /api/ok?token=[REDACTED]&[REDACTED]" {
		t.Fatalf("Request.String() = %q, want %q", s, "GET /api/ok?token=[REDACTED]&[REDACTED]")
	}

	// 2. Unmatched request + failing AssertCalled / AssertNotCalled / AssertNoUnexpected / Cleanup.
	reqBad := httptest.NewRequest(http.MethodPost, "/api/unmatched?api_key=SECRET_QUERY_VAL", nil)
	reqBad.Header.Set("Authorization", "Bearer SECRET_AUTH_TOKEN")
	recBad := httptest.NewRecorder()
	h.ServeHTTP(recBad, reqBad)

	h.AssertCalled("GET /api/missing?secret=SECRET_PATTERN_VAL", 1)
	h.AssertNotCalled("GET /api/ok?token=SECRET_QUERY_VAL&SECRET_BARE_QUERY")
	h.AssertNoUnexpected()
	fake.runCleanups()

	combined := strings.Join([]string{
		calls[0].String(),
		recBad.Body.String(),
		fake.allLogs(),
		fetchtest.RedactPattern("GET https://user:SECRET_AUTH_TOKEN@api.example/x?k=SECRET_QUERY_VAL"),
	}, "\n")

	for _, secret := range secrets {
		if strings.Contains(combined, secret) {
			t.Fatalf("default diagnostic leaked %q in:\n%s", secret, combined)
		}
	}
}

func TestBarrierDeterministicSyncAndCancellation(t *testing.T) {
	t.Parallel()

	t.Run("WaitInFlight, ReleaseOne, and Release", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		b := fetchtest.NewBarrier()
		h := fetchtest.New(t)
		h.Text("GET /api/slow", "done").WithBarrier(b)

		results := make(chan int, 2)
		for range 2 {
			go func() {
				rec := httptest.NewRecorder()
				h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/slow", nil))
				results <- rec.Code
			}()
		}

		if err := b.WaitInFlight(ctx, 2); err != nil {
			t.Fatalf("WaitInFlight(2): %v", err)
		}
		if b.Arrivals() != 2 || b.InFlight() != 2 {
			t.Fatalf("arrivals=%d inFlight=%d, want 2 2", b.Arrivals(), b.InFlight())
		}

		b.ReleaseOne()
		if code := <-results; code != http.StatusOK {
			t.Fatalf("first released status = %d, want 200", code)
		}
		b.Release()
		b.Release() // idempotent
		if code := <-results; code != http.StatusOK {
			t.Fatalf("second released status = %d, want 200", code)
		}
	})

	t.Run("cancellation observed deterministically on Handler and Transport", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		b := fetchtest.NewBarrier()
		tr := fetchtest.NewTransport(t)
		tr.Text("GET https://api.example/slow", "never").WithBarrier(b)

		reqCtx, reqCancel := context.WithCancel(ctx)
		errCh := make(chan error, 1)
		go func() {
			req, _ := http.NewRequestWithContext(reqCtx, http.MethodGet, "https://api.example/slow", nil)
			_, err := tr.RoundTrip(req)
			errCh <- err
		}()

		if err := b.WaitStarted(ctx); err != nil {
			t.Fatalf("WaitStarted: %v", err)
		}
		reqCancel()
		if err := b.WaitCanceled(ctx); err != nil {
			t.Fatalf("WaitCanceled: %v", err)
		}
		if err := <-errCh; !errors.Is(err, context.Canceled) {
			t.Fatalf("RoundTrip err = %v, want context.Canceled", err)
		}
		if b.Canceled() != 1 {
			t.Fatalf("b.Canceled() = %d, want 1", b.Canceled())
		}
	})

	t.Run("cleanup auto-releases attached barriers so failed tests never leak goroutines", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		fake := newFakeTB(t)
		b := fetchtest.NewBarrier()
		h := fetchtest.New(fake)
		h.Text("GET /api/blocked", "unblocked").WithBarrier(b)

		done := make(chan struct{})
		go func() {
			defer close(done)
			h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/blocked", nil))
		}()

		if err := b.WaitStarted(ctx); err != nil {
			t.Fatalf("WaitStarted: %v", err)
		}
		fake.runCleanups()

		select {
		case <-done:
		case <-ctx.Done():
			t.Fatal("blocked handler goroutine did not exit after cleanup")
		}
	})
}

func TestStandardHTTPTestServerCompatibility(t *testing.T) {
	t.Parallel()

	api := fetchtest.New(t)
	api.JSON("GET /api/ping", map[string]string{"pong": "yes"})

	srv := httptest.NewServer(api)
	defer srv.Close()

	res, err := srv.Client().Get(srv.URL + "/api/ping")
	if err != nil {
		t.Fatalf("GET /api/ping: %v", err)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	if res.StatusCode != http.StatusOK || string(body) != `{"pong":"yes"}` {
		t.Fatalf("got %d %q", res.StatusCode, string(body))
	}

	api.AssertCalled("GET /api/ping", 1)
	api.AssertNotCalled("POST /api/ping")
}

func TestConvenienceRegistrationHelpersOnHandlerAndTransport(t *testing.T) {
	t.Parallel()

	// Handler convenience methods: Bytes, Respond, Handle, Match, LoadJSON, AddFixtures.
	h := fetchtest.New(t)
	h.Bytes("GET /bin", "application/octet-stream", []byte{0x01, 0x02, 0x03})
	h.Respond("GET /resp", fetchtest.Response{
		Status:  http.StatusAccepted,
		Headers: http.Header{"X-Mode": {"custom"}},
		Body:    []byte("accepted"),
	})
	h.Handle("GET /custom-h", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, "from-handler")
	}))
	h.Match(func(r *http.Request) bool { return strings.HasPrefix(r.URL.Path, "/prefix/") },
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, r.URL.Path)
		}))
	h.LoadJSON([]byte(`{"/json-loaded":{"status":200,"body":"loaded"}}`))

	set, err := fetchtest.ParseFixtures([]byte(`{"GET /from-set":{"status":200,"body":{"ok":true}}}`))
	if err != nil {
		t.Fatalf("ParseFixtures: %v", err)
	}
	h.AddFixtures(set)

	for _, tc := range []struct {
		target string
		status int
		body   string
	}{
		{"/bin", http.StatusOK, "\x01\x02\x03"},
		{"/resp", http.StatusAccepted, "accepted"},
		{"/custom-h", http.StatusCreated, "from-handler"},
		{"/prefix/42", http.StatusOK, "/prefix/42"},
		{"/json-loaded", http.StatusOK, "loaded"},
		{"/from-set", http.StatusOK, `{"ok":true}`},
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tc.target, nil))
		if rec.Code != tc.status || rec.Body.String() != tc.body {
			t.Fatalf("Handler %s got %d %q, want %d %q", tc.target, rec.Code, rec.Body.String(), tc.status, tc.body)
		}
	}
	if got := h.CountPattern("GET /bin"); got != 1 {
		t.Fatalf("Handler.CountPattern = %d, want 1", got)
	}
	h.AssertNoUnexpected()

	// Transport convenience methods: Bytes, Status, Respond, Handle, Match, LoadJSON, LoadFS, AddFixtures, Count, Reset.
	tr := fetchtest.NewTransport(t)
	tr.Bytes("GET https://ex.test/bin", "application/octet-stream", []byte{0xde, 0xad})
	tr.Status("DELETE https://ex.test/item", http.StatusNoContent)
	tr.Respond("GET https://ex.test/resp", fetchtest.Response{
		Status:  http.StatusCreated,
		Headers: http.Header{"X-Tr": {"ok"}},
		Body:    []byte("created"),
	})
	tr.Handle("GET https://ex.test/rt", fetchtest.RoundTripFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("rt-ok")), Request: r}, nil
	}))
	tr.Match(func(r *http.Request) bool { return r.URL.Path == "/matched" },
		fetchtest.RoundTripFunc(func(r *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("matched")), Request: r}, nil
		}))
	tr.LoadJSON([]byte(`{"GET https://ex.test/lj":{"body":"lj"}}`))
	tr.LoadFS(fstest.MapFS{"f.json": &fstest.MapFile{Data: []byte(`{"GET https://ex.test/lfs":{"body":"lfs"}}`)}}, "f.json")
	tr.AddFixtures(set)

	for _, tc := range []struct {
		method string
		url    string
		status int
		body   string
	}{
		{http.MethodGet, "https://ex.test/bin", http.StatusOK, "\xde\xad"},
		{http.MethodDelete, "https://ex.test/item", http.StatusNoContent, ""},
		{http.MethodGet, "https://ex.test/resp", http.StatusCreated, "created"},
		{http.MethodGet, "https://ex.test/rt", http.StatusOK, "rt-ok"},
		{http.MethodGet, "https://any.test/matched", http.StatusOK, "matched"},
		{http.MethodGet, "https://ex.test/lj", http.StatusOK, "lj"},
		{http.MethodGet, "https://ex.test/lfs", http.StatusOK, "lfs"},
		{http.MethodGet, "https://ex.test/from-set", http.StatusOK, `{"ok":true}`},
	} {
		req, _ := http.NewRequestWithContext(t.Context(), tc.method, tc.url, nil)
		res, err := tr.RoundTrip(req)
		if err != nil {
			t.Fatalf("Transport %s %s: %v", tc.method, tc.url, err)
		}
		raw, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if res.StatusCode != tc.status || string(raw) != tc.body {
			t.Fatalf("Transport %s %s got %d %q, want %d %q", tc.method, tc.url, res.StatusCode, string(raw), tc.status, tc.body)
		}
	}

	if got := tr.Count(http.MethodGet, "https://ex.test/bin"); got != 1 {
		t.Fatalf("Transport.Count = %d, want 1", got)
	}
	if got := tr.CountPattern("DELETE https://ex.test/item"); got != 1 {
		t.Fatalf("Transport.CountPattern = %d, want 1", got)
	}
	tr.AssertNoUnexpected()
	tr.Reset()
	if len(tr.Calls()) != 0 {
		t.Fatalf("Transport.Calls after Reset = %d, want 0", len(tr.Calls()))
	}
}
