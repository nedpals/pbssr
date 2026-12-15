package runtime_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/nedpals/playground/pbssr/runtime"
)

func writeRuntimeGeneration(t *testing.T, root, id, version string) {
	t.Helper()
	dir := filepath.Join(root, "server", ".pbssr-generations", id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	bundle := `var __PB_SSR__ = { boom() { throw new Error("boom-` + version + `"); }, version() { return "` + version + `"; } };
//# sourceMappingURL=entry-server.cjs.map
`
	if err := os.WriteFile(filepath.Join(dir, "entry-server.cjs"), []byte(bundle), 0o600); err != nil {
		t.Fatal(err)
	}
	sourceMap := `{"version":3,"sources":["src/` + id + `.ts"],"names":[],"mappings":"AACA,4DAAA"}`
	if err := os.WriteFile(filepath.Join(dir, "entry-server.cjs.map"), []byte(sourceMap), 0o600); err != nil {
		t.Fatal(err)
	}
}

func publishRuntimeGeneration(t *testing.T, root, id string) {
	t.Helper()
	serverDir := filepath.Join(root, "server")
	dir := filepath.Join(serverDir, ".pbssr-generations", id)
	bundle, err := os.ReadFile(filepath.Join(dir, "entry-server.cjs"))
	if err != nil {
		t.Fatal(err)
	}
	// The published compatibility bundle references its generation source map,
	// so even direct legacy BundleFile readers keep entry and map paired.
	stable := strings.Replace(
		string(bundle),
		"//# sourceMappingURL=entry-server.cjs.map",
		"//# sourceMappingURL=.pbssr-generations/"+id+"/entry-server.cjs.map",
		1,
	)
	entry := filepath.Join(serverDir, "entry-server.cjs")
	tmp := entry + ".tmp"
	if err := os.WriteFile(tmp, []byte(stable), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, entry); err != nil {
		t.Fatal(err)
	}
}

func TestBundleGenerationSwapKeepsEntryAndSourceMapPaired(t *testing.T) {
	root := t.TempDir()
	for _, id := range []string{"gen-1", "gen-2"} {
		writeRuntimeGeneration(t, root, id, strings.TrimPrefix(id, "gen-"))
	}
	entry := filepath.Join(root, "server", "entry-server.cjs")
	publishRuntimeGeneration(t, root, "gen-1")

	rt := runtime.New(runtime.Config{
		Bundle:     runtime.BundleFile(entry).WithDevReload(),
		GlobalName: "__PB_SSR__",
	})
	defer rt.Close()

	check := func(want string) {
		t.Helper()
		got, err := runtime.Call[string](rt, t.Context(), "version")
		if err != nil || got != want {
			t.Fatalf("version = %q, %v; want %q", got, err, want)
		}
		_, err = runtime.Call[any](rt, t.Context(), "boom")
		var jsErr *runtime.JSError
		if !errors.As(err, &jsErr) {
			t.Fatalf("boom: got %v", err)
		}
		if !strings.Contains(jsErr.Message, "boom-"+want) {
			t.Fatalf("boom message = %q, want generation %q", jsErr.Message, want)
		}
		if !strings.Contains(jsErr.Stack, "src/gen-"+want+".ts") {
			t.Fatalf("boom stack = %q, want source map from generation %q", jsErr.Stack, want)
		}
	}
	check("1")
	publishRuntimeGeneration(t, root, "gen-2")
	check("2")

	// Continuously atomically replace the published bundle while readers compile
	// and execute. Each observation must pair the entry bytes with the source map
	// from the same immutable generation directory.
	stop := make(chan struct{})
	var readers sync.WaitGroup
	errs := make(chan string, 16)
	for i := 0; i < 4; i++ {
		readers.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
				}
				raw, err := runtime.Call[string](rt, t.Context(), "version")
				if err != nil {
					if strings.Contains(err.Error(), "superseded") {
						continue
					}
					select {
					case errs <- "version: " + err.Error():
					default:
					}
					return
				}
				if raw != "1" && raw != "2" {
					select {
					case errs <- "unexpected version: " + raw:
					default:
					}
					return
				}
				_, err = runtime.Call[any](rt, t.Context(), "boom")
				var jsErr *runtime.JSError
				if !errors.As(err, &jsErr) {
					if err != nil && strings.Contains(err.Error(), "superseded") {
						continue
					}
					select {
					case errs <- "boom: missing JSError":
					default:
					}
					return
				}
				if !strings.Contains(jsErr.Message, "boom-1") && !strings.Contains(jsErr.Message, "boom-2") {
					select {
					case errs <- "unexpected boom: " + jsErr.Message:
					default:
					}
					return
				}
				want := strings.TrimPrefix(strings.SplitN(jsErr.Message, " ", 2)[0], "boom-")
				if !strings.Contains(jsErr.Stack, "src/gen-"+want+".ts") {
					select {
					case errs <- "mismatch: " + jsErr.Message + " :: " + jsErr.Stack:
					default:
					}
					return
				}
			}
		})
	}
	for i := 0; i < 120; i++ {
		if i%2 == 0 {
			publishRuntimeGeneration(t, root, "gen-1")
		} else {
			publishRuntimeGeneration(t, root, "gen-2")
		}
	}
	close(stop)
	readers.Wait()
	close(errs)
	for msg := range errs {
		t.Fatal(msg)
	}
}
