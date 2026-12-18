package runtime

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"net/url"
	"os"
	"sync"

	"github.com/dop251/goja"
	"github.com/dop251/goja/parser"
)

const (
	defaultBundleName = "entry-server.cjs"
	maxBundleBytes    = 16 << 20
	digestChunkBytes  = 32 << 10
)

type digestScratch struct {
	buf [digestChunkBytes]byte
	h   hash.Hash
}

var digestPool = sync.Pool{
	New: func() any {
		return &digestScratch{h: sha256.New()}
	},
}

// ErrBundleTooLarge indicates that a JavaScript entry exceeds 16 MiB.
var ErrBundleTooLarge = errors.New("pbssr: bundle exceeds 16 MiB")

type bundleKind uint8

const (
	bundleUnset bundleKind = iota
	bundleFile
	bundleFS
	bundleBytes
)

// Bundle describes a trusted JavaScript source. Use BundleFile, BundleFS, or
// BundleBytes to construct one.
//
// Each runtime loads its bundle lazily and retains its first successfully
// validated revision by default. File and FS sources can opt into dev reload.
type Bundle struct {
	kind      bundleKind
	name      string
	files     fs.FS
	data      []byte
	tooLarge  bool
	devReload bool
}

// BundleFile uses a path on the OS filesystem. The path also serves as the
// generated filename for diagnostics and relative source map references.
func BundleFile(path string) Bundle {
	return Bundle{kind: bundleFile, name: path}
}

// BundleFS uses a slash-separated fs.ValidPath within files. The path doubles as
// the generated filename. External source maps are read from the same FS.
func BundleFS(files fs.FS, path string) Bundle {
	return Bundle{kind: bundleFS, name: path, files: files}
}

// BundleBytes copies up to 16 MiB of data. Larger inputs are rejected on load
// without copying or retaining them. Name is the virtual filename for diagnostics and
// inline source maps. An empty name defaults to "entry-server.cjs". External
// source map references are ignored.
func BundleBytes(name string, data []byte) Bundle {
	if name == "" {
		name = defaultBundleName
	}
	if len(data) > maxBundleBytes {
		return Bundle{kind: bundleBytes, name: name, tooLarge: true}
	}
	return Bundle{kind: bundleBytes, name: name, data: bytes.Clone(data)}
}

// IsZero reports whether no source was selected, even distinguishing an
// explicitly invalid source such as BundleFile("") from an absent one.
func (b Bundle) IsZero() bool { return b.kind == bundleUnset }

// FilePath returns the OS path for disk-backed bundles, or "" for other sources.
func (b Bundle) FilePath() string {
	if b.kind == bundleFile {
		return b.name
	}
	return ""
}

// FSPath returns the path within a supplied filesystem, or "" for other sources.
func (b Bundle) FSPath() string {
	if b.kind == bundleFS {
		return b.name
	}
	return ""
}

// Name returns the generated filename, which is stable across reloads.
func (b Bundle) Name() string { return b.name }

// WithDevReload returns a copy that checks for changed entry bytes on each use.
// It has no effect on a byte-backed bundle. Changes to an external map alone
// do not trigger a reload.
func (b Bundle) WithDevReload() Bundle {
	b.devReload = b.kind == bundleFile || b.kind == bundleFS
	return b
}

func (b Bundle) read() ([]byte, error) {
	var data []byte
	var err error
	switch b.kind {
	case bundleUnset:
		return nil, bundleIOError("read", fs.ErrNotExist)
	case bundleBytes:
		if b.tooLarge {
			return nil, ErrBundleTooLarge
		}
		data = b.data
	case bundleFS:
		if b.files == nil || b.name == "." || !fs.ValidPath(b.name) {
			return nil, fmt.Errorf("pbssr: invalid bundle filesystem or path %q", b.name)
		}
		data, err = readBundleFile(b.files.Open(b.name))
	case bundleFile:
		if b.name == "" {
			return nil, errors.New("pbssr: empty bundle file path")
		}
		data, err = readBundleFile(os.Open(b.name))
	}
	if err != nil {
		return nil, bundleIOError("read", err)
	}
	if len(data) == 0 {
		return nil, fmt.Errorf("pbssr: empty bundle %q", b.name)
	}
	return data, nil
}

