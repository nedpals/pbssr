// Package manifest holds pure PBSSR build-manifest types, paths, parsing, and
// validation. It intentionally imports only the standard library so lower-level
// consumers such as pbssr/email can read manifests without pulling in the HTTP,
// SSR, Site, or Fetch stack.
package manifest

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"strings"
)

// Canonical per-target manifest paths relative to the build output root.
const (
	SSRManifestPath     = "server/ssr/pbssr-manifest.json"
	EmailManifestPath   = "server/email/pbssr-manifest.json"
	LibraryManifestPath = "server/library/pbssr-manifest.json"
)

// ManifestKind identifies the build target described by a target manifest.
type ManifestKind string

const (
	ManifestKindSSR     ManifestKind = "ssr"
	ManifestKindEmail   ManifestKind = "email"
	ManifestKindLibrary ManifestKind = "library"
)

// ManifestPath returns the canonical relative manifest path for kind.
func ManifestPath(kind ManifestKind) (string, error) {
	switch kind {
	case ManifestKindSSR:
		return SSRManifestPath, nil
	case ManifestKindEmail:
		return EmailManifestPath, nil
	case ManifestKindLibrary:
		return LibraryManifestPath, nil
	default:
		return "", fmt.Errorf("pbssr: invalid manifest kind %q (expected %q, %q, or %q)", kind, ManifestKindSSR, ManifestKindEmail, ManifestKindLibrary)
	}
}

// BuildGeneration points at one immutable, complete build revision. All paths
// are relative to the build root and live inside Dir, so readers that resolve
// these paths cannot observe files from a different publication.
type BuildGeneration struct {
	ID       string `json:"id"`
	Dir      string `json:"dir"`
	Entry    string `json:"entry"`
	Map      string `json:"map,omitempty"`
	Template string `json:"template,omitempty"`
}

// BuildManifest connects the Vite output to a Go host. It is a PBSSR descriptor,
// separate from Vite's client asset manifest and SSR preload manifest.
//
// Version 2 manifests declare the build kind, global, entry, and optional
// runtime capability requirements (requires). Generation is optional and
// additive: Entry, Template, and ClientDir remain the stable locations, while
// Generation carries the immutable revision paths that generation-aware
// readers pin and read.
type BuildManifest struct {
	Version    int              `json:"version"`
	Kind       ManifestKind     `json:"kind"`
	Entry      string           `json:"entry"`
	Global     string           `json:"global"`
	Template   string           `json:"template,omitempty"`
	ClientDir  string           `json:"clientDir,omitempty"`
	Requires   []string         `json:"requires,omitempty"`
	Generation *BuildGeneration `json:"generation,omitempty"`
}

// EffectiveKind returns the manifest target kind.
func (m BuildManifest) EffectiveKind() ManifestKind {
	return m.Kind
}

// EffectiveGlobal returns the configured JavaScript global name.
func (m BuildManifest) EffectiveGlobal() string {
	return m.Global
}

// EffectiveEntry returns the immutable generation entry path when present,
// falling back to the stable compatibility entry path.
func (m BuildManifest) EffectiveEntry() string {
	if m.Generation != nil && m.Generation.Entry != "" {
		return m.Generation.Entry
	}
	return m.Entry
}

// EffectiveMap returns the immutable generation source map path when present,
// falling back to the entry path plus ".map".
func (m BuildManifest) EffectiveMap() string {
	if m.Generation != nil && m.Generation.Map != "" {
		return m.Generation.Map
	}
	return m.EffectiveEntry() + ".map"
}

// EffectiveTemplate returns the immutable generation template path when present,
// falling back to the stable compatibility template path.
func (m BuildManifest) EffectiveTemplate() string {
	if m.Generation != nil && m.Generation.Template != "" {
		return m.Generation.Template
	}
	return m.Template
}

// GenerationID returns the immutable generation identifier, or "" when the manifest has no generation.
func (m BuildManifest) GenerationID() string {
	if m.Generation == nil {
		return ""
	}
	return m.Generation.ID
}

// LoadTargetManifest reads and validates the versioned descriptor for the
// requested target from its canonical per-target manifest path. A missing
// descriptor returns fs.ErrNotExist unchanged so callers can detect an unbuilt
// directory. A manifest whose kind does not match the requested target is
// rejected rather than silently reinterpreted.
func LoadTargetManifest(files fs.FS, kind ManifestKind) (*BuildManifest, error) {
	manifestPath, err := ManifestPath(kind)
	if err != nil {
		return nil, err
	}
	data, err := fs.ReadFile(files, manifestPath)
	if err != nil {
		return nil, err
	}
	var manifest BuildManifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		return nil, fmt.Errorf("pbssr: decode build manifest %q: %w", manifestPath, err)
	}
	if manifest.Version != 2 {
		return nil, fmt.Errorf("pbssr: unsupported build manifest %q version %d (expected 2)", manifestPath, manifest.Version)
	}
	switch manifest.Kind {
	case ManifestKindSSR, ManifestKindEmail, ManifestKindLibrary:
	default:
		return nil, fmt.Errorf("pbssr: invalid build manifest %q kind %q (expected %q, %q, or %q)", manifestPath, manifest.Kind, ManifestKindSSR, ManifestKindEmail, ManifestKindLibrary)
	}
	if manifest.Kind != kind {
		return nil, fmt.Errorf("pbssr: build manifest %q has kind %q (expected %q)", manifestPath, manifest.Kind, kind)
	}
	if err := validateBuildManifest(&manifest, manifestPath); err != nil {
		return nil, err
	}
	return &manifest, nil
}

