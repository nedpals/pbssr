package pbssr

import (
	"github.com/nedpals/playground/pbssr/runtime"
	"net/http"
	"strings"
	"testing"

	"github.com/nedpals/playground/pbssr/fetch"
)

func TestRendererFetchBudgets(t *testing.T) {
	allow, err := fetch.AllowRoutes("GET /first")
	if err != nil {
		t.Fatal(err)
	}
	r := New(Config{
		Runtime: runtime.Config{
			Bundle: runtime.BundleBytes("", []byte(`
			globalThis.__PB_SSR__ = { async fetch() {
				const controller = new AbortController();
				const upload = globalThis.fetch("/first", {
				  method:"POST", body:new ReadableStream(), signal:controller.signal
				}).catch(() => {});
				const concurrent = await globalThis.fetch("/first").catch(e=>e.message);
				controller.abort();
				await upload;
				const total = await globalThis.fetch("/first").catch(e=>e.message);
				return new Response(concurrent+"|"+total);
			}};`)).WithDevReload(),
		},
		Fetch: fetch.Config{
			MaxConcurrentFetches: 1,
			MaxTotalFetchBytes:   2,
			AllowFetch:           allow,
			Handler:              http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) { w.Write([]byte("abc")) }),
		},
	})
	defer r.Close()
	_, body, err := fetchText(r, "/", FetchOptions{})
	if err != nil || !strings.Contains(body, "concurrent fetch limit") || !strings.Contains(body, "total fetch byte limit") {
		t.Fatalf("body=%q err=%v", body, err)
	}
}
