package pbssr

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// openClientRoot rejects aliases between the public root and private build paths.
// Build files must remain operator-controlled; these checks are not a defense
// against concurrent changes to the build tree.
func openClientRoot(buildDir, clientDir, entry string) (*os.Root, error) {
	build, err := filepath.EvalSymlinks(buildDir)
	if err != nil {
		return nil, err
	}
	build, err = filepath.Abs(build)
	if err != nil {
		return nil, err
	}
	client, err := filepath.EvalSymlinks(filepath.Join(buildDir, filepath.FromSlash(clientDir)))
	if err != nil {
		return nil, err
	}
	client, err = filepath.Abs(client)
	if err != nil {
		return nil, err
	}
	if client == build || !pathWithin(build, client) {
		return nil, fmt.Errorf("client directory must resolve to a strict descendant of the build directory")
	}
	for _, name := range []string{entry, entry + ".map", SSRManifestPath, EmailManifestPath, LibraryManifestPath} {
		private, err := resolveBuildPath(filepath.Join(buildDir, filepath.FromSlash(name)))
		if err != nil {
			return nil, fmt.Errorf("private build path %q: %w", name, err)
		}
		private, err = filepath.Abs(private)
		if err != nil {
			return nil, err
		}
		dir := filepath.Dir(private)
		if pathWithin(client, private) || pathWithin(client, dir) || pathWithin(dir, client) {
			return nil, fmt.Errorf("client directory overlaps private build path %q", name)
		}
	}
	return os.OpenRoot(client)
}

func pathWithin(base, name string) bool {
	rel, err := filepath.Rel(base, name)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

// Resolve existing ancestors even when a build output has not been written yet.
func resolveBuildPath(name string) (string, error) {
	resolved, err := filepath.EvalSymlinks(name)
	if err == nil || !errors.Is(err, fs.ErrNotExist) {
		return resolved, err
	}
	parent := filepath.Dir(name)
	if parent == name {
		return "", err
	}
	resolved, err = resolveBuildPath(parent)
	if err != nil {
		return "", err
	}
	return filepath.Join(resolved, filepath.Base(name)), nil
}
