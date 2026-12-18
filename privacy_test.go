package pbssr

import (
	"net/http/httptest"
	"testing"
	"time"

	"github.com/nedpals/playground/pbssr/runtime"
)

func TestExecutionPublicFreshIsCacheEligible(t *testing.T) {
	bundle := `
let moduleCount = 0;
globalThis.__PB_SSR__ = {
  fetch() {
    moduleCount += 1;
    return new Response("count=" + moduleCount, {
      headers: { "Content-Type": "text/html", "Cache-Control": "public, max-age=60" }
    });
  }
};`
	r := New(Config{
		Runtime: runtime.Config{
			Bundle: runtime.BundleBytes("", []byte(bundle)).WithDevReload(),
		},
	})
	t.Cleanup(func() { _ = r.Close() })
	cache := NewResponseCache(r, CacheConfig{TTL: time.Minute})
	t.Cleanup(func() { _ = cache.Close() })

	opts := FetchOptions{}
	res, status, err := cache.FetchWithStatus(httptest.NewRequest("GET", "/page", nil), opts)
	if err != nil || status != CacheMiss {
		t.Fatalf("miss = %q %v", status, err)
	}
	if body := readBodyString(t, res); body != "count=1" {
		t.Fatalf("miss body = %q, want count=1", body)
	}
	afterMiss := r.Stats()
	if afterMiss.IdleVMs != 0 || afterMiss.TotalRenders != 1 {
		t.Fatalf("fresh miss stats = %+v, want one fresh render and no idle reuse", afterMiss)
	}

	res, status, err = cache.FetchWithStatus(httptest.NewRequest("GET", "/page", nil), opts)
	if err != nil || status != CacheHit {
		t.Fatalf("hit = %q %v", status, err)
	}
	if body := readBodyString(t, res); body != "count=1" {
		t.Fatalf("hit body = %q, want count=1", body)
	}
	if st := r.Stats(); st.VMCreations != afterMiss.VMCreations || st.TotalRenders != afterMiss.TotalRenders || st.IdleVMs != 0 {
		t.Fatalf("cache hit acquired a VM: %+v (after miss %+v)", st, afterMiss)
	}

	// Unpartitioned context skips lookup/storage/coalescing and does not grant pooling.
	bypassOpts := opts
	bypassOpts.Context = "unpartitioned"
	res, status, err = cache.FetchWithStatus(httptest.NewRequest("GET", "/page", nil), bypassOpts)
	if err != nil || status != CacheBypass {
		t.Fatalf("bypass = %q %v", status, err)
	}
	if body := readBodyString(t, res); body != "count=1" {
		t.Fatalf("fresh bypass body = %q, want fresh module count=1", body)
	}
	if st := r.Stats(); st.IdleVMs != 0 {
		t.Fatalf("Unpartitioned context used pooled VM: %+v", st)
	}
}
