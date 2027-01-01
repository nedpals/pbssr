package prerender

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	lockRetryInterval = 10 * time.Millisecond
	lockMaxWait       = 5 * time.Second
)

type destPaths struct {
	parent    string
	canonical string
}

func validateDestination(raw string, staticFS fs.FS) (destPaths, error) {
	if raw == "" {
		return destPaths{}, errors.New("prerender: Destination must not be empty")
	}
	if strings.ContainsRune(raw, '\x00') {
		return destPaths{}, fmt.Errorf("prerender: invalid Destination %q", raw)
	}
	abs, err := filepath.Abs(raw)
	if err != nil {
		return destPaths{}, fmt.Errorf("prerender: resolve Destination %q: %w", raw, err)
	}
	abs = filepath.Clean(abs)
	parent := filepath.Dir(abs)
	if parent == abs {
		return destPaths{}, fmt.Errorf("prerender: Destination %q must not be a filesystem root", raw)
	}
	base := filepath.Base(abs)
	if base == "." || base == ".." || base == string(filepath.Separator) {
		return destPaths{}, fmt.Errorf("prerender: invalid Destination %q", raw)
	}

	parentInfo, err := os.Stat(parent)
	if err != nil {
		return destPaths{}, fmt.Errorf("prerender: Destination parent %q: %w", parent, err)
	}
	if !parentInfo.IsDir() {
		return destPaths{}, fmt.Errorf("prerender: Destination parent %q is not a directory", parent)
	}
	realParent, err := filepath.EvalSymlinks(parent)
	if err != nil {
		return destPaths{}, fmt.Errorf("prerender: resolve Destination parent %q: %w", parent, err)
	}
	canonical := filepath.Join(realParent, base)
	if filepath.Dir(canonical) == canonical {
		return destPaths{}, fmt.Errorf("prerender: Destination %q must not be a filesystem root", raw)
	}

	if err := rejectUnsafeTarget(canonical, staticFS); err != nil {
		return destPaths{}, err
	}
	if _, err := inspectDestination(canonical); err != nil {
		return destPaths{}, err
	}
	return destPaths{parent: realParent, canonical: canonical}, nil
}

func rejectUnsafeTarget(canonical string, staticFS fs.FS) error {
	if cwd, err := os.Getwd(); err == nil {
		if realCwd, err := filepath.EvalSymlinks(cwd); err == nil && pathWithin(canonical, realCwd) {
			return fmt.Errorf("prerender: Destination %q must not equal or contain the current working directory %q", canonical, realCwd)
		}
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		if realHome, err := filepath.EvalSymlinks(home); err == nil && pathWithin(canonical, realHome) {
			return fmt.Errorf("prerender: Destination %q must not equal or contain home directory %q", canonical, realHome)
		}
	}
	if tmp := os.TempDir(); tmp != "" {
		if realTmp, err := filepath.EvalSymlinks(tmp); err == nil && canonical == realTmp {
			return fmt.Errorf("prerender: Destination %q must not be the temporary directory root", canonical)
		}
	}
	if staticFS != nil {
		if staticInfo, err := fs.Stat(staticFS, "."); err == nil {
			// Check destination (if present) and all ancestors of destination.
			for cur := canonical; ; cur = filepath.Dir(cur) {
				if fi, err := os.Stat(cur); err == nil && os.SameFile(staticInfo, fi) {
					return fmt.Errorf("prerender: Destination %q overlaps site static directory", canonical)
				}
				next := filepath.Dir(cur)
				if next == cur {
					break
				}
			}
		}
	}
	return nil
}

