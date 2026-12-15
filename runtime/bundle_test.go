package runtime_test

import (
	"embed"
	"encoding/base64"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"testing/synctest"
	"time"

	"github.com/nedpals/playground/pbssr/runtime"
)

const (
	bundleV1 = `var __PB_SSR__ = { version() { return 1; } };`
	bundleV2 = `var __PB_SSR__ = { version() { return 2; } };`
)

//go:embed testdata/bundle
var embeddedBundle embed.FS

func TestBundleSourceIdentity(t *testing.T) {
	const embeddedPath = "testdata/bundle/entry.cjs"
	diskPath := filepath.Join(t.TempDir(), "entry.cjs")
	source, err := embeddedBundle.ReadFile(embeddedPath)
	if err != nil {
		t.Fatal(err)
	}
	sourceMap, err := embeddedBundle.ReadFile(embeddedPath + ".map")
	if err != nil {
		t.Fatal(err)
	}
	writeBundle(t, diskPath, string(source))
	writeBundle(t, diskPath+".map", string(sourceMap))
	inline := strings.Replace(string(source), "entry.cjs.map", "data:application/json;base64,"+base64.StdEncoding.EncodeToString(sourceMap), 1)
	for _, tt := range []struct {
		desc  string
		b     runtime.Bundle
		name  string
		frame string
	}{
		{"file map", runtime.BundleFile(diskPath), diskPath, "original.ts:"},
		{"embedded map", runtime.BundleFS(embeddedBundle, embeddedPath), embeddedPath, "original.ts:"},
		{"embedded entry with no map in FS", runtime.BundleFS(fstest.MapFS{embeddedPath: {Data: source}}, embeddedPath), embeddedPath, embeddedPath + ":"},
		{"virtual name with matching disk files", runtime.BundleBytes(diskPath, source), diskPath, diskPath + ":"},
		{"inline map", runtime.BundleBytes("virtual/entry.cjs", []byte(inline)), "virtual/entry.cjs", "original.ts:"},
		{"default name", runtime.BundleBytes("", source), "entry-server.cjs", "entry-server.cjs:"},
	} {
		t.Run(tt.desc, func(t *testing.T) {
			if name := tt.b.Name(); name != tt.name {
				t.Fatalf("Name() = %q, want %q", name, tt.name)
			}
			r := runtime.New(runtime.Config{Bundle: tt.b})
			defer r.Close()
			stack, err := runtime.Call[string](r, t.Context(), "stack")
			if err != nil || !strings.Contains(stack, tt.frame) {
				t.Fatalf("stack = %q, err = %v, want frame with %q", stack, err, tt.frame)
			}
		})
	}
}

func TestBundleInvalidAndCorruptSourceMaps(t *testing.T) {
	const entrySource = "var __PB_SSR__ = { boom() { throw new Error('boom'); } };\n//# sourceMappingURL=entry.cjs.map\n"

	for _, tc := range []struct {
		name      string
		source    string
		mapData   string
		secret    string
	}{
		{"invalid json", entrySource, `{not-json-secret-marker`, "not-json-secret-marker"},
		{"empty file", entrySource, ``, ""},
		{"wrong version", entrySource, `{"version":99,"sources":["secret.ts"],"mappings":"AAAA"}`, "secret.ts"},
		{"corrupt vlq", entrySource, `{"version":3,"sources":["secret.ts"],"mappings":"!!!invalid!!!"}`, "secret.ts"},
		{"invalid inline base64", "var __PB_SSR__ = { boom() { throw new Error('boom'); } };\n//# sourceMappingURL=data:application/json;base64,!!!not-base64!!!\n", "", "not-base64"},
		{"inline without comma", "var __PB_SSR__ = { boom() { throw new Error('boom'); } };\n//# sourceMappingURL=data:application/json;base64\n", "", ""},
		{"remote http map ignored", "var __PB_SSR__ = { boom() { throw new Error('boom'); } };\n//# sourceMappingURL=http://127.0.0.1:1/secret.map\n", "", "secret.map"},
		{"fs traversal map ignored", "var __PB_SSR__ = { boom() { throw new Error('boom'); } };\n//# sourceMappingURL=../../etc/passwd\n", "", "passwd"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := fstest.MapFS{
				"server/entry.cjs": {Data: []byte(tc.source)},
			}
			if tc.mapData != "" {
				files["server/entry.cjs.map"] = &fstest.MapFile{Data: []byte(tc.mapData)}
			}
			r := runtime.New(runtime.Config{Bundle: runtime.BundleFS(files, "server/entry.cjs")})
			defer r.Close()

			_, err := r.Call(t.Context(), "boom")
			var jsErr *runtime.JSError
			if !errors.As(err, &jsErr) {
				t.Fatalf("got err=%v, want *runtime.JSError", err)
			}
			if jsErr.Message != "boom" {
				t.Fatalf("message=%q, want boom", jsErr.Message)
			}
			if !strings.Contains(jsErr.Stack, "server/entry.cjs:") {
				t.Fatalf("expected fallback to generated frame in stack, got %q", jsErr.Stack)
			}
			if tc.secret != "" && (strings.Contains(err.Error(), tc.secret) || strings.Contains(jsErr.Stack, tc.secret)) {
				t.Fatalf("corrupt map leaked %q: err=%q stack=%q", tc.secret, err.Error(), jsErr.Stack)
			}
		})
	}
}

