package pbssr

import (
	"context"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/dop251/goja"
	"github.com/nedpals/playground/pbssr/runtime"
)

func TestRendererValidateEntries(t *testing.T) {
	for _, shape := range []string{"handle", "{default: handle}", "{fetch: handle}", "{default: {fetch: handle}}", "{default: {}, fetch: handle}"} {
		t.Run(shape, func(t *testing.T) {
			src := `function handle(req) {
				if (new URL(req.url).pathname !== "/actual") throw Error("unexpected request");
				return new Response("ok");
			}
			var App = ` + shape
			files := fstest.MapFS{"entry": {Data: []byte(src)}}
			inits, disposals := 0, 0
			r := New(Config{BundleFS: files, BundlePath: "entry", FixedBundle: true, GlobalName: "App",
				Modules: []runtime.Module{runtime.ModuleFunc(func(v *runtime.VM) error {
					inits++
					v.OnDispose(func() { disposals++ })
					return nil
				})}})
			defer r.Close()
			if inits != 0 || r.Runtime().Revision() != 0 {
				t.Fatal("eager initialization")
			}
			if err := r.Validate(t.Context()); err != nil {
				t.Fatal(err)
			}
			if st := r.Stats(); inits != 1 || disposals != 1 || st.TotalRenders != 0 || st.IdleVMs != 0 || st.BundleReloads != 1 {
				t.Fatalf("init=%d dispose=%d stats=%+v", inits, disposals, st)
			}
			delete(files, "entry")
			res, err := r.Fetch(httptest.NewRequest("GET", "/actual", nil), FetchOptions{})
			if err != nil {
				t.Fatal(err)
			}
			res.Body.Close()
		})
	}
}

func TestRendererValidateFailures(t *testing.T) {
	for _, tc := range []struct{ src, want string }{
		{"var x =", "compile"},
		{"throw Error('broken')", "broken"},
		{"var other = {}", "__PB_SSR__"},
		{"var __PB_SSR__ = {}", "fetch"},
		{"var __PB_SSR__ = { default: {fetch: 42} }", "fetch"},
	} {
		r := New(Config{BundleBytes: []byte(tc.src)})
		if err := r.Validate(t.Context()); err == nil || !strings.Contains(err.Error(), tc.want) || r.Runtime().Revision() != 0 {
			t.Errorf("Validate(%s) = %v, stats=%+v", tc.src, err, r.Stats())
		}
		r.Close()
	}

	failure := errors.New("setup failed")
	r := New(Config{BundleBytes: []byte("var __PB_SSR__ = () => {}"), OnInitVM: func(*goja.Runtime) error { return failure }})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := r.Validate(ctx); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err := r.Validate(t.Context()); !errors.Is(err, failure) || r.Runtime().Revision() != 0 {
		t.Fatalf("setup: %v, stats=%+v", err, r.Stats())
	}
	r.Close()
	if err := r.Validate(t.Context()); !errors.Is(err, ErrClosed) {
		t.Fatal(err)
	}
}
