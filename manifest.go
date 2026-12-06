package pbssr

import (
	"encoding/json"
	"fmt"
	"io/fs"
)

const BuildManifestPath = "server/pbssr-manifest.json"

// BuildManifest connects the Vite output to a Go host. It is a PBSSR descriptor,
// separate from Vite's client asset manifest and SSR preload manifest.
type BuildManifest struct {
	Version    int    `json:"version"`
	Entry      string `json:"entry"`
	GlobalName string `json:"globalName"`
	Template   string `json:"template"`
	ClientDir  string `json:"clientDir,omitempty"`
}

// LoadBuildManifest reads and validates the versioned descriptor in a build FS.
// A missing descriptor retains fs.ErrNotExist so hosts can support older builds.
func LoadBuildManifest(files fs.FS) (*BuildManifest, error) {
	data, err := fs.ReadFile(files, BuildManifestPath)
	if err != nil {
		return nil, err
	}
	var manifest BuildManifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		return nil, fmt.Errorf("pbssr: decode build manifest: %w", err)
	}
	if manifest.Version != 1 {
		return nil, fmt.Errorf("pbssr: unsupported build manifest version %d", manifest.Version)
	}
	for _, path := range []string{manifest.Entry, manifest.Template} {
		if path != "" && (!fs.ValidPath(path) || path == ".") {
			return nil, fmt.Errorf("pbssr: invalid build manifest path %q", path)
		}
	}
	if manifest.ClientDir != "" && manifest.ClientDir != "." && !fs.ValidPath(manifest.ClientDir) {
		return nil, fmt.Errorf("pbssr: invalid build manifest path %q", manifest.ClientDir)
	}
	if manifest.Entry == "" || manifest.Template == "" || manifest.GlobalName == "" {
		return nil, fmt.Errorf("pbssr: incomplete build manifest")
	}
	return &manifest, nil
}