func TestBundleInvalidSources(t *testing.T) {
	for _, tt := range []struct {
		name string
		b    runtime.Bundle
		want string
		is   error
	}{
		{"empty disk path", runtime.BundleFile(""), "empty bundle file path", nil},
		{"missing file", runtime.BundleFile(filepath.Join(t.TempDir(), "missing.cjs")), "bundle not found", runtime.ErrBundleNotFound},
		{"directory", runtime.BundleFile(t.TempDir()), "read bundle", nil},
		{"nil FS", runtime.BundleFS(nil, "entry.cjs"), "invalid bundle filesystem or path", nil},
		{"absolute FS path", runtime.BundleFS(fstest.MapFS{}, "/entry.cjs"), "invalid bundle filesystem or path", nil},
		{"parent FS path", runtime.BundleFS(fstest.MapFS{}, "dir/../entry.cjs"), "invalid bundle filesystem or path", nil},
		{"root FS path", runtime.BundleFS(fstest.MapFS{}, "."), "invalid bundle filesystem or path", nil},
		{"missing FS file", runtime.BundleFS(fstest.MapFS{}, "entry.cjs"), "bundle not found", runtime.ErrBundleNotFound},
		{"empty bytes", runtime.BundleBytes("", nil), "empty bundle", nil},
		{"syntax error", runtime.BundleBytes("broken.cjs", []byte("broken(")), "broken.cjs", nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			// A configured but invalid Bundle still takes precedence.
			r := runtime.New(runtime.Config{Bundle: tt.b, BundleBytes: []byte(bundleV1)})
			defer r.Close()
			err := r.Warmup(t.Context(), 1)
			if err == nil || !strings.Contains(err.Error(), tt.want) || (tt.is != nil && !errors.Is(err, tt.is)) {
				t.Fatalf("Warmup = %v, want %q", err, tt.want)
			}
			if tt.is == runtime.ErrBundleNotFound && !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("missing underlying fs.ErrNotExist: %v", err)
			}
			if stats := r.Stats(); stats.BundleReloads != 0 || stats.VMCreations != 0 {
				t.Fatalf("invalid source changed stats: %+v", stats)
			}
		})
	}
}

func TestBundleCopiesBytesAndOverridesLegacy(t *testing.T) {
	src := []byte(bundleV1)
	b := runtime.BundleBytes("copied.cjs", src).WithDevReload()
	copy(src, bundleV2)
	r := runtime.New(runtime.Config{
		Bundle: b, BundleBytes: src, BuildDir: "ignored", BundlePath: "ignored.cjs",
		BundleName: "ignored.cjs", BundleFS: fstest.MapFS{},
	})
	defer r.Close()
	assertBundleVersion(t, r, 1)
}

func TestBundleLegacyPrecedence(t *testing.T) {
	root := t.TempDir()
	server := filepath.Join(root, "server")
	if err := os.Mkdir(server, 0o700); err != nil {
		t.Fatal(err)
	}
	writeBundle(t, filepath.Join(server, "entry-server.cjs"), bundleV1)
	explicit := filepath.Join(root, "explicit.cjs")
	writeBundle(t, explicit, bundleV2)
	files := fstest.MapFS{"entry.cjs": {Data: []byte(bundleV1)}}
	for _, tt := range []struct {
		name string
		cfg  runtime.Config
		want int
	}{
		{"build dir fallback", runtime.Config{BuildDir: root}, 1},
		{"explicit disk path", runtime.Config{BuildDir: root, BundlePath: explicit}, 2},
		{"legacy absolute FS path", runtime.Config{BundleFS: files, BundlePath: "/entry.cjs"}, 1},
		{"bytes before FS", runtime.Config{BundleFS: files, BundlePath: "/entry.cjs", BundleBytes: []byte(bundleV2)}, 2},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := runtime.New(tt.cfg)
			defer r.Close()
			assertBundleVersion(t, r, tt.want)
		})
	}
}

