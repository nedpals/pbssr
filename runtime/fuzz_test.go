package runtime

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"math"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/dop251/goja"
)

var urlFuzzVMPool = sync.Pool{
	New: func() any {
		vm := goja.New()
		installURLAPIs(vm)
		return vm
	},
}

var resolveURLFixture = goja.MustCompile("resolve-url-fixture.js", `(() => {
	const base = 'https://example.test/docs/index.html';
	const params = new URLSearchParams([['q', __query], ['q', 'second']]);
	const query = params.toString();
	const relative = 'entry-' + __segment + '?' + query;
	const constructed = new URL(relative, base);
	const parsed = URL.parse(relative, base);
	if (!URL.canParse(relative, base) || parsed === null ||
	    constructed.href !== parsed.href || constructed.href !== new URL(constructed.href).href) {
		throw new Error('URL constructor, parse and serialization disagree');
	}
	const values = constructed.searchParams.getAll('q');
	if (values.length !== 2 || values[0] !== __query || values[1] !== 'second') {
		throw new Error('URLSearchParams did not preserve values in order');
	}
	return constructed.pathname;
})()`, false)

func FuzzURLResolution(f *testing.F) {
	f.Add("guide", "tea & coffee")
	f.Add("café", "😀")
	f.Add("", "")

	f.Fuzz(func(t *testing.T, segment, query string) {
		if len(segment) > 256 || len(query) > 512 || !utf8.ValidString(query) {
			t.Skip()
		}
		vm := urlFuzzVMPool.Get().(*goja.Runtime)
		defer urlFuzzVMPool.Put(vm)
		encoded := hex.EncodeToString([]byte(segment))
		_ = vm.Set("__segment", encoded)
		_ = vm.Set("__query", query)
		value, err := vm.RunProgram(resolveURLFixture)
		if err != nil {
			t.Fatal(err)
		}
		if want := "/docs/entry-" + encoded; value.String() != want {
			t.Fatalf("pathname = %q, want %q", value, want)
		}
	})
}

var jsonFuzzVMPool = sync.Pool{
	New: func() any {
		return goja.New()
	},
}

func FuzzParseAndStringifyJSON(f *testing.F) {
	f.Add([]byte(`{"ok":true,"n":42,"s":"hello\nworld"}`), uint16(0), uint16(4))
	f.Add([]byte(`[1,2,"three",null,false]`), uint16(2), uint16(8))
	f.Add([]byte(`"unicode: café 😀"`), uint16(0), uint16(0))
	f.Add([]byte(`not valid json`), uint16(100), uint16(100))
	f.Add([]byte{}, uint16(0), uint16(1))

	f.Fuzz(func(t *testing.T, raw []byte, offset, length uint16) {
		if len(raw) > 4096 {
			t.Skip()
		}

		vm := jsonFuzzVMPool.Get().(*goja.Runtime)
		defer jsonFuzzVMPool.Put(vm)

		// 1. Fuzz Go -> JS -> Go conversion via ParseJSON and StringifyJSON.
		if utf8.Valid(raw) {
			s := string(raw)
			jsVal, err := ParseJSON(vm, s)
			if err != nil {
				t.Fatalf("ParseJSON(string) failed: %v", err)
			}
			roundTripped, err := StringifyJSON(vm, jsVal)
			if err != nil {
				t.Fatalf("StringifyJSON failed: %v", err)
			}
			var got string
			if err := json.Unmarshal(roundTripped, &got); err != nil {
				t.Fatalf("json.Unmarshal round-trip failed: %v", err)
			}
			if got != s {
				t.Fatalf("string round-trip mismatch: got %q, want %q", got, s)
			}
		}

		// Arbitrary valid JSON structures must survive Go -> JS -> Go without panic.
		if json.Valid(raw) {
			var parsed any
			if err := json.Unmarshal(raw, &parsed); err == nil {
				jsVal, err := ParseJSON(vm, parsed)
				if err != nil {
					t.Fatalf("ParseJSON(any) failed on valid JSON: %v", err)
				}
				out, err := StringifyJSON(vm, jsVal)
				if err != nil {
					t.Fatalf("StringifyJSON(any) failed: %v", err)
				}
				if !json.Valid(out) {
					t.Fatalf("StringifyJSON returned invalid JSON: %q", string(out))
				}
			}
		}

		// 2. Fuzz binary ArrayBuffer / Uint8Array subarray borrowing via ExtractBytes.
		ab := vm.NewArrayBuffer(raw)
		gotAB, err := ExtractBytes(vm, vm.ToValue(ab))
		if err != nil {
			t.Fatalf("ExtractBytes(ArrayBuffer) failed: %v", err)
		}
		if !bytes.Equal(gotAB, raw) {
			t.Fatalf("ArrayBuffer bytes mismatch")
		}

		start := int(offset)
		if start > len(raw) {
			start = len(raw)
		}
		end := start + int(length)
		if end > len(raw) {
			end = len(raw)
		}
		_ = vm.Set("__ab", ab)
		_ = vm.Set("__off", start)
		_ = vm.Set("__len", end-start)
		viewVal, err := vm.RunString(`new Uint8Array(__ab, __off, __len)`)
		if err != nil {
			t.Fatalf("Uint8Array view construction failed: %v", err)
		}
		gotView, err := ExtractBytes(vm, viewVal)
		if err != nil {
			t.Fatalf("ExtractBytes(Uint8Array) failed: %v", err)
		}
		if !bytes.Equal(gotView, raw[start:end]) {
			t.Fatalf("Uint8Array view mismatch: got %x, want %x", gotView, raw[start:end])
		}
	})
}