func (b Bundle) digest() ([sha256.Size]byte, error) {
	var zero [sha256.Size]byte
	var sum [sha256.Size]byte
	var total int64
	var err error
	switch b.kind {
	case bundleUnset:
		return zero, bundleIOError("read", fs.ErrNotExist)
	case bundleBytes:
		if b.tooLarge {
			return zero, ErrBundleTooLarge
		}
		if len(b.data) == 0 {
			return zero, fmt.Errorf("pbssr: empty bundle %q", b.name)
		}
		return sha256.Sum256(b.data), nil
	case bundleFS:
		if b.files == nil || b.name == "." || !fs.ValidPath(b.name) {
			return zero, fmt.Errorf("pbssr: invalid bundle filesystem or path %q", b.name)
		}
		sum, total, err = digestBundleFile(b.files.Open(b.name))
	case bundleFile:
		if b.name == "" {
			return zero, errors.New("pbssr: empty bundle file path")
		}
		sum, total, err = digestBundleFile(os.Open(b.name))
	}
	if err != nil {
		return zero, bundleIOError("read", err)
	}
	if total == 0 {
		return zero, fmt.Errorf("pbssr: empty bundle %q", b.name)
	}
	return sum, nil
}

func digestBundleFile(f fs.File, err error) ([sha256.Size]byte, int64, error) {
	var sum [sha256.Size]byte
	if err != nil {
		return sum, 0, err
	}
	defer f.Close()
	if info, err := f.Stat(); err == nil && info.Size() > maxBundleBytes {
		return sum, 0, ErrBundleTooLarge
	}
	scratch := digestPool.Get().(*digestScratch)
	defer digestPool.Put(scratch)
	scratch.h.Reset()

	r := io.LimitReader(f, maxBundleBytes+1)
	var total int64
	for {
		n, readErr := r.Read(scratch.buf[:])
		if n > 0 {
			total += int64(n)
			if total > maxBundleBytes {
				return sum, total, ErrBundleTooLarge
			}
			_, _ = scratch.h.Write(scratch.buf[:n])
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return sum, total, readErr
		}
	}
	scratch.h.Sum(sum[:0])
	return sum, total, nil
}

// Entries and external maps each get a separate budget. Stat can reject a
// known oversize file early, but a growing file or custom FS can report less.
func readBundleFile(f fs.File, err error) ([]byte, error) {
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if info, err := f.Stat(); err == nil && info.Size() > maxBundleBytes {
		return nil, ErrBundleTooLarge
	}
	// LimitReader counts down. The constant extra byte distinguishes an
	// exact fit from a truncated source without adding to an observed size.
	data, err := io.ReadAll(io.LimitReader(f, maxBundleBytes+1))
	if len(data) > maxBundleBytes {
		return nil, ErrBundleTooLarge
	}
	if err != nil {
		return nil, err
	}
	return data, nil
}

func bundleIOError(op string, err error) error {
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%w: %w", ErrBundleNotFound, err)
	}
	return fmt.Errorf("pbssr: %s bundle: %w", op, err)
}

func (b Bundle) compile(data []byte) (*goja.Program, error) {
	ast, err := goja.Parse(b.name, string(data), parser.WithSourceMapLoader(b.readSourceMap))
	if err != nil {
		return nil, err
	}
	return goja.CompileAST(ast, false)
}

func (b Bundle) readSourceMap(name string) ([]byte, error) {
	ref, err := url.Parse(name)
	if err != nil {
		return nil, nil
	}
	// Preserve Goja's disk lookup for BundleFile, but replace its unbounded
	// os.ReadFile. Goja ignores unavailable maps.
	if b.kind == bundleFile {
		if ref.Scheme == "" || ref.Scheme == "file" {
			return readBundleFile(os.Open(ref.Path))
		}
		return nil, nil
	}
	if b.kind != bundleFS || ref.Scheme != "" || ref.Host != "" || !fs.ValidPath(ref.Path) {
		return nil, nil
	}
	return readBundleFile(b.files.Open(ref.Path))
}