func TestBundleFileAndFSReload(t *testing.T) {
	stamp := time.Unix(1_000_000, 0)
	for _, kind := range []string{"file", "FS"} {
		t.Run(kind, func(t *testing.T) {
			var b runtime.Bundle
			var write func(string, time.Time)
			if kind == "file" {
				path := filepath.Join(t.TempDir(), "entry.cjs")
				b = runtime.BundleFile(path)
				write = func(src string, mod time.Time) {
					writeBundle(t, path, src)
					if err := os.Chtimes(path, mod, mod); err != nil {
						t.Fatal(err)
					}
				}
			} else {
				files := fstest.MapFS{}
				b = runtime.BundleFS(files, "entry.cjs")
				write = func(src string, mod time.Time) {
					files["entry.cjs"] = &fstest.MapFile{Data: []byte(src), ModTime: mod}
				}
			}
			fixed := runtime.New(runtime.Config{Bundle: b})
			dev := runtime.New(runtime.Config{Bundle: b.WithDevReload(), FixedBundle: true})
			defer fixed.Close()
			defer dev.Close()
			// Construction happens before the entry exists.
			write(bundleV1, stamp)
			assertBundleVersion(t, fixed, 1)
			assertBundleVersion(t, dev, 1)
			write(bundleV1, stamp.Add(time.Second))
			assertBundleVersion(t, dev, 1)
			write("broken(", stamp)
			if err := dev.Warmup(t.Context(), 1); err == nil || !strings.Contains(err.Error(), "compile bundle") {
				t.Fatalf("bad revision: %v", err)
			}
			if stats := dev.Stats(); stats.BundleReloads != 1 || stats.IdleVMs != 1 {
				t.Fatalf("failed compilation retired the previous revision: %+v", stats)
			}
			write(bundleV2, stamp) // same size and original mtime
			assertBundleVersion(t, dev, 2)
			assertBundleVersion(t, fixed, 1)
			if stats := dev.Stats(); stats.BundleReloads != 2 {
				t.Fatalf("dev stats: %+v", stats)
			}
		})
	}
}

func TestBundleConcurrentReload(t *testing.T) {
	files := fstest.MapFS{"entry.cjs": {Data: []byte(bundleV1)}}
	r := runtime.New(runtime.Config{Bundle: runtime.BundleFS(files, "entry.cjs").WithDevReload(), MaxConcurrent: -1})
	defer r.Close()
	assertBundleVersion(t, r, 1)
	files["entry.cjs"] = &fstest.MapFile{Data: []byte(bundleV2)}
	start := make(chan struct{})
	var calls sync.WaitGroup
	for range 8 {
		calls.Go(func() {
			<-start
			version, err := runtime.Call[int](r, t.Context(), "version")
			if err != nil || version != 2 {
				t.Errorf("version = %d, err = %v, want 2", version, err)
			}
		})
	}
	close(start)
	calls.Wait()
	if stats := r.Stats(); stats.BundleReloads != 2 {
		t.Fatalf("revision published more than once: %+v", stats)
	}
}

type blockingBundleFS struct {
	fs.FS
	reads   atomic.Int32
	reading chan struct{}
	release chan struct{}
}

func (f *blockingBundleFS) Open(name string) (fs.File, error) {
	if f.reads.Add(1) == 2 {
		close(f.reading)
		<-f.release
	}
	return f.FS.Open(name)
}

func TestBundleCloseDuringRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		files := fstest.MapFS{"entry.cjs": {Data: []byte(bundleV1)}}
		source := &blockingBundleFS{FS: files, reading: make(chan struct{}), release: make(chan struct{})}
		r := runtime.New(runtime.Config{Bundle: runtime.BundleFS(source, "entry.cjs").WithDevReload()})
		if source.reads.Load() != 0 {
			t.Fatal("New read the bundle")
		}
		assertBundleVersion(t, r, 1)
		files["entry.cjs"] = &fstest.MapFile{Data: []byte(bundleV2)}
		warmup := make(chan error, 1)
		go func() { warmup <- r.Warmup(t.Context(), 1) }()
		<-source.reading
		shutdown := make(chan error, 1)
		go func() { shutdown <- r.Shutdown(t.Context()) }()
		synctest.Wait()
		if len(shutdown) != 0 {
			t.Error("Shutdown returned with a bundle load in progress")
		}
		close(source.release)
		if err := <-warmup; !errors.Is(err, runtime.ErrClosed) {
			t.Errorf("Warmup = %v, want ErrClosed", err)
		}
		if err := <-shutdown; err != nil {
			t.Fatal(err)
		}
		if stats := r.Stats(); stats.IdleVMs != 0 || stats.BundleReloads != 1 {
			t.Fatalf("revision published after close: %+v", stats)
		}
	})
}

func writeBundle(t *testing.T, path, src string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
}

func assertBundleVersion(t *testing.T, r *runtime.Runtime, want int) {
	t.Helper()
	version, err := runtime.CallWithOptions[int](r, t.Context(), runtime.CallOptions{AllowPooledVM: true}, "version")
	if err != nil || version != want {
		t.Fatalf("version = %d, err = %v, want %d", version, err, want)
	}
}
