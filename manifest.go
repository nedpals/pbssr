package pbssr

import (
	"io/fs"

	"github.com/nedpals/playground/pbssr/internal/manifest"
)

// Canonical per-target manifest paths relative to the build output root.
const (
	SSRManifestPath     = manifest.SSRManifestPath
	EmailManifestPath   = manifest.EmailManifestPath
	LibraryManifestPath = manifest.LibraryManifestPath
)

// ManifestKind identifies the build target described by a target manifest.
type ManifestKind = manifest.ManifestKind

const (
	ManifestKindSSR     = manifest.ManifestKindSSR
	ManifestKindEmail   = manifest.ManifestKindEmail
	ManifestKindLibrary = manifest.ManifestKindLibrary
)

// BuildGeneration points at one immutable, complete build revision.
type BuildGeneration = manifest.BuildGeneration

// BuildManifest connects the Vite output to a Go host.
type BuildManifest = manifest.BuildManifest

// ManifestPath returns the canonical relative manifest path for kind.
func ManifestPath(kind ManifestKind) (string, error) {
	return manifest.ManifestPath(kind)
}

// LoadTargetManifest reads and validates the versioned descriptor for the
// requested target from its canonical per-target manifest path. A missing
// descriptor returns fs.ErrNotExist unchanged so callers can detect an unbuilt
// directory. A manifest whose kind does not match the requested target is
// rejected rather than silently reinterpreted.
func LoadTargetManifest(files fs.FS, kind ManifestKind) (*BuildManifest, error) {
	return manifest.LoadTargetManifest(files, kind)
}

// LoadBuildManifest reads and validates the SSR target manifest. Callers that
// may consume email or library targets should use LoadTargetManifest with an
// explicit kind to avoid ambiguity.
func LoadBuildManifest(files fs.FS) (*BuildManifest, error) {
	return manifest.LoadTargetManifest(files, manifest.ManifestKindSSR)
}

// ValidCapabilityID reports whether id is a syntactically valid namespaced
// capability identifier (lowercase ASCII dot-separated segments, such as
// "web.fetch" or "web.streams.readable").
func ValidCapabilityID(id string) bool {
	return manifest.ValidCapabilityID(id)
}
