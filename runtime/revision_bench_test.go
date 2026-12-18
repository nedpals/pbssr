package runtime_test

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/nedpals/playground/pbssr/runtime"
)

func writeBenchBundle(b *testing.B, size int) string {
	b.Helper()
	var buf bytes.Buffer
	buf.WriteString(bundleV1)
	if buf.Len() < size {
		buf.WriteByte('\n')
		buf.WriteString("// ")
		buf.Write(bytes.Repeat([]byte("a"), size-buf.Len()))
	}
	path := filepath.Join(b.TempDir(), "bundle.cjs")
	if err := os.WriteFile(path, buf.Bytes(), 0600); err != nil {
		b.Fatal(err)
	}
	return path
}

func BenchmarkCheckedRevisionImmutable(b *testing.B) {
	path := writeBenchBundle(b, 600<<10)
	r := runtime.New(runtime.Config{
		Bundle: runtime.BundleFile(path),
	})
	defer r.Close()
	if _, err := r.CheckedRevision(b.Context()); err != nil {
		b.Fatal(err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rev, err := r.CheckedRevision(b.Context())
		if err != nil || rev != 1 {
			b.Fatalf("CheckedRevision: rev=%d err=%v", rev, err)
		}
	}
}

func BenchmarkCheckedRevisionDevReload(b *testing.B) {
	for _, tc := range []struct {
		name string
		size int
	}{
		{name: "small", size: len(bundleV1)},
		{name: "600KB", size: 600 << 10},
	} {
		b.Run(tc.name, func(b *testing.B) {
			path := writeBenchBundle(b, tc.size)
			r := runtime.New(runtime.Config{
				Bundle: runtime.BundleFile(path).WithDevReload(),
			})
			defer r.Close()
			if _, err := r.CheckedRevision(b.Context()); err != nil {
				b.Fatal(err)
			}

			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				rev, err := r.CheckedRevision(b.Context())
				if err != nil || rev != 1 {
					b.Fatalf("CheckedRevision: rev=%d err=%v", rev, err)
				}
			}
		})
	}
}