func validateBuildManifest(manifest *BuildManifest, manifestPath string) error {
	for _, path := range []string{manifest.Entry, manifest.Template} {
		if path != "" && (!validManifestPath(path) || path == ".") {
			return fmt.Errorf("pbssr: invalid build manifest %q path %q", manifestPath, path)
		}
	}
	if manifest.ClientDir != "" && (manifest.ClientDir == "." || !validManifestPath(manifest.ClientDir)) {
		return fmt.Errorf("pbssr: invalid build manifest %q path %q", manifestPath, manifest.ClientDir)
	}
	if manifest.Generation != nil {
		if err := validateGeneration(manifest, manifestPath); err != nil {
			return err
		}
	}
	var missing []string
	if manifest.Entry == "" {
		missing = append(missing, "entry")
	}
	if manifest.EffectiveKind() == ManifestKindSSR && manifest.EffectiveTemplate() == "" {
		missing = append(missing, "template")
	}
	if manifest.Global == "" {
		missing = append(missing, "global")
	}
	if len(missing) > 0 {
		return fmt.Errorf("pbssr: incomplete build manifest %q: missing %s", manifestPath, strings.Join(missing, ", "))
	}
	for _, req := range manifest.Requires {
		if !ValidCapabilityID(req) {
			return fmt.Errorf("pbssr: invalid build manifest %q capability ID %q", manifestPath, req)
		}
	}
	if manifest.ClientDir != "" {
		first, _, _ := strings.Cut(manifest.ClientDir, "/")
		if strings.EqualFold(first, "server") {
			return fmt.Errorf("pbssr: build manifest %q clientDir %q overlaps private server directory", manifestPath, manifest.ClientDir)
		}
		privatePaths := []string{
			manifest.Entry,
			manifest.Entry + ".map",
			manifestPath,
			SSRManifestPath,
			EmailManifestPath,
			LibraryManifestPath,
		}
		if manifest.Generation != nil {
			privatePaths = append(privatePaths,
				manifest.Generation.Dir,
				manifest.Generation.Entry,
				manifest.Generation.Entry+".map",
				manifest.Generation.Map,
				manifest.Generation.Template,
			)
		}
		for _, privatePath := range privatePaths {
			if privatePath == "" {
				continue
			}
			if privatePath == manifest.ClientDir || strings.HasPrefix(privatePath, manifest.ClientDir+"/") {
				return fmt.Errorf("pbssr: build manifest %q private path %q overlaps clientDir %q", manifestPath, privatePath, manifest.ClientDir)
			}
		}
	}
	return nil
}

func validateGeneration(manifest *BuildManifest, manifestPath string) error {
	g := manifest.Generation
	if g.ID == "" || len(g.ID) > 128 {
		return fmt.Errorf("pbssr: build manifest %q generation id must be a non-empty string up to 128 bytes", manifestPath)
	}
	for _, r := range g.ID {
		if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '_' || r == '-') {
			return fmt.Errorf("pbssr: build manifest %q has invalid generation id %q", manifestPath, g.ID)
		}
	}
	if g.ID == "." || g.ID == ".." {
		return fmt.Errorf("pbssr: build manifest %q has invalid generation id %q", manifestPath, g.ID)
	}
	if !validManifestPath(g.Dir) || g.Dir == "." {
		return fmt.Errorf("pbssr: build manifest %q has invalid generation directory %q", manifestPath, g.Dir)
	}
	firstSegment, _, _ := strings.Cut(g.Dir, "/")
	if !strings.EqualFold(firstSegment, "server") {
		if manifest.ClientDir != "" && (g.Dir == manifest.ClientDir || strings.HasPrefix(g.Dir, manifest.ClientDir+"/")) {
			return fmt.Errorf("pbssr: build manifest %q generation directory %q overlaps clientDir %q", manifestPath, g.Dir, manifest.ClientDir)
		}
		return fmt.Errorf("pbssr: build manifest %q generation directory %q must live under the private server/ directory", manifestPath, g.Dir)
	}
	paths := []struct {
		name     string
		value    string
		required bool
	}{
		{"entry", g.Entry, true},
		{"template", g.Template, manifest.EffectiveKind() == ManifestKindSSR},
		{"map", g.Map, false},
	}
	for _, p := range paths {
		if !p.required && p.value == "" {
			continue
		}
		if !validManifestPath(p.value) || p.value == "." {
			return fmt.Errorf("pbssr: build manifest %q has invalid generation %s path %q", manifestPath, p.name, p.value)
		}
		if !strings.HasPrefix(p.value, g.Dir+"/") {
			return fmt.Errorf("pbssr: build manifest %q generation %s path %q must be inside generation directory %q", manifestPath, p.name, p.value, g.Dir)
		}
	}
	return nil
}

// ValidCapabilityID reports whether id is a syntactically valid namespaced
// capability identifier (lowercase ASCII dot-separated segments, such as
// "web.fetch" or "web.streams.readable").
func ValidCapabilityID(id string) bool {
	if len(id) == 0 || len(id) > 128 {
		return false
	}
	parts := strings.Split(id, ".")
	if len(parts) < 2 {
		return false
	}
	for _, part := range parts {
		if len(part) == 0 {
			return false
		}
		for i := 0; i < len(part); i++ {
			c := part[i]
			isLower := c >= 'a' && c <= 'z'
			isDigit := c >= '0' && c <= '9'
			if i == 0 && !isLower {
				return false
			}
			if !isLower && !isDigit && c != '_' && c != '-' {
				return false
			}
		}
	}
	return true
}

// Manifest paths use portable slash-separated filesystem names on every host.
func validManifestPath(name string) bool {
	return fs.ValidPath(name) && !strings.ContainsAny(name, "\\\x00")
}