func pathWithin(base, target string) bool {
	rel, err := filepath.Rel(base, target)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

// inspectDestination validates that canonical either does not exist (exists == false),
// is an empty directory, or is a non-empty directory containing the exact ownership marker.
func inspectDestination(canonical string) (bool, error) {
	info, err := os.Lstat(canonical)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("prerender: inspect Destination %q: %w", canonical, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return false, fmt.Errorf("prerender: Destination %q must not be a symlink", canonical)
	}
	if !info.IsDir() {
		return false, fmt.Errorf("prerender: Destination %q exists and is not a directory", canonical)
	}
	entries, err := os.ReadDir(canonical)
	if err != nil {
		return false, fmt.Errorf("prerender: read Destination %q: %w", canonical, err)
	}
	if len(entries) == 0 {
		return true, nil
	}
	markerPath := filepath.Join(canonical, ownershipMarker)
	markerInfo, err := os.Lstat(markerPath)
	if err != nil {
		return false, fmt.Errorf("prerender: Destination %q is not empty and lacks ownership marker %q", canonical, ownershipMarker)
	}
	if !markerInfo.Mode().IsRegular() {
		return false, fmt.Errorf("prerender: Destination %q ownership marker %q is not a regular file", canonical, ownershipMarker)
	}
	data, err := os.ReadFile(markerPath)
	if err != nil {
		return false, fmt.Errorf("prerender: read ownership marker in %q: %w", canonical, err)
	}
	if string(data) != ownershipMarkerContent {
		return false, fmt.Errorf("prerender: Destination %q ownership marker %q has unexpected content", canonical, ownershipMarker)
	}
	return true, nil
}

func writeMarkerFile(stageDir string) error {
	markerPath := filepath.Join(stageDir, ownershipMarker)
	f, err := os.OpenFile(markerPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return fmt.Errorf("prerender: write ownership marker: %w", err)
	}
	if _, err := f.WriteString(ownershipMarkerContent); err != nil {
		_ = f.Close()
		return fmt.Errorf("prerender: write ownership marker: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("prerender: close ownership marker: %w", err)
	}
	return nil
}

func lockFilePath(dest destPaths) string {
	// Fold case so case-insensitive filesystems serialize aliases (e.g. "out" and "Out").
	sum := sha256.Sum256([]byte(strings.ToLower(filepath.Base(dest.canonical))))
	return filepath.Join(dest.parent, ".pbssr-prerender-"+hex.EncodeToString(sum[:8])+".lock")
}

func acquireLock(ctx context.Context, dest destPaths) (func() error, error) {
	path := lockFilePath(dest)
	deadline := time.Now().Add(lockMaxWait)
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			_, _ = fmt.Fprintf(f, "pid=%d\n", os.Getpid())
			_ = f.Close()
			return func() error {
				if rmErr := os.Remove(path); rmErr != nil && !errors.Is(rmErr, fs.ErrNotExist) {
					return fmt.Errorf("prerender: remove publication lock %q: %w", path, rmErr)
				}
				return nil
			}, nil
		}
		if !errors.Is(err, fs.ErrExist) {
			return nil, fmt.Errorf("prerender: acquire publication lock %q: %w", path, err)
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("prerender: concurrent publication in progress for %q (lock %q exists)", dest.canonical, path)
		}
		timer := time.NewTimer(lockRetryInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
}

func reserveBackupPath(parent string) (string, error) {
	var raw [8]byte
	for range 16 {
		if _, err := rand.Read(raw[:]); err != nil {
			return "", fmt.Errorf("prerender: generate backup path: %w", err)
		}
		candidate := filepath.Join(parent, ".pbssr-prerender-backup-"+hex.EncodeToString(raw[:]))
		_, err := os.Lstat(candidate)
		if errors.Is(err, fs.ErrNotExist) {
			return candidate, nil
		}
		if err != nil {
			return "", fmt.Errorf("prerender: probe backup path: %w", err)
		}
	}
	return "", errors.New("prerender: failed to reserve unique backup directory path")
}

func publishStage(ctx context.Context, dest destPaths, stageDir string) (swapped bool, retErr error) {
	unlock, err := acquireLock(ctx, dest)
	if err != nil {
		return false, err
	}
	defer func() {
		if uErr := unlock(); uErr != nil {
			retErr = errors.Join(retErr, uErr)
		}
	}()

	if err := ctx.Err(); err != nil {
		return false, err
	}
	exists, err := inspectDestination(dest.canonical)
	if err != nil {
		return false, err
	}

	if !exists {
		if err := os.Rename(stageDir, dest.canonical); err != nil {
			return false, fmt.Errorf("prerender: publish %q: %w", dest.canonical, err)
		}
		return true, nil
	}

	backupDir, err := reserveBackupPath(dest.parent)
	if err != nil {
		return false, err
	}
	if err := os.Rename(dest.canonical, backupDir); err != nil {
		return false, fmt.Errorf("prerender: move prior export aside: %w", err)
	}
	if err := os.Rename(stageDir, dest.canonical); err != nil {
		rollbackErr := os.Rename(backupDir, dest.canonical)
		if rollbackErr != nil {
			return false, fmt.Errorf("prerender: publish %q failed (%w) and rollback from %q failed (%w)", dest.canonical, err, backupDir, rollbackErr)
		}
		return false, fmt.Errorf("prerender: publish %q: %w", dest.canonical, err)
	}
	if err := os.RemoveAll(backupDir); err != nil {
		return true, fmt.Errorf("prerender: published %q, but failed to remove backup %q: %w", dest.canonical, backupDir, err)
	}
	return true, nil
}
