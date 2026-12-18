package runtime_test

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"testing/iotest"

	"github.com/nedpals/playground/pbssr/runtime"
)

const bundleLimit = 16 << 20

func TestBundleSizeLimit(t *testing.T) {
	data := bytes.Repeat([]byte(" "), bundleLimit+1)
	copy(data, bundleV1)
	path := filepath.Join(t.TempDir(), "entry.cjs")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	files := fstest.MapFS{"entry": {Data: data}}
	for _, tt := range []struct {
		name string
		cfg  runtime.Config
	}{
		{"file", runtime.Config{Bundle: runtime.BundleFile(path)}},
		{"FS", runtime.Config{Bundle: runtime.BundleFS(files, "entry")}},
		{"bytes", runtime.Config{Bundle: runtime.BundleBytes("", data)}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := runtime.New(tt.cfg)
			defer r.Close()
			rev, err := r.CheckedRevision(t.Context())
			if rev != 0 || !errors.Is(err, runtime.ErrBundleTooLarge) || r.Revision() != 0 || r.Stats().VMCreations != 0 {
				t.Fatalf("oversized entry: revision=%d err=%v stats=%+v", rev, err, r.Stats())
			}
		})
	}
}

func TestBundleExactLimit(t *testing.T) {
	data := bytes.Repeat([]byte(" "), bundleLimit)
	copy(data, bundleV1)
	r := runtime.New(runtime.Config{Bundle: runtime.BundleBytes("", data)})
	defer r.Close()
	copy(data, bundleV2)
	assertBundleVersion(t, r, 1)

	file := &trackedFile{reader: bytes.NewReader(data)}
	files := trackedFS{fstest.MapFS{"entry": {}}, "entry", file}
	stream := runtime.New(runtime.Config{Bundle: runtime.BundleFS(files, "entry")})
	defer stream.Close()
	assertBundleVersion(t, stream, 2)
	if file.n != bundleLimit || file.closes != 1 {
		t.Fatalf("read=%d closes=%d", file.n, file.closes)
	}
}

// Keep Stat small, even when Read supplies more data.
type trackedFile struct {
	fs.File
	reader    io.Reader
	n, closes int
}

func (f *trackedFile) Read(p []byte) (int, error) {
	n, err := f.reader.Read(p[:min(len(p), 4093)])
	f.n += n
	return n, err
}

func (f *trackedFile) Close() error {
	f.closes++
	return f.File.Close()
}

type trackedFS struct {
	fs.FS
	name string
	file *trackedFile
}

func (f trackedFS) Open(name string) (fs.File, error) {
	file, err := f.FS.Open(name)
	if name != f.name || err != nil {
		return file, err
	}
	if seeker, ok := f.file.reader.(io.Seeker); ok {
		_, _ = seeker.Seek(0, io.SeekStart)
	}
	f.file.File = file
	return f.file, nil
}

func TestBundleReadFailureKeepsRevision(t *testing.T) {
	files := fstest.MapFS{"entry": {Data: []byte(bundleV1)}}
	file := &trackedFile{reader: strings.NewReader(bundleV1)}
	source := trackedFS{files, "entry", file}
	r := runtime.New(runtime.Config{Execution: runtime.Pooled(), Bundle: runtime.BundleFS(source, "entry").WithDevReload()})
	defer r.Close()
	assertBundleVersion(t, r, 1)

	// A valid prefix must never be published, even if Stat reports a small file.
	failure := errors.New("read failed")
	for _, tt := range []struct {
		tail io.Reader
		want error
		n    int
	}{
		{iotest.ErrReader(failure), failure, len(bundleV2)},
		{bytes.NewReader(make([]byte, bundleLimit)), runtime.ErrBundleTooLarge, bundleLimit + 1},
	} {
		*file = trackedFile{reader: io.MultiReader(strings.NewReader(bundleV2), tt.tail)}
		rev, err := r.CheckedRevision(t.Context())
		if rev != 0 || !errors.Is(err, tt.want) || file.closes != 1 || file.n != tt.n {
			t.Fatalf("revision=%d err=%v read=%d closes=%d", rev, err, file.n, file.closes)
		}
		if st := r.Stats(); r.Revision() != 1 || st.IdleVMs != 1 || st.VMCreations != 1 {
			t.Fatalf("lost validated pool: %+v", st)
		}
	}
	file.reader = strings.NewReader(bundleV1)
	assertBundleVersion(t, r, 1)
	if r.Stats().VMCreations != 1 {
		t.Fatal("restoring original bytes did not reuse the validated VM")
	}
	file.reader = strings.NewReader(bundleV2)
	assertBundleVersion(t, r, 2)
	if r.Revision() != 2 {
		t.Fatalf("revision after recovery = %d", r.Revision())
	}
}

func TestBundleMapLimit(t *testing.T) {
	const entry = "testdata/bundle/entry.cjs"
	m, err := embeddedBundle.ReadFile(entry + ".map")
	if err != nil {
		t.Fatal(err)
	}
	data := bytes.Repeat([]byte(" "), bundleLimit+64)
	copy(data, m)
	path := filepath.Join(t.TempDir(), "entry.cjs")
	source, err := embeddedBundle.ReadFile(entry)
	if err != nil {
		t.Fatal(err)
	}
	writeBundle(t, path, string(source))
	// BundleFile resolves external maps on disk; BundleBytes ignores them.
	t.Chdir(filepath.Dir(path))
	for _, tt := range []struct {
		data  []byte
		file  string
		bytes string
	}{
		{m, "original.ts:", "entry.cjs:"},
		{data, "entry.cjs:", "entry.cjs:"},
	} {
		if err := os.WriteFile(path+".map", tt.data, 0600); err != nil {
			t.Fatal(err)
		}
		for name, tc := range map[string]struct {
			cfg   runtime.Config
			frame string
		}{
			"file":  {runtime.Config{Bundle: runtime.BundleFile(path)}, tt.file},
			"bytes": {runtime.Config{Bundle: runtime.BundleBytes(path, []byte(source))}, tt.bytes},
		} {
			r := runtime.New(tc.cfg)
			stack, err := runtime.Call[string](r, t.Context(), "stack")
			r.Close()
			if err != nil || !strings.Contains(stack, tc.frame) {
				t.Fatalf("%s: stack=%q err=%v want %q", name, stack, err, tc.frame)
			}
		}
	}

	file := &trackedFile{reader: bytes.NewReader(data)}
	files := trackedFS{embeddedBundle, entry + ".map", file}
	r := runtime.New(runtime.Config{Bundle: runtime.BundleFS(files, entry)})
	defer r.Close()
	stack, err := runtime.Call[string](r, t.Context(), "stack")
	if err != nil || !strings.Contains(stack, entry+":") || file.n != bundleLimit+1 || file.closes != 1 {
		t.Fatalf("stack=%q err=%v read=%d closes=%d", stack, err, file.n, file.closes)
	}
}
