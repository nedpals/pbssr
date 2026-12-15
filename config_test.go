package pbssr

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/dop251/goja"
	"github.com/nedpals/playground/pbssr/fetch"
	"github.com/nedpals/playground/pbssr/runtime"
)

func TestConfigParity(t *testing.T) {
	flat := New(Config{
		GlobalName: "app", MaxConcurrent: 2, RenderTimeout: -1, PoolSize: 1,
		MaxPendingAsync: 3, MaxAsyncWorkers: 4, MaxPendingTimers: 5, MaxTimerTicks: 6,
		MaxRendersPerVM: 7, MaxIdleTime: time.Minute, AcquireTimeout: time.Second,
		ExposeWindow: true, DisableGlobalCleanup: true, DisableOutboundFetch: true,
		MaxFetchCount: 8, MaxConcurrentFetches: 9, MaxTotalFetchBytes: 10,
		MaxFetchResponseBytes: -1, MaxRequestBodyBytes: 11,
	})
	defer flat.Close()
	nested := New(Config{
		Runtime: runtime.Config{
			GlobalName: "app", MaxConcurrent: 2, RenderTimeout: -1, PoolSize: 1,
			MaxPendingAsync: 3, MaxAsyncWorkers: 4, MaxPendingTimers: 5, MaxTimerTicks: 6,
			MaxRendersPerVM: 7, MaxIdleTime: time.Minute, AcquireTimeout: time.Second,
			ExposeWindow: true, DisableGlobalCleanup: true,
		},
		Fetch: fetch.Config{DisableOutboundFetch: true, MaxFetchCount: 8, MaxConcurrentFetches: 9,
			MaxTotalFetchBytes: 10, MaxFetchResponseBytes: -1, MaxRequestBodyBytes: 11},
		MaxRequestBodyBytes: 11,
	})
	defer nested.Close()
	if !reflect.DeepEqual(flat.cfg, nested.cfg) {
		t.Fatalf("flat %+v, nested %+v", flat.cfg, nested.cfg)
	}
	zero := New(Config{})
	defer zero.Close()
	if !reflect.DeepEqual(zero.cfg.Runtime, runtime.Config{}.Normalized()) ||
		!reflect.DeepEqual(zero.cfg.Fetch, fetch.Config{}.Normalized()) {
		t.Fatalf("defaults diverged: %+v", zero.cfg)
	}
	if err := zero.Validate(t.Context()); !errors.Is(err, ErrBundleNotFound) {
		t.Fatalf("empty config: %v", err)
	}
}

func TestConfigStartup(t *testing.T) {
	bad := runtime.ModuleFunc(func(*runtime.VM) error { return errors.New("shadowed module") })
	mods := []runtime.Module{runtime.ModuleFunc(func(v *runtime.VM) error {
		return v.Goja().Set("installed", v.Goja().Get("fetch") != nil)
	})}
	r := New(Config{
		Runtime: runtime.Config{
			Bundle:     runtime.BundleBytes("app.js", []byte(`globalThis.app = () => new Response(result)`)),
			GlobalName: "app", PoolSize: 1, Modules: mods,
			OnInitVM: func(vm *goja.Runtime) error { return vm.Set("result", vm.Get("installed")) },
		},
		GlobalName: "wrong", BundleBytes: []byte("bad source"), PoolSize: 3, Modules: []runtime.Module{bad},
		OnInitVM: func(*goja.Runtime) error { return errors.New("shadowed hook") },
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
	if st := r.Stats(); st.IdleVMs != 1 || st.VMCreations != 3 {
		t.Fatalf("expected validation, one warmed VM and fresh Auto render: %+v", st)
	}
	invalid := New(Config{Runtime: runtime.Config{Bundle: runtime.BundleFile("")}, BundleBytes: []byte("globalThis.__PB_SSR__ = () => 1")})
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
		{"flat", fetch.Config{}, "old,old,sent"},
		{"limits only", fetch.Config{MaxFetchCount: 3}, "old,old,sent"},
		{"handler only", fetch.Config{Handler: handler("new")}, "-,-,-"},
		{"policy only", fetch.Config{AllowFetch: allow}, "-,-,-"},
		{"credential flag only", fetch.Config{AllowJSCredentials: true}, "-,-,-"},
		{"no credential grant", fetch.Config{Handler: handler("new"), AllowFetch: allow}, "new,-,-"},
		{"transport only", fetch.Config{Transport: transport}, "-,-,-"},
		{"outbound only", fetch.Config{Transport: transport, AllowOutboundFetch: allow}, "-,-,sent"},
		{"deny outbound", fetch.Config{DisableOutboundFetch: true}, "old,old,-"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := New(Config{
				BundleBytes: []byte(`globalThis.__PB_SSR__ = async () => {
					const get = (url, headers) => fetch(url,{headers}).then(r=>r.text()).catch(()=>"-");
					return new Response([await get("/api"),await get("/api",{Authorization:"secret"}),await get("https://other.example/")].join(","));
				}`),
				Handler: handler("old"), AllowFetch: allow, AllowJSCredentials: true, Transport: transport, AllowOutboundFetch: allow,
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
	r := New(Config{MaxRequestBodyBytes: 4, Fetch: fetch.Config{MaxRequestBodyBytes: 2},
		AllowFetch: func(*http.Request) bool { return true }, Handler: http.NotFoundHandler(),
		BundleBytes: []byte(`globalThis.__PB_SSR__ = async () => new Response(await fetch("/",{method:"POST",body:"abc"}).then(()=>"sent").catch(e=>e.message))`)})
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

func TestConfigMixedLegacySourceAndLimits(t *testing.T) {
	files := fstest.MapFS{
		"app.js": {Data: []byte(`globalThis.app = () => new Response("nested")`)},
	}
	r := New(Config{
		Runtime: runtime.Config{
			BundleFS: files, BundlePath: "app.js", MaxConcurrent: 1,
			Modules: []runtime.Module{}, RenderTimeout: -1,
		},
		BundleBytes: []byte("ignored"), GlobalName: "app",
		Modules: []runtime.Module{runtime.ModuleFunc(func(*runtime.VM) error {
			return errors.New("flat module should have been replaced")
		})},
		RenderTimeout: time.Second, MaxConcurrent: 3, MaxPendingAsync: 5,
		MaxFetchCount: 2, MaxConcurrentFetches: 1, MaxRequestBodyBytes: 7,
		Fetch: fetch.Config{MaxFetchCount: -1},
	})
	defer r.Close()
	if _, got, err := fetchText(r, "/", FetchOptions{}); err != nil || got != "nested" {
		t.Fatalf("selected source: %q, %v", got, err)
	}
	if c := r.cfg.Runtime; c.RenderTimeout != -1 || c.PoolSize != 1 || c.MaxPendingAsync != 5 {
		t.Fatalf("runtime limits: %+v", c)
	}
	if f := r.cfg.Fetch; f.MaxFetchCount != -1 || f.MaxConcurrentFetches != 1 || f.MaxRequestBodyBytes != 7 {
		t.Fatalf("Fetch limits: %+v", f)
	}
}
