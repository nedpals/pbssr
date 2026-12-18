package pbssr

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dop251/goja"
	"github.com/nedpals/playground/pbssr/fetch"
	"github.com/nedpals/playground/pbssr/runtime"
)

func TestConfigStartup(t *testing.T) {
	bad := runtime.ModuleFunc(func(*runtime.VM) error { return errors.New("shadowed module") })
	mods := []runtime.Module{runtime.ModuleFunc(func(v *runtime.VM) error {
		return v.Goja().Set("installed", v.Goja().Get("fetch") != nil)
	})}
	r := New(Config{
		Runtime: runtime.Config{
			Bundle:     runtime.BundleBytes("app.js", []byte(`globalThis.app = () => new Response(result)`)),
			GlobalName: "app",
			Execution:  runtime.PoolConfig{MaxIdle: 1},
			Modules:    mods,
			OnInitVM:   func(vm *goja.Runtime) error { return vm.Set("result", vm.Get("installed")) },
		},
	})
	defer r.Close()
	mods[0] = bad
	if r.Stats().VMCreations != 0 {
		t.Fatal("eager startup")
	}
	if err := r.Validate(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := r.Warmup(t.Context(), 3); err != nil {
		t.Fatal(err)
	}
	if _, got, err := fetchText(r, "/", FetchOptions{}); err != nil || got != "true" {
		t.Fatalf("init order: %q, %v", got, err)
	}
	if st := r.Stats(); st.IdleVMs != 1 || st.VMCreations != 2 {
		t.Fatalf("expected validation, one warmed VM and pooled render: %+v", st)
	}
	invalid := New(Config{
		Runtime: runtime.Config{
			Bundle: runtime.BundleFile(""),
		},
	})
	defer invalid.Close()
	if err := invalid.Validate(t.Context()); err == nil || invalid.Runtime().Revision() != 0 {
		t.Fatalf("invalid explicit source fell through: %v", err)
	}
}

func TestConfigFetchAuthority(t *testing.T) {
	allow := func(*http.Request) bool { return true }
	handler := func(label string) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, label) })
	}
	transport := roundTripperFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("sent"))}, nil
	})
	for _, tc := range []struct {
		name   string
		nested fetch.Config
		want   string
	}{
		{"no grants", fetch.Config{}, "-,-,-"},
		{"limits only", fetch.Config{MaxFetchCount: 3}, "-,-,-"},
		{"handler only", fetch.Config{Handler: handler("new")}, "-,-,-"},
		{"policy only", fetch.Config{AllowFetch: allow}, "-,-,-"},
		{"credential flag only", fetch.Config{AllowJSCredentials: true}, "-,-,-"},
		{"handler and policy", fetch.Config{Handler: handler("new"), AllowFetch: allow}, "new,-,-"},
		{"transport only", fetch.Config{Transport: transport}, "-,-,-"},
		{"outbound policy", fetch.Config{Transport: transport, AllowOutboundFetch: allow}, "-,-,sent"},
		{"deny outbound", fetch.Config{Transport: transport, AllowOutboundFetch: allow, DisableOutboundFetch: true}, "-,-,-"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := New(Config{
				Runtime: runtime.Config{
					Bundle: runtime.BundleBytes("", []byte(`globalThis.__PB_SSR__ = async () => {
						const get = (url, headers) => fetch(url,{headers}).then(r=>r.text()).catch(()=>"-");
						return new Response([await get("/api"),await get("/api",{Authorization:"secret"}),await get("https://other.example/")].join(","));
					}`)),
				},
				Fetch: tc.nested,
			})
			defer r.Close()
			if _, got, err := fetchText(r, "/", FetchOptions{Origin: "https://app.example"}); err != nil || got != tc.want {
				t.Fatalf("got %q, %v, want %q", got, err, tc.want)
			}
		})
	}
}

func TestConfigRequestLimits(t *testing.T) {
	r := New(Config{
		Runtime: runtime.Config{
			Bundle: runtime.BundleBytes("", []byte(`globalThis.__PB_SSR__ = async () => new Response(await fetch("/",{method:"POST",body:"abc"}).then(()=>"sent").catch(e=>e.message))`)).WithDevReload(),
		},
		Fetch: fetch.Config{
			MaxRequestBodyBytes: 2,
			AllowFetch:          func(*http.Request) bool { return true },
			Handler:             http.NotFoundHandler(),
		},
		MaxRequestBodyBytes: 4,
	})
	defer r.Close()
	for _, body := range []string{"abc", "abcde"} {
		w := httptest.NewRecorder()
		err := r.ServeFetch(w, httptest.NewRequest("POST", "/", strings.NewReader(body)), FetchOptions{})
		if len(body) > 4 {
			if !errors.Is(err, ErrRequestBodyTooLarge) {
				t.Fatalf("incoming: %v", err)
			}
		} else if err != nil || !strings.Contains(w.Body.String(), "request body too large") {
			t.Fatalf("subrequest: %q, %v", w.Body, err)
		}
	}
}