var (
	nativeArgFuzzOnce     sync.Once
	nativeArgFuzzRT       *Runtime
	nativeArgFuzzDisposed atomic.Int64
)

func getNativeArgFuzzRuntime() *Runtime {
	nativeArgFuzzOnce.Do(func() {
		bundle := BundleBytes("fuzz-native-args.cjs", []byte(`
			globalThis.__PB_SSR__ = {
				last: null,
				echo(s, n, payload) {
					const inspected = hostInspect(s, n, payload, payload);
					return { s, n, payload, inspected };
				},
				echoBytes(arr) {
					const u8 = new Uint8Array(arr);
					const ab = hostEchoBytes(u8);
					return new Uint8Array(ab);
				},
				tryInvalidExtract(val) {
					try {
						hostEchoBytes(val);
						return "unexpected_ok";
					} catch (e) {
						return String(e && e.message ? e.message : e);
					}
				},
				nativeFloats() {
					return [
						hostInspect("nan", NaN, null, NaN),
						hostInspect("inf", Infinity, null, Infinity),
						hostInspect("ninf", -Infinity, null, -Infinity),
						hostInspect("nzero", -0, null, -0),
						hostInspect("maxsafe", Number.MAX_SAFE_INTEGER, { nested: [1, true, null] }, undefined),
					];
				},
				sideEffect(s, nilVal) {
					this.last = { s, nilVal };
				},
			};
		`))
		nativeArgFuzzRT = New(Config{
			Bundle:    bundle,
			Execution: PoolConfig{MaxIdle: 4},
			Modules: []Module{
				ModuleFunc(func(v *VM) error {
					v.OnDispose(func() {
						nativeArgFuzzDisposed.Add(1)
					})
					gojaVM := v.Goja()
					if err := gojaVM.Set("hostEchoBytes", func(call goja.FunctionCall) goja.Value {
						raw, err := ExtractBytes(gojaVM, call.Argument(0))
						if err != nil {
							panic(gojaVM.NewGoError(err))
						}
						cp := append([]byte(nil), raw...)
						return gojaVM.ToValue(gojaVM.NewArrayBuffer(cp))
					}); err != nil {
						return err
					}
					return gojaVM.Set("hostInspect", func(s string, n float64, payload any, raw goja.Value) map[string]any {
						_ = SummarizeJSValue(raw)
						_, _ = ExtractBytes(gojaVM, raw)
						return map[string]any{
							"s":          s,
							"finite":     !math.IsNaN(n) && !math.IsInf(n, 0),
							"nilPayload": payload == nil,
						}
					})
				}),
			},
		})
	})
	return nativeArgFuzzRT
}

