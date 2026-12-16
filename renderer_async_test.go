package pbssr

import (
	"github.com/nedpals/playground/pbssr/fetch"
	"github.com/nedpals/playground/pbssr/runtime"
	"net/http"
	"strings"
	"testing"
)

func allowFirstAsyncRequest(req *http.Request) bool {
	return req.Method == http.MethodGet && req.URL.Path == "/first"
}

func TestFetchAsyncAdmission(t *testing.T) {
	for _, limit := range []string{"pending async task", "async worker"} {
		t.Run(limit, func(t *testing.T) {
			cfg := Config{
				Runtime: runtime.Config{
					Bundle: runtime.BundleBytes("", []byte(`
					globalThis.__PB_SSR__ = {
						async fetch() {
							globalThis.fetch("/first");
							const message = await globalThis.fetch("/second").catch(e => e.message);
							return new Response(message);
						}
					};
				`)).WithDevReload(),
				},
				Fetch: fetch.Config{
					AllowFetch: allowFirstAsyncRequest,
					Handler: http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
						if req.URL.Path != "/first" {
							t.Errorf("unexpected request %s", req.URL.Path)
						}
						<-req.Context().Done()
					}),
				},
			}
			if limit == "async worker" {
				cfg.Runtime.MaxAsyncWorkers = 1
			} else {
				cfg.Runtime.MaxPendingAsync = 1
			}
			r := New(cfg)
			status, body, err := fetchText(r, "/", FetchOptions{})
			if shutdownErr := r.Runtime().Shutdown(t.Context()); shutdownErr != nil {
				t.Fatal(shutdownErr)
			}
			if err != nil || status != 200 || !strings.Contains(body, limit+" limit reached") {
				t.Fatalf("status=%d body=%q err=%v", status, body, err)
			}
		})
	}
}

func TestFetchExpiredAbortListener(t *testing.T) {
	r := New(Config{
		Runtime: runtime.Config{
			Bundle: runtime.BundleBytes("", []byte(`
			let listener, expired = false;
			globalThis.__PB_SSR__ = {
				async fetch() {
					if (!listener) {
						const signal = { addEventListener(_, fn) { listener = fn } };
						globalThis.fetch("/first", { signal }).catch(() => { expired = true });
					} else {
						listener();
						await Promise.resolve();
					}
					return new Response(String(expired));
				}
			};
		`)).WithDevReload(),
		},
		Fetch: fetch.Config{
			AllowFetch: allowFirstAsyncRequest,
			Handler: http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				<-req.Context().Done()
			}),
		},
	})
	defer r.Close()
	for range 2 {
		if _, body, err := fetchText(r, "/", FetchOptions{Policy: RenderPolicy{Visibility: Public, Isolation: IsolationAllowPooled}}); err != nil || body != "false" {
			t.Fatalf("body=%q err=%v", body, err)
		}
	}
	if r.Runtime().Stats().VMCreations != 1 {
		t.Fatal("expected pooled reuse")
	}
}
