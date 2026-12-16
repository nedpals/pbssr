package pbssr

import (
	"os"
	"path/filepath"
	"testing"
)

func writeTestBuildManifest(t *testing.T, dir string, data []byte) error {
	t.Helper()
	return writeTestTargetManifest(dir, ManifestKindSSR, data)
}

func writeTestTargetManifest(dir string, kind ManifestKind, data []byte) error {
	manifestPath, err := ManifestPath(kind)
	if err != nil {
		return err
	}
	full := filepath.Join(dir, filepath.FromSlash(manifestPath))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		return err
	}
	return os.WriteFile(full, data, 0o600)
}
