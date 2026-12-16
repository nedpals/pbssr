package pbssr

import (
	"context"
	"errors"
	"fmt"
	"github.com/nedpals/playground/pbssr/fetch"
	"github.com/nedpals/playground/pbssr/runtime"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestHandlerRoutesDocumentsActionsAndSubrequests(t *testing.T) {
	mux := http.NewServeMux()
	r := New(Config{
		Runtime: runtime.Config{
			Bundle: runtime.BundleBytes("", []byte(`globalThis.__PB_SSR__={async fetch(req,ctx){
  if(new URL(req.url).pathname==='/loop') return fetch('/loop');
  if(req.method==='POST') return new Response(null,{status:303,headers:{location:'/done','set-cookie':'saved=1'}});
  return new Response(ctx.title+':'+await(await fetch('/api/message')).text(),{headers:{'content-type':'text/html','set-cookie':'rendered=1'}});
 }};`)).WithDevReload(),
		},
		Fetch: fetch.Config{
			AllowFetch: allowFixtureRoutes("GET /loop", "GET /api/message"),
			Handler:    mux,
		},
	})
	defer r.Close()
	mux.HandleFunc("/api/message", func(w http.ResponseWriter, req *http.Request) { fmt.Fprint(w, "hello") })
	mux.Handle("/", Handler(r, HandlerOptions{Options: func(*http.Request) (FetchOptions, error) {
		return FetchOptions{Context: map[string]string{"title": "vanilla"}}, nil
	}}))
	for _, test := range []struct {
		method, path string
		status       int
		body         string
	}{{"GET", "/", 200, "vanilla:hello"}, {"HEAD", "/", 200, ""}, {"POST", "/save", 303, ""}, {"GET", "/loop", 404, "404 page not found\n"}} {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(test.method, test.path, nil))
		if w.Code != test.status || w.Body.String() != test.body {
			t.Fatalf("%s %s: %d %q", test.method, test.path, w.Code, w.Body.String())
		}
		if test.method == "POST" && (w.Header().Get("Location") != "/done" || w.Header().Get("Set-Cookie") != "saved=1") {
			t.Fatal(w.Header())
		}
	}
}

func TestHandlerErrorMappingAndFallback(t *testing.T) {
	for _, test := range []struct {
		err        error
		status     int
		retryAfter string
	}{
		{ErrBusy, 503, "1"},
		{ErrClosed, 503, ""},
		{ErrBundleNotFound, 503, ""},
		{ErrRequestBodyTooLarge, 413, ""},
		{context.DeadlineExceeded, 504, ""},
		{errors.New("private stack trace"), 500, ""},
	} {
		w := httptest.NewRecorder()
		Handler(New(Config{}), HandlerOptions{Options: func(*http.Request) (FetchOptions, error) { return FetchOptions{}, test.err }}).ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
		if w.Code != test.status || strings.Contains(w.Body.String(), "private stack") || w.Header().Get("Retry-After") != test.retryAfter {
			t.Fatalf("%v: %d retry-after=%q %q", test.err, w.Code, w.Header().Get("Retry-After"), w.Body.String())
		}
	}
	// Preserve host-set Retry-After on ErrBusy.
	wCustom := httptest.NewRecorder()
	wCustom.Header().Set("Retry-After", "9")
	Handler(New(Config{}), HandlerOptions{Options: func(*http.Request) (FetchOptions, error) { return FetchOptions{}, ErrBusy }}).ServeHTTP(wCustom, httptest.NewRequest("GET", "/", nil))
	if wCustom.Code != http.StatusServiceUnavailable || wCustom.Header().Get("Retry-After") != "9" {
		t.Fatalf("host Retry-After: %d retry-after=%q", wCustom.Code, wCustom.Header().Get("Retry-After"))
	}
	observed := false
	w := httptest.NewRecorder()
	Handler(nil, HandlerOptions{OnError: func(*http.Request, error) { observed = true }, Fallback: func(w http.ResponseWriter, _ *http.Request, _ error) { w.WriteHeader(502); fmt.Fprint(w, "shell") }}).ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
	if !observed || w.Code != 502 || w.Body.String() != "shell" {
		t.Fatal(w)
	}
}