func FuzzNativeArgConversion(f *testing.F) {
	f.Add("hello", []byte{0, 1, 2, 255, 0xfe, 0x80}, 42.5, []byte(`{"nested":{"ok":true,"arr":[1,"two",null]}}`))
	f.Add("", []byte{}, math.NaN(), []byte(`null`))
	f.Add("café 😀", []byte("binary\x00\xff"), math.Inf(1), []byte(`[]`))
	f.Add("neg-zero", []byte{1}, math.Copysign(0, -1), []byte(`{"n":9007199254740991}`))
	f.Add("neg-inf", []byte{0x80, 0x81}, math.Inf(-1), []byte(`{bad json`))

	f.Fuzz(func(t *testing.T, strArg string, rawBytes []byte, numArg float64, rawJSON []byte) {
		if len(strArg) > 1024 || len(rawBytes) > 2048 || len(rawJSON) > 2048 {
			t.Skip()
		}
		rt := getNativeArgFuzzRuntime()

		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		pooled := CallOptions{}

		// 1. Go -> JS -> Go via Call / CallWithOptions with string, float64, and nested JSON.
		var payload any
		hasValidJSON := json.Valid(rawJSON)
		if hasValidJSON {
			if err := json.Unmarshal(rawJSON, &payload); err != nil {
				hasValidJSON = false
				payload = nil
			}
		}

		finiteNum := !math.IsNaN(numArg) && !math.IsInf(numArg, 0)
		// Fresh VM Call verifies disposal and full argument round-trip.
		beforeDisposed := nativeArgFuzzDisposed.Load()
		cfg := rt.cfg
		cfg.Execution = Fresh()
		fresh := New(cfg)
		defer fresh.Close()
		rawOut, callErr := fresh.Call(ctx, "echo", strArg, numArg, payload)
		if !finiteNum {
			if callErr == nil {
				t.Fatalf("expected error for non-finite float64 %v, got %s", numArg, rawOut)
			}
		} else if utf8.ValidString(strArg) {
			if callErr != nil {
				t.Fatalf("Call(echo) failed: %v", callErr)
			}
			if nativeArgFuzzDisposed.Load() <= beforeDisposed {
				t.Fatalf("fresh Call did not trigger OnDispose")
			}
			var decoded struct {
				S         string  `json:"s"`
				N         float64 `json:"n"`
				Payload   any     `json:"payload"`
				Inspected struct {
					S          string `json:"s"`
					Finite     bool   `json:"finite"`
					NilPayload bool   `json:"nilPayload"`
				} `json:"inspected"`
			}
			if err := json.Unmarshal(rawOut, &decoded); err != nil {
				t.Fatalf("unmarshal echo result: %v (%s)", err, rawOut)
			}
			if decoded.S != strArg || decoded.Inspected.S != strArg {
				t.Fatalf("string round-trip mismatch: got %q / %q, want %q", decoded.S, decoded.Inspected.S, strArg)
			}
			if decoded.N != numArg || !decoded.Inspected.Finite {
				t.Fatalf("float64 round-trip mismatch: got %v, want %v", decoded.N, numArg)
			}
			if decoded.Inspected.NilPayload != (payload == nil) {
				t.Fatalf("nilPayload = %v, want %v", decoded.Inspected.NilPayload, payload == nil)
			}
		}

		// 2. Pooled CallWithOptions for JS -> Go native float edge cases (NaN, ±Inf, -0, MAX_SAFE_INTEGER).
		if _, err := rt.CallWithOptions(ctx, pooled, "nativeFloats"); err != nil {
			t.Fatalf("CallWithOptions(nativeFloats) failed: %v", err)
		}

		// 3. Invoke / InvokeWithOptions with nil and string arguments.
		if utf8.ValidString(strArg) {
			if err := rt.Invoke(ctx, "sideEffect", strArg, nil); err != nil {
				t.Fatalf("Invoke(sideEffect) failed: %v", err)
			}
			if err := rt.InvokeWithOptions(ctx, pooled, "sideEffect", strArg, nil); err != nil {
				t.Fatalf("InvokeWithOptions(sideEffect) failed: %v", err)
			}
		}

		// 4. Binary []byte round-trip through Uint8Array -> ModuleFunc ExtractBytes -> CallBytesWithOptions.
		byteInts := make([]int, len(rawBytes))
		for i, b := range rawBytes {
			byteInts[i] = int(b)
		}
		gotBytes, err := rt.CallBytesWithOptions(ctx, pooled, "echoBytes", byteInts)
		if err != nil {
			t.Fatalf("CallBytesWithOptions(echoBytes) failed: %v", err)
		}
		if !bytes.Equal(gotBytes, rawBytes) {
			t.Fatalf("binary []byte round-trip mismatch: got %x, want %x", gotBytes, rawBytes)
		}

		// 5. Bounded error behavior on invalid ExtractBytes inputs through ModuleFunc.
		for _, invalid := range []any{strArg, nil, payload} {
			if !utf8.ValidString(strArg) && invalid == strArg {
				continue
			}
			msgRaw, err := rt.CallWithOptions(ctx, pooled, "tryInvalidExtract", invalid)
			if err != nil {
				t.Fatalf("CallWithOptions(tryInvalidExtract) failed: %v", err)
			}
			var msg string
			if err := json.Unmarshal(msgRaw, &msg); err != nil || msg == "unexpected_ok" || msg == "" {
				t.Fatalf("expected bounded ExtractBytes error message, got %s (err=%v)", msgRaw, err)
			}
		}
	})
}
