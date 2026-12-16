package pbssr

import (
	"io/fs"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"testing/fstest"
)

func FuzzLoadBuildManifestRawJSON(f *testing.F) {
	f.Add([]byte(`{"version":2,"kind":"ssr","entry":"server/ssr/entry.cjs","template":"client/index.html","clientDir":"client","global":"__PB_SSR__"}`))
	f.Add([]byte(`{"version":2,"kind":"library","entry":"server/library/entry-library.cjs","global":"__PB_EMAIL__","requires":["web.url","web.fetch"]}`))
	f.Add([]byte(`{"version":2,"kind":"email","entry":"server/email/entry-email.cjs","global":"__PB_EMAIL__"}`))
	f.Add([]byte(`{"version":3,"entry":"server/ssr/entry.cjs","template":"client/index.html","global":"__PB_SSR__"}`))
	f.Add([]byte(`{"version":2,"kind":"ssr","entry":"server/./entry.cjs","template":"client/index.html","global":"__PB_SSR__"}`))
	f.Add([]byte(`{`))
	f.Add([]byte(`null`))
	f.Add([]byte(`[]`))

	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 4096 {
			t.Skip()
		}
		got, err := LoadBuildManifest(fstest.MapFS{SSRManifestPath: {Data: data}})
		if err != nil {
			if got != nil {
				t.Fatalf("returned non-nil manifest alongside error %v: %+v", err, got)
			}
			return
		}
		if got == nil {
			t.Fatal("returned nil manifest with nil error")
		}
		if got.Version != 2 {
			t.Fatalf("accepted unsupported manifest version %d", got.Version)
		}
		if !fs.ValidPath(got.Entry) || strings.ContainsAny(got.Entry, "\\\x00") {
			t.Fatalf("accepted unsafe entry path %q", got.Entry)
		}
		if got.Global == "" {
			t.Fatalf("accepted manifest without global: %+v", got)
		}
		switch got.EffectiveKind() {
		case ManifestKindSSR:
			if got.Template == "" {
				t.Fatalf("accepted SSR manifest without template: %+v", got)
			}
		case ManifestKindEmail, ManifestKindLibrary:
		default:
			t.Fatalf("accepted unknown manifest kind %q", got.Kind)
		}
		for _, capID := range got.Requires {
			if !ValidCapabilityID(capID) {
				t.Fatalf("accepted invalid capability ID %q", capID)
			}
		}
	})
}

func FuzzCacheKeyAndPartition(f *testing.F) {
	f.Add("GET", "/posts/1", "page=1", "https://example.test", "tenant-a", "gzip", uint8(0))
	f.Add("HEAD", "/items", "", "http://127.0.0.1", "tenant-b", "br", uint8(1))
	f.Add("POST", "/submit", "", "https://example.test", "p1", "", uint8(0))
	f.Add("GET", "/articles", "x=1", "https://example.test", "tenant-c", "gzip, br", uint8(16))
	f.Add("GET", "/account", "", "https://example.test", "", "", uint8(4))

	f.Fuzz(func(t *testing.T, method, reqPath, rawQuery, origin, partition, acceptEnc string, flags uint8) {
		if len(method) > 16 || len(reqPath) > 256 || len(rawQuery) > 256 ||
			len(origin) > 128 || len(partition) > 128 || len(acceptEnc) > 128 {
			t.Skip()
		}
		if method == "" {
			method = http.MethodGet
		}
		if !strings.HasPrefix(reqPath, "/") {
			reqPath = "/" + reqPath
		}
		u := &url.URL{Path: reqPath, RawQuery: rawQuery}
		req := &http.Request{
			Method: method,
			URL:    u,
			Header: make(http.Header),
		}
		if flags&1 != 0 {
			req.Header.Set("Accept-Encoding", acceptEnc)
		}

		opts := FetchOptions{
			Policy:         RenderPolicy{Visibility: Public},
			Origin:         origin,
			CachePartition: partition,
		}
		// Bit flags toggle privacy/bypass invariants that must force ok == false.
		mustReject := method != http.MethodGet && method != http.MethodHead
		if flags&2 != 0 {
			opts.Policy.Visibility = Private
			mustReject = true
		}
		if flags&4 != 0 {
			req.Header.Set("Cookie", "sid=fixture")
			mustReject = true
		}
		if flags&8 != 0 {
			req.Header.Set("Authorization", "Bearer fixture")
			mustReject = true
		}
		if flags&16 != 0 {
			opts.Policy.Isolation = IsolationFresh
			opts.Policy.Cache = CachePolicyBypass
			mustReject = true
		}
		if flags&32 != 0 {
			opts.Policy.Cache = CachePolicyBypass
			mustReject = true
		}
		if flags&64 != 0 {
			opts.Context = map[string]any{"user": "alice"}
			opts.ContextIsPublic = false
			mustReject = true
		}
		if flags&128 != 0 {
			req.Header.Set("Cache-Control", "no-store")
			mustReject = true
		}

		key1, ok1 := DefaultCacheKey(req, opts)
		key2, ok2 := DefaultCacheKey(req, opts)
		if ok1 != ok2 || key1 != key2 {
			t.Fatalf("non-deterministic DefaultCacheKey: (%q, %v) vs (%q, %v)", key1, ok1, key2, ok2)
		}
		if mustReject && ok1 {
			t.Fatalf("eligible cache key %q produced for non-cacheable request (method=%q flags=%d)", key1, method, flags)
		}
		if !ok1 {
			return
		}

		// Distinct partitions must never collide.
		otherPartition := partition + "-other"
		optsOther := opts
		optsOther.CachePartition = otherPartition
		if keyOther, okOther := DefaultCacheKey(req, optsOther); okOther && keyOther == key1 {
			t.Fatalf("partition collision: %q and %q both produced %q", partition, otherPartition, key1)
		}

		// Distinct Accept-Encoding variants must never collide.
		reqOtherEnc := req.Clone(t.Context())
		if flags&1 != 0 {
			reqOtherEnc.Header.Del("Accept-Encoding")
		} else {
			reqOtherEnc.Header.Set("Accept-Encoding", acceptEnc)
		}
		if keyEnc, okEnc := DefaultCacheKey(reqOtherEnc, opts); okEnc && keyEnc == key1 {
			t.Fatalf("Accept-Encoding variant collision: %q", key1)
		}
	})
}