func TestHandlerStreamingNeverAppendsFallbackAfterCommit(t *testing.T) {
	r := New(Config{
		Runtime: runtime.Config{
			Bundle:        runtime.BundleBytes("", []byte(`globalThis.__PB_SSR__={fetch(){return new Response(new ReadableStream({start(c){c.enqueue(new TextEncoder().encode('shell'));},pull(c){c.error(new Error('stream failed'));}}));}};`)).WithDevReload(),
			RenderTimeout: time.Second,
		},
	})
	defer r.Close()
	observed, fallback := false, false
	w := httptest.NewRecorder()
	Handler(r, HandlerOptions{Stream: true, OnError: func(*http.Request, error) { observed = true }, Fallback: func(http.ResponseWriter, *http.Request, error) { fallback = true }}).ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
	if !observed || fallback {
		t.Fatalf("observed=%v fallback=%v", observed, fallback)
	}
}

func TestHandlerUsesResponseCache(t *testing.T) {
	r := New(Config{
		Runtime: runtime.Config{
			Bundle: runtime.BundleBytes("", []byte(`globalThis.__PB_SSR__={fetch(){return new Response('cached')}};`)).WithDevReload(),
		},
	})
	defer r.Close()
	cache := NewResponseCache(r, CacheConfig{})
	defer cache.Close()
	handler := Handler(nil, HandlerOptions{Cache: cache, Options: func(*http.Request) (FetchOptions, error) {
		return FetchOptions{Policy: RenderPolicy{Visibility: Public}}, nil
	}})
	for i := 0; i < 2; i++ {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
		if w.Body.String() != "cached" {
			t.Fatal(w.Body)
		}
	}
	if cache.Stats().Hits != 1 {
		t.Fatal(cache.Stats())
	}
}

func TestHandlerFallbackOn5xx(t *testing.T) {
	r := New(Config{
		Runtime: runtime.Config{
			Bundle: runtime.BundleBytes("", []byte(`globalThis.__PB_SSR__={fetch(req){
		const path = new URL(req.url).pathname;
		if (path === '/boom') return new Response('upstream boom', {status: 500});
		if (path === '/missing') return new Response('not found', {status: 404});
		return new Response('ok', {status: 200});
	}};`)).WithDevReload(),
		},
	})
	defer r.Close()

	// FallbackOn5xx: true triggers OnError + Fallback on 500, passes through 404 and 200.
	var onErrCount int
	var fallbackCount int
	hTrue := Handler(r, HandlerOptions{
		FallbackOn5xx: true,
		OnError:       func(*http.Request, error) { onErrCount++ },
		Fallback: func(w http.ResponseWriter, _ *http.Request, _ error) {
			fallbackCount++
			w.WriteHeader(http.StatusServiceUnavailable)
			fmt.Fprint(w, "fallback-shell")
		},
	})

	for _, tc := range []struct {
		path   string
		status int
		body   string
	}{
		{"/boom", 503, "fallback-shell"},
		{"/missing", 404, "not found"},
		{"/ok", 200, "ok"},
	} {
		w := httptest.NewRecorder()
		hTrue.ServeHTTP(w, httptest.NewRequest("GET", tc.path, nil))
		if w.Code != tc.status || w.Body.String() != tc.body {
			t.Fatalf("FallbackOn5xx=true %s: got %d %q, want %d %q", tc.path, w.Code, w.Body.String(), tc.status, tc.body)
		}
	}
	if onErrCount != 1 || fallbackCount != 1 {
		t.Fatalf("expected 1 OnError and 1 Fallback call, got onErr=%d fallback=%d", onErrCount, fallbackCount)
	}

	// FallbackOn5xx: false (default) passes 500 through without invoking OnError or Fallback.
	onErrCount, fallbackCount = 0, 0
	hFalse := Handler(r, HandlerOptions{
		OnError:  func(*http.Request, error) { onErrCount++ },
		Fallback: func(w http.ResponseWriter, _ *http.Request, _ error) { fallbackCount++ },
	})
	w := httptest.NewRecorder()
	hFalse.ServeHTTP(w, httptest.NewRequest("GET", "/boom", nil))
	if w.Code != 500 || w.Body.String() != "upstream boom" || onErrCount != 0 || fallbackCount != 0 {
		t.Fatalf("FallbackOn5xx=false: got %d %q (onErr=%d fallback=%d)", w.Code, w.Body.String(), onErrCount, fallbackCount)
	}
}
