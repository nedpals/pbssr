package runtime_test

import (
	"context"
	"fmt"
	"log"
	"time"

	"github.com/nedpals/playground/pbssr/runtime"
)

func ExampleNew() {
	rt := runtime.New(runtime.Config{Execution: runtime.Pooled(),
		Bundle: runtime.BundleBytes("math.cjs", []byte(`
			globalThis.__PB_SSR__ = {
				add(a, b) {
					return { sum: a + b };
				},
			};
		`)),
	})
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = rt.Shutdown(ctx)
	}()

	type sumResult struct {
		Sum int `json:"sum"`
	}
	res, err := runtime.Call[sumResult](rt, context.Background(), "add", 20, 22)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(res.Sum)
	// Output: 42
}

func ExampleModuleFunc() {
	mod := runtime.ModuleFunc(func(v *runtime.VM) error {
		return v.Goja().Set("hostGreet", func(name string) string {
			return "hello, " + name
		})
	})

	rt := runtime.New(runtime.Config{
		Modules: []runtime.Module{mod},
		Bundle: runtime.BundleBytes("greet.cjs", []byte(`
			globalThis.__PB_SSR__ = {
				greet(name) {
					return hostGreet(name);
				},
			};
		`)),
	})
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = rt.Shutdown(ctx)
	}()

	out, err := runtime.Call[string](rt, context.Background(), "greet", "pbssr")
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(out)
	// Output: hello, pbssr
}
