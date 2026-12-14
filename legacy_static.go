package pbssr

import (
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
)

var errLegacyStaticDenied = fmt.Errorf("pbssr: unavailable legacy asset: %w", fs.ErrNotExist)

// legacyStaticFS serves flat disk builds. The build tree and its mount points
// must be operator-controlled. Root confines file opens. The path and identity
// checks assume operators don't change aliases during a lookup.
type legacyStaticFS struct {
	root    *os.Root
	private []legacyPrivatePath
}

type legacyPrivatePath struct {
	relative string // slash-separated name in root, when applicable
	disk     string // configured path, including private artifacts outside root
}

func newLegacyStaticFS(root *os.Root, manifest *BuildManifest, renderer Config) *legacyStaticFS {
	static := &legacyStaticFS{root: root}
	dir := root.Name()
	resolvedDir, _ := filepath.EvalSymlinks(dir)
	add := func(disk string) {
		absolute, err := filepath.Abs(disk)
		if err != nil {
			return
		}
		private := legacyPrivatePath{disk: absolute}
		for _, base := range []string{dir, resolvedDir} {
			if base != "" && pathWithin(base, absolute) {
				relative, _ := filepath.Rel(base, absolute)
				private.relative = filepath.ToSlash(relative)
				break
			}
		}
		for _, existing := range static.private {
			if existing == private {
				return
			}
		}
		static.private = append(static.private, private)
	}
	addBundle := func(disk string) {
		add(disk)
		add(disk + ".map")
		if resolved, err := resolveBuildPath(disk); err == nil {
			add(resolved)
			add(resolved + ".map")
		}
	}
	for _, name := range []string{"server", ".vite", BuildManifestPath} {
		add(filepath.Join(dir, name))
	}
	addBundle(filepath.Join(dir, "server", "entry-server.cjs"))
	if manifest != nil {
		addBundle(filepath.Join(dir, filepath.FromSlash(manifest.Entry)))
	}
	if renderer.BundleFS == nil && len(renderer.BundleBytes) == 0 && renderer.BundlePath != "" {
		addBundle(renderer.BundlePath)
	}
	return static
}

func (s *legacyStaticFS) privatePath(name string) bool {
	if !fs.ValidPath(name) {
		return false
	}
	for _, private := range s.private {
		if private.relative == "" || private.relative == "." {
			continue
		}
		remainder := name
		matches := true
		for part := range strings.SplitSeq(private.relative, "/") {
			var candidate string
			candidate, remainder, _ = strings.Cut(remainder, "/")
			if !strings.EqualFold(part, candidate) {
				matches = false
				break
			}
		}
		if matches {
			return true
		}
	}
	return false
}

func (s *legacyStaticFS) Open(name string) (fs.File, error) {
	info, err := s.Stat(name)
	if err != nil {
		return nil, err
	}
	file, err := s.root.Open(filepath.FromSlash(name))
	if err != nil {
		return nil, err
	}
	if info.IsDir() {
		return &legacyStaticDir{ReadDirFile: file, static: s, name: name}, nil
	}
	return file, nil
}

func (s *legacyStaticFS) Stat(name string) (fs.FileInfo, error) {
	if _, err := filepath.Localize(name); err != nil {
		return nil, &fs.PathError{Op: "stat", Path: name, Err: fs.ErrInvalid}
	}
	denied := &fs.PathError{Op: "stat", Path: name, Err: errLegacyStaticDenied}
	if s.privatePath(name) {
		return nil, denied
	}

	// Check each prefix before descending. Rejecting symlinks here keeps the
	// flat layout from needing a second resolver that mirrors os.Root.
	var ancestors []fs.FileInfo
	current := "."
	for part := range strings.SplitSeq("./"+name, "/") {
		current = path.Join(current, part)
		info, err := s.root.Lstat(filepath.FromSlash(current))
		if err != nil {
			return nil, err
		}
		if !info.IsDir() && !info.Mode().IsRegular() {
			return nil, denied
		}
		ancestors = append(ancestors, info)
	}

	// Match file identity for hard links, alternative filesystem spellings and
	// the public-looking target of a link from a known private path.
	for _, private := range s.private {
		var info fs.FileInfo
		if private.relative != "" {
			info, _ = s.root.Stat(filepath.FromSlash(private.relative))
		}
		if info == nil {
			// A configured artifact may live outside the root or be named by
			// an absolute symlink, which Root deliberately cannot follow.
			info, _ = os.Stat(private.disk)
		}
		for _, ancestor := range ancestors {
			if info != nil && os.SameFile(info, ancestor) {
				return nil, denied
			}
		}
	}
	return ancestors[len(ancestors)-1], nil
}

// Keep direct reads and directory enumeration under the same asset policy.
// Expose the filesystem directory interface so every listing uses this filter.
type legacyStaticDir struct {
	fs.ReadDirFile
	static *legacyStaticFS
	name   string
}

func (d *legacyStaticDir) ReadDir(n int) ([]fs.DirEntry, error) {
	var visible []fs.DirEntry
	remaining := n
	for {
		entries, err := d.ReadDirFile.ReadDir(remaining)
		for _, entry := range entries {
			if _, err := d.static.Stat(path.Join(d.name, entry.Name())); err == nil {
				visible = append(visible, entry)
			}
		}
		// Positive reads must fill the requested count, unless exhausted. EOF
		// is reported on the next read if this one produced any visible entries.
		if err == io.EOF && len(visible) > 0 {
			return visible, nil
		}
		if err != nil || n <= 0 || len(visible) == n {
			return visible, err
		}
		remaining = n - len(visible)
	}
}
