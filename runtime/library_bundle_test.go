package runtime_test

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nedpals/playground/pbssr/runtime"
)

type libraryManifestJSON struct {
	Version    int      `json:"version"`
	Kind       string   `json:"kind"`
	Entry      string   `json:"entry"`
	GlobalName string   `json:"globalName"`
	Global     string   `json:"global"`
	Template   string   `json:"template"`
	ClientDir  string   `json:"clientDir"`
	Requires   []string `json:"requires"`
}

// TestViteLibraryBundleCall demonstrates invoking a pure JS/TS library bundle
// directly from Go via runtime.New + runtime.Call with no HTML, no client
// assets, and no HTTP/SSR handler. When PBSSR_TEST_LIBRARY_DIR is set (by
// js-test/vite.test.ts), it exercises the live Vite pbssrLibrary() build output.
func TestViteLibraryBundleCall(t *testing.T) {
	ctx := t.Context()

	type summary struct {
		Total    int      `json:"total"`
		Encoded  string   `json:"encoded"`
		URL      string   `json:"url"`
		NodeEnv  string   `json:"nodeEnv"`
		Tags     []string `json:"tags"`
	}

	if distDir := os.Getenv("PBSSR_TEST_LIBRARY_DIR"); distDir != "" {
		raw, err := os.ReadFile(filepath.Join(distDir, "server", "pbssr-manifest.json"))
		if err != nil {
			t.Fatalf("read library manifest: %v", err)
		}
		var manifest libraryManifestJSON
		if err := json.Unmarshal(raw, &manifest); err != nil {
			t.Fatalf("decode library manifest: %v", err)
		}
		if manifest.Version != 2 || manifest.Kind != "library" || manifest.Template != "" || manifest.ClientDir != "" {
			t.Fatalf("unexpected library manifest: %+v", manifest)
		}
		globalName := manifest.GlobalName
		if globalName == "" {
			globalName = manifest.Global
		}

		bundlePath := filepath.Join(distDir, filepath.FromSlash(manifest.Entry))
		rt := runtime.New(runtime.Config{
			Bundle:     runtime.BundleFile(bundlePath),
			GlobalName: globalName,
		})
		defer rt.Close()

		if err := rt.Validate(ctx); err != nil {
			t.Fatalf("Validate Vite library bundle: %v", err)
		}

		got, err := runtime.Call[summary](rt, ctx, "summarize", []int{3, 7, 11}, "https://example.test/base/", "items?ok=1")
		if err != nil {
			t.Fatalf("runtime.Call(summarize): %v", err)
		}
		if got.Total != 21 || got.Encoded != "21:items?ok=1" || got.URL != "https://example.test/base/items?ok=1" || got.NodeEnv != "production" {
			t.Fatalf("unexpected summarize result: %+v", got)
		}

		asyncResult, err := runtime.Call[string](rt, ctx, "formatAsync", "goja", 42)
		if err != nil {
			t.Fatalf("runtime.Call(formatAsync): %v", err)
		}
		if asyncResult != "goja#42" {
			t.Fatalf("unexpected formatAsync result: %q", asyncResult)
		}

		_, err = runtime.Call[any](rt, ctx, "failWithSourceMap")
		var jsErr *runtime.JSError
		if !errors.As(err, &jsErr) {
			t.Fatalf("expected JSError from failWithSourceMap, got %v", err)
		}
		if !strings.Contains(jsErr.Stack, "src/index.ts:") {
			t.Fatalf("expected mapped src/index.ts frame in stack, got:\n%s", jsErr.Stack)
		}
		return
	}

	// Standalone unit test without Vite so `go test ./runtime` always exercises
	// a pure library IIFE bundle via runtime.New + runtime.Call.
	dir := t.TempDir()
	bundlePath := filepath.Join(dir, "entry-library.cjs")
	source := `var __PB_LIB__ = (function() {
		function summarize(nums, base, rel) {
			var total = nums.reduce(function(a, b) { return a + b; }, 0);
			var bytes = new TextEncoder().encode(total + ":" + rel);
			return {
				total: total,
				encoded: new TextDecoder().decode(bytes),
				url: new URL(rel, base).href,
				nodeEnv: "production",
				tags: ["library", "goja"]
			};
		}
		async function formatAsync(name, n) {
			return name + "#" + n;
		}
		return { summarize: summarize, formatAsync: formatAsync };
	})();
	if (typeof globalThis !== 'undefined' && typeof __PB_LIB__ !== 'undefined') { globalThis.__PB_LIB__ = __PB_LIB__; }
	`
	if err := os.WriteFile(bundlePath, []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}

	rt := runtime.New(runtime.Config{
		Bundle:     runtime.BundleFile(bundlePath),
		GlobalName: "__PB_LIB__",
	})
	defer rt.Close()

	if err := rt.Validate(ctx); err != nil {
		t.Fatalf("Validate library bundle: %v", err)
	}
	got, err := runtime.Call[summary](rt, ctx, "summarize", []int{4, 6}, "https://example.test/", "docs")
	if err != nil {
		t.Fatalf("runtime.Call(summarize): %v", err)
	}
	if got.Total != 10 || got.Encoded != "10:docs" || got.URL != "https://example.test/docs" {
		t.Fatalf("unexpected summary: %+v", got)
	}
	asyncResult, err := runtime.Call[string](rt, ctx, "formatAsync", "lib", 7)
	if err != nil {
		t.Fatalf("runtime.Call(formatAsync): %v", err)
	}
	if asyncResult != "lib#7" {
		t.Fatalf("unexpected formatAsync: %q", asyncResult)
	}
}
