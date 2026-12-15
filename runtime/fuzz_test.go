package runtime

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"sync"
	"testing"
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
