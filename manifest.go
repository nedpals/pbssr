package pbssr

import (
	"cmp"
	"encoding/json"
	"fmt"
	"io/fs"
	"strings"
)

const BuildManifestPath = "server/pbssr-manifest.json"

// ManifestKind identifies the build target described by server/pbssr-manifest.json.
type ManifestKind string

const (
	ManifestKindSSR     ManifestKind = "ssr"
	ManifestKindEmail   ManifestKind = "email"
	ManifestKindLibrary ManifestKind = "library"
)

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
// Version 1 manifests use globalName with an implicit "ssr" kind. Version 2
// evolves the same file with optional kind, global (reconciled with globalName),
// and explicit runtime capability requirements (requires).
//
// Generation is optional and additive. Entry, Template, and ClientDir remain the
// stable compatibility locations; Generation carries the immutable revision paths
// that generation-aware readers pin and read.
type BuildManifest struct {
	Version    int              `json:"version"`
	Kind       ManifestKind     `json:"kind,omitempty"`
	Entry      string           `json:"entry"`
	GlobalName string           `json:"globalName,omitempty"`
	Global     string           `json:"global,omitempty"`
	Template   string           `json:"template,omitempty"`
	ClientDir  string           `json:"clientDir,omitempty"`
	Requires   []string         `json:"requires,omitempty"`
	Generation *BuildGeneration `json:"generation,omitempty"`
}

// EffectiveKind returns the manifest target kind, defaulting omitted kinds to "ssr".
func (m BuildManifest) EffectiveKind() ManifestKind {
	if m.Kind == "" {
		return ManifestKindSSR
	}
	return m.Kind
}

// EffectiveGlobal returns the configured JavaScript global name across v1
// (globalName) and v2 (global) fields.
func (m BuildManifest) EffectiveGlobal() string {
	return cmp.Or(m.GlobalName, m.Global)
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

// GenerationID returns the immutable generation identifier, or "" for legacy manifests.
func (m BuildManifest) GenerationID() string {
	if m.Generation == nil {
		return ""
	}
	return m.Generation.ID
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
	if manifest.Version != 1 && manifest.Version != 2 {
		return nil, fmt.Errorf("pbssr: unsupported build manifest %q version %d (expected 1 or 2)", BuildManifestPath, manifest.Version)
	}
	switch manifest.Kind {
	case "", ManifestKindSSR, ManifestKindEmail, ManifestKindLibrary:
	default:
		return nil, fmt.Errorf("pbssr: invalid build manifest %q kind %q (expected %q, %q, or %q)", BuildManifestPath, manifest.Kind, ManifestKindSSR, ManifestKindEmail, ManifestKindLibrary)
	}
	if manifest.GlobalName != "" && manifest.Global != "" && manifest.GlobalName != manifest.Global {
		return nil, fmt.Errorf("pbssr: build manifest %q has conflicting globalName %q and global %q", BuildManifestPath, manifest.GlobalName, manifest.Global)
	}
	if manifest.GlobalName == "" && manifest.Global != "" {
		manifest.GlobalName = manifest.Global
	}
	for _, path := range []string{manifest.Entry, manifest.Template} {
		if path != "" && (!validManifestPath(path) || path == ".") {
			return nil, fmt.Errorf("pbssr: invalid build manifest %q path %q", BuildManifestPath, path)
		}
	}
	if manifest.ClientDir != "" && manifest.ClientDir != "." && !validManifestPath(manifest.ClientDir) {
		return nil, fmt.Errorf("pbssr: invalid build manifest %q path %q", BuildManifestPath, manifest.ClientDir)
	}
	if manifest.Generation != nil {
		if err := validateGeneration(&manifest); err != nil {
			return nil, err
		}
	}
	var missing []string
	if manifest.Entry == "" {
		missing = append(missing, "entry")
	}
	if manifest.EffectiveKind() == ManifestKindSSR && manifest.EffectiveTemplate() == "" {
		missing = append(missing, "template")
	}
	if manifest.GlobalName == "" {
		missing = append(missing, "globalName")
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("pbssr: incomplete build manifest %q: missing %s", BuildManifestPath, strings.Join(missing, ", "))
	}
	for _, req := range manifest.Requires {
		if !ValidCapabilityID(req) {
			return nil, fmt.Errorf("pbssr: invalid build manifest %q capability ID %q", BuildManifestPath, req)
		}
	}
	if manifest.ClientDir != "" && manifest.ClientDir != "." {
		first, _, _ := strings.Cut(manifest.ClientDir, "/")
		if strings.EqualFold(first, "server") {
			return nil, fmt.Errorf("pbssr: build manifest %q clientDir %q overlaps private server directory", BuildManifestPath, manifest.ClientDir)
		}
		privatePaths := []string{manifest.Entry, manifest.Entry + ".map", BuildManifestPath}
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
				return nil, fmt.Errorf("pbssr: build manifest %q private path %q overlaps clientDir %q", BuildManifestPath, privatePath, manifest.ClientDir)
			}
		}
	}
	return &manifest, nil
}

func validateGeneration(manifest *BuildManifest) error {
	g := manifest.Generation
	if g.ID == "" || len(g.ID) > 128 {
		return fmt.Errorf("pbssr: build manifest %q generation id must be a non-empty string up to 128 bytes", BuildManifestPath)
	}
	for _, r := range g.ID {
		if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '_' || r == '-') {
			return fmt.Errorf("pbssr: build manifest %q has invalid generation id %q", BuildManifestPath, g.ID)
		}
	}
	if g.ID == "." || g.ID == ".." {
		return fmt.Errorf("pbssr: build manifest %q has invalid generation id %q", BuildManifestPath, g.ID)
	}
	if !validManifestPath(g.Dir) || g.Dir == "." {
		return fmt.Errorf("pbssr: build manifest %q has invalid generation directory %q", BuildManifestPath, g.Dir)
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
			return fmt.Errorf("pbssr: build manifest %q has invalid generation %s path %q", BuildManifestPath, p.name, p.value)
		}
		if !strings.HasPrefix(p.value, g.Dir+"/") {
			return fmt.Errorf("pbssr: build manifest %q generation %s path %q must be inside generation directory %q", BuildManifestPath, p.name, p.value, g.Dir)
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
