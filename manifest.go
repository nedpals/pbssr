package pbssr

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"strings"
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
		return nil, fmt.Errorf("pbssr: decode build manifest %q: %w", BuildManifestPath, err)
	}
	if manifest.Version != 1 {
		return nil, fmt.Errorf("pbssr: unsupported build manifest %q version %d (expected 1)", BuildManifestPath, manifest.Version)
	}
	for _, path := range []string{manifest.Entry, manifest.Template} {
		if path != "" && (!validManifestPath(path) || path == ".") {
			return nil, fmt.Errorf("pbssr: invalid build manifest %q path %q", BuildManifestPath, path)
		}
	}
	if manifest.ClientDir != "" && manifest.ClientDir != "." && !validManifestPath(manifest.ClientDir) {
		return nil, fmt.Errorf("pbssr: invalid build manifest %q path %q", BuildManifestPath, manifest.ClientDir)
	}
	var missing []string
	if manifest.Entry == "" {
		missing = append(missing, "entry")
	}
	if manifest.Template == "" {
		missing = append(missing, "template")
	}
	if manifest.GlobalName == "" {
		missing = append(missing, "globalName")
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("pbssr: incomplete build manifest %q: missing %s", BuildManifestPath, strings.Join(missing, ", "))
	}
	if manifest.ClientDir != "" && manifest.ClientDir != "." {
		for _, privatePath := range []string{manifest.Entry, BuildManifestPath} {
			if privatePath == manifest.ClientDir || strings.HasPrefix(privatePath, manifest.ClientDir+"/") {
				return nil, fmt.Errorf("pbssr: build manifest %q private path %q overlaps clientDir %q", BuildManifestPath, privatePath, manifest.ClientDir)
			}
		}
	}
	return &manifest, nil
}

// Manifest paths use portable slash-separated filesystem names on every host.
func validManifestPath(name string) bool {
	return fs.ValidPath(name) && !strings.ContainsAny(name, "\\\x00")
}
