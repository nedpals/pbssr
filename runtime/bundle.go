package runtime

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/dop251/goja"
	"github.com/dop251/goja/parser"
)

const (
	defaultBundleName = "entry-server.cjs"
	maxBundleBytes    = 16 << 20
)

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
// BundleBytes to construct one. The zero value leaves source selection to the
// legacy fields of Config.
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
	legacy    bool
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

func resolveBundle(cfg Config) Bundle {
	if cfg.Bundle.kind != bundleUnset {
		return cfg.Bundle
	}
	if len(cfg.BundleBytes) > 0 {
		b := BundleBytes(cfg.BundleName, cfg.BundleBytes)
		b.legacy = true
		return b
	}
	path := cfg.BundlePath
	if path == "" && cfg.BuildDir != "" {
		path = filepath.Join(cfg.BuildDir, "server", defaultBundleName)
	}
	if path == "" && cfg.BundleFS == nil {
		return Bundle{}
	}
	b := BundleFile(path)
	if cfg.BundleFS != nil {
		b = BundleFS(cfg.BundleFS, strings.TrimPrefix(filepath.ToSlash(path), "/"))
	}
	b.legacy = true
	b.devReload = !cfg.FixedBundle
	return b
}

func (b Bundle) stat() (fs.FileInfo, error) {
	if b.kind == bundleFS {
		return fs.Stat(b.files, b.name)
	}
	return os.Stat(b.name)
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
		if !b.legacy && (b.files == nil || b.name == "." || !fs.ValidPath(b.name)) {
			return nil, fmt.Errorf("pbssr: invalid bundle filesystem or path %q", b.name)
		}
		data, err = readBundleFile(b.files.Open(b.name))
	case bundleFile:
		if !b.legacy && b.name == "" {
			return nil, errors.New("pbssr: empty bundle file path")
		}
		data, err = readBundleFile(os.Open(b.name))
	}
	if err != nil {
		return nil, bundleIOError("read", err)
	}
	if !b.legacy && len(data) == 0 {
		return nil, fmt.Errorf("pbssr: empty bundle %q", b.name)
	}
	return data, nil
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
	// Preserve Goja's disk lookup for legacy sources and BundleFile, but
	// replace its unbounded os.ReadFile. Goja ignores unavailable maps.
	if b.legacy || b.kind == bundleFile {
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
