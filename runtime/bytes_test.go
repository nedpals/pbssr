package runtime_test

import (
	"bytes"
	"testing"

	"github.com/dop251/goja"
	"github.com/nedpals/playground/pbssr/runtime"
)

func TestExtractBytesBorrowed(t *testing.T) {
	vm := goja.New()
	backing := []byte{9, 1, 2, 8, 7}[:4]
	buf := vm.NewArrayBuffer(backing)
	if err := vm.Set("buf", buf); err != nil {
		t.Fatal(err)
	}
	raw, err := runtime.ExtractBytes(vm, vm.ToValue(buf))
	if err != nil || len(raw) != 4 || cap(raw) != 4 || &raw[0] != &backing[0] {
		t.Fatalf("buffer: bytes %v, cap %d, err %v", raw, cap(raw), err)
	}
	for _, expr := range []string{
		"new Uint8Array(buf, 1, 2)",
		"new DataView(buf, 1, 2)",
	} {
		view, err := vm.RunString(expr)
		if err != nil {
			t.Fatal(err)
		}
		got, err := runtime.ExtractBytes(vm, view)
		if err != nil || len(got) != 2 || cap(got) != 2 || &got[0] != &backing[1] {
			t.Errorf("%s: bytes %v, cap %d, err %v", expr, got, cap(got), err)
		}
	}
	for _, expr := range []string{
		"({buffer: buf, byteOffset: 1, byteLength: 2})",
		"({buffer: buf, byteOffset: 0, byteLength: 5})",
		"({buffer: buf, byteOffset: 1})",
		"({buffer: buf, byteLength: 1})",
		"({buffer: buf, byteOffset: -1, byteLength: 1})",
		"({buffer: buf, byteOffset: 1.5, byteLength: 1})",
		"({buffer: buf, byteOffset: 0, byteLength: NaN})",
		"({buffer: buf, byteOffset: 2**62, byteLength: 2**62})",
	} {
		v, err := vm.RunString(expr)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := runtime.ExtractBytes(vm, v); err == nil {
			t.Errorf("accepted non-view descriptor %s", expr)
		}
	}

	view, err := vm.RunString("new Uint8Array(buf)")
	if err != nil {
		t.Fatal(err)
	}
	buf.Detach()
	for _, v := range []goja.Value{vm.ToValue(buf), view} {
		if _, err := runtime.ExtractBytes(vm, v); err == nil {
			t.Error("accepted detached buffer")
		}
	}
}

func TestCallBytes(t *testing.T) {
	r := newTestRuntime(t, `
		const data = new Uint8Array([9, 8, 0, 255, 3, 4, 7, 6])
		var __PB_SSR__ = {
			all() { return data.buffer },
			async sub(i, j) { return data.subarray(i, j) },
			words() { return new Uint16Array(data.buffer, 2, 2) },
			view() { return new DataView(data.buffer, 3, 2) },
			shadow() {
				const v = data.subarray(2, 4)
				Object.defineProperty(v, "byteOffset", { value: 0 })
				Object.defineProperty(v, "byteLength", { value: 8 })
				return v
			},
			mutate() { data[2] = 42 },
			fake() { return { buffer: data.buffer, byteLength: 8, byteOffset: 0 } },
			array() { return [1, 2] },
			str() { return "AQI=" },
			empty() { return null },
			missing() {}
		}
	`, func(c *runtime.Config) { c.Execution = runtime.Pooled() })
	ctx := t.Context()
	for method, want := range map[string][]byte{
		"all":    {9, 8, 0, 255, 3, 4, 7, 6},
		"words":  {0, 255, 3, 4},
		"view":   {255, 3},
		"shadow": {0, 255},
	} {
		got, err := r.CallBytes(ctx, method)
		if err != nil || !bytes.Equal(got, want) {
			t.Errorf("%s: got %v, %v, want %v", method, got, err, want)
		}
	}
	if got, err := r.CallBytes(ctx, "sub", 8, 8); err != nil || got == nil || len(got) != 0 {
		t.Errorf("zero-length view: %#v, %v", got, err)
	}
	pooled := runtime.CallOptions{}
	got, err := r.CallBytesWithOptions(ctx, pooled, "sub", 2, 4)
	if err != nil || !bytes.Equal(got, []byte{0, 255}) {
		t.Fatalf("subarray: %v, %v", got, err)
	}
	got[1] = 1
	if err := r.InvokeWithOptions(ctx, pooled, "mutate"); err != nil {
		t.Fatal(err)
	}
	again, err := r.CallBytesWithOptions(ctx, pooled, "sub", 2, 4)
	if err != nil || !bytes.Equal(again, []byte{42, 255}) || got[0] != 0 {
		t.Errorf("aliased bytes: Go %v, JS %v, %v", got, again, err)
	}
	plain, err := r.CallBytes(ctx, "sub", 2, 4)
	if err != nil || !bytes.Equal(plain, []byte{42, 255}) {
		t.Errorf("fresh: %v, %v", plain, err)
	}
	for _, method := range []string{"fake", "array", "str", "empty", "missing"} {
		if got, err := r.CallBytes(ctx, method); err == nil || got != nil {
			t.Errorf("%s: got %v, %v", method, got, err)
		}
	}
}
