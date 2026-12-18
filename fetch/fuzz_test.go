package fetch

import (
	"bytes"
	"context"
	"encoding/hex"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/url"
	"testing"
	"unicode/utf8"

	"github.com/dop251/goja"
	"github.com/nedpals/playground/pbssr/runtime"
)

func FuzzNormalizeFetchURL(f *testing.F) {
	f.Add("guide", "page 2")
	f.Add("café", "tea & coffee")
	f.Add("", "")

	f.Fuzz(func(t *testing.T, segment, query string) {
		if len(segment) > 256 || len(query) > 512 {
			t.Skip()
		}
		// Use an offline fixture URL with ordinary path and query components.
		path := "/docs/" + hex.EncodeToString([]byte(segment))
		params := url.Values{"q": {query}}.Encode()
		u, err := url.Parse("https://example.test:443" + path + "?" + params + "#section")
		if err != nil {
			t.Fatal(err)
		}
		if err := normalizeFetchURL(u); err != nil {
			t.Fatal(err)
		}
		if u.Scheme != "https" || u.Hostname() != "example.test" || u.Path != path ||
			u.RawQuery != params || u.Fragment != "" {
			t.Fatalf("unexpected normalized URL: %s", u)
		}
		first := u.String()
		if err := normalizeFetchURL(u); err != nil {
			t.Fatal(err)
		}
		if u.String() != first {
			t.Fatalf("normalization changed on second pass: %q to %q", first, u)
		}
	})
}

var bodyFixture = goja.MustCompile("body-fixture.js", `(() => {
	const headers = new Headers();
	headers.append('X-Fixture', __header);
	headers.append('X-Fixture', 'tail');
	const form = new FormData();
	form.append('message', __text);
	form.append('upload', new Blob([new Uint8Array(__blob)], { type: 'application/octet-stream' }), 'fixture.bin');
	return { headers, form };
})()`, false)

func FuzzExtractHeadersAndBody(f *testing.F) {
	f.Add("hello", []byte("world"))
	f.Add("café 😀", []byte{0, 1, 2, 255})
	f.Add("", []byte{})

	rt := runtime.New(runtime.Config{
		Execution: runtime.PoolConfig{MaxIdle: 1},
		Modules:   []runtime.Module{New(Config{DisableOutboundFetch: true})},
		Bundle:    runtime.BundleBytes("", []byte(`globalThis.__PB_SSR__ = {}`)).WithDevReload(),
	})
	f.Cleanup(func() { _ = rt.Close() })
	f.Fuzz(func(t *testing.T, message string, blob []byte) {
		if len(message) > 512 || len(blob) > 2048 || !utf8.ValidString(message) {
			t.Skip()
		}
		err := rt.Run(t.Context(), runtime.RunOptions{}, func(_ context.Context, v *runtime.VM) error {
			checkHeadersAndBody(t, v.Goja(), message, blob)
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	})
}

func checkHeadersAndBody(t *testing.T, vm *goja.Runtime, message string, blob []byte) {
	t.Helper()
	header := "data-" + hex.EncodeToString([]byte(message))
	_ = vm.Set("__header", header)
	_ = vm.Set("__text", message)
	_ = vm.Set("__blob", vm.NewArrayBuffer(blob))
	value, err := vm.RunProgram(bodyFixture)
	if err != nil {
		t.Fatal(err)
	}
	obj := value.ToObject(vm)
	headers := make(http.Header)
	extractHeadersInto(vm, obj.Get("headers"), headers)
	if got := headers.Get("X-Fixture"); got != header+", tail" {
		t.Fatalf("combined header = %q", got)
	}

	const limit = 4096
	body := &requestBuffer{limit: limit, budget: &runBudget{remaining: limit}}
	headers = make(http.Header)
	ok, err := body.serializeBody(vm, obj.Get("form"), headers, false)
	if err != nil || !ok || body.buf.Len() > limit {
		t.Fatalf("multipart write = %t, %v, %d bytes", ok, err, body.buf.Len())
	}
	mediaType, params, err := mime.ParseMediaType(headers.Get("Content-Type"))
	if err != nil || mediaType != "multipart/form-data" || params["boundary"] == "" {
		t.Fatalf("unexpected multipart Content-Type: %v, %v", headers, err)
	}
	reader := multipart.NewReader(bytes.NewReader(body.buf.Bytes()), params["boundary"])
	for _, want := range []struct {
		name string
		file string
		data []byte
	}{
		{name: "message", data: []byte(message)},
		{name: "upload", file: "fixture.bin", data: blob},
	} {
		part, err := reader.NextPart()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(part)
		if err != nil || !bytes.Equal(data, want.data) || part.FormName() != want.name || part.FileName() != want.file {
			t.Fatalf("multipart part %s did not round-trip: %v", want.name, err)
		}
	}
	if _, err := reader.NextPart(); err != io.EOF {
		t.Fatalf("multipart end = %v, want EOF", err)
	}
}
