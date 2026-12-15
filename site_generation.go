package pbssr

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"path/filepath"
	"sync"

	"github.com/nedpals/playground/pbssr/runtime"
)

// Site disk development with generation manifests needs at most one cached
// renderer per revision plus any older renderer still serving an in-flight
// request. Explicit states:
//
//   - current idle: key == currentKey, refs == 0, retained in entries.
//   - pinned/active: refs > 0, retained in entries (old keys stay until release).
//   - retired: a new current key replaced an idle old entry, or Close ran; the
//     entry is deleted and its renderer closed outside the cache lock.
type siteDevGeneration struct {
	key      string
	renderer *Renderer
	refs     int
}

type siteGenerationCache struct {
	mu         sync.Mutex
	entries    map[string]*siteDevGeneration
	currentKey string
	closed     bool
}

func (c *siteGenerationCache) acquire(key string, create func() (*Renderer, error)) (*siteDevGeneration, error) {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil, ErrClosed
	}
	if existing := c.entries[key]; existing != nil {
		existing.refs++
		c.mu.Unlock()
		return existing, nil
	}
	renderer, err := create()
	if err != nil {
		c.mu.Unlock()
		return nil, err
	}
	if c.entries == nil {
		c.entries = make(map[string]*siteDevGeneration)
	}
	gen := &siteDevGeneration{key: key, renderer: renderer, refs: 1}
	c.entries[key] = gen
	c.currentKey = key
	var retired []*Renderer
	for otherKey, other := range c.entries {
		if otherKey != key && other.refs == 0 {
			delete(c.entries, otherKey)
			retired = append(retired, other.renderer)
		}
	}
	c.mu.Unlock()
	for _, old := range retired {
		_ = old.Close()
	}
	return gen, nil
}

func (c *siteGenerationCache) release(gen *siteDevGeneration) {
	if gen == nil {
		return
	}
	c.mu.Lock()
	if gen.refs > 0 {
		gen.refs--
	}
	retire := gen.refs == 0 && (c.closed || gen.key != c.currentKey)
	if retire && c.entries[gen.key] == gen {
		delete(c.entries, gen.key)
	}
	c.mu.Unlock()
	if retire {
		_ = gen.renderer.Close()
	}
}

func (c *siteGenerationCache) close() []*Renderer {
	c.mu.Lock()
	c.closed = true
	renderers := make([]*Renderer, 0, len(c.entries))
	for _, gen := range c.entries {
		renderers = append(renderers, gen.renderer)
	}
	c.entries = nil
	c.currentKey = ""
	c.mu.Unlock()
	return renderers
}

type siteGenerationPin struct {
	generation *siteDevGeneration
	manifest   *BuildManifest
}

type siteGenerationPinKey struct{}

func (s *Site) acquireDevGeneration(manifest *BuildManifest) (*siteDevGeneration, error) {
	if manifest == nil || manifest.Generation == nil {
		return nil, errors.New("pbssr: missing build generation")
	}
	key := manifest.GenerationID() + "|" + manifest.Generation.Dir
	absEntry := filepath.Join(s.cfg.PublicDir, filepath.FromSlash(manifest.EffectiveEntry()))
	return s.devGens.acquire(key, func() (*Renderer, error) {
		// The base renderer config is already normalized: Bundle is the only
		// source field to replace for this immutable generation.
		effective := s.renderer.cfg
		effective.Runtime.Bundle = runtime.BundleFile(absEntry)
		renderer := newRenderer(effective)
		if len(manifest.Requires) > 0 {
			if err := renderer.ValidateCapabilities(manifest.Requires); err != nil {
				_ = renderer.Close()
				return nil, err
			}
		}
		return renderer, nil
	})
}

func (s *Site) pinGenerationRequest(req *http.Request) (*http.Request, func(), error) {
	if req == nil || !s.cfg.Dev || s.cfg.PublicFS != nil || s.files == nil {
		return req, func() {}, nil
	}
	if _, ok := req.Context().Value(siteGenerationPinKey{}).(*siteGenerationPin); ok {
		return req, func() {}, nil
	}
	manifest, err := s.loadDevManifest()
	if err != nil {
		return req, func() {}, err
	}
	if manifest == nil || manifest.Generation == nil {
		return req, func() {}, nil
	}
	if err := requireSSRManifest(manifest); err != nil {
		return req, func() {}, err
	}
	gen, err := s.acquireDevGeneration(manifest)
	if err != nil {
		return req, func() {}, err
	}
	pin := &siteGenerationPin{generation: gen, manifest: manifest}
	ctx := context.WithValue(req.Context(), siteGenerationPinKey{}, pin)
	return req.WithContext(ctx), func() { s.devGens.release(gen) }, nil
}

func (s *Site) rendererForRequest(req *http.Request) *Renderer {
	if req != nil {
		if pin, ok := req.Context().Value(siteGenerationPinKey{}).(*siteGenerationPin); ok && pin != nil && pin.generation != nil {
			return pin.generation.renderer
		}
	}
	return s.renderer
}

func (s *Site) loadDevManifest() (*BuildManifest, error) {
	manifest, err := LoadBuildManifest(s.files)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return manifest, err
}

func requireSSRManifest(manifest *BuildManifest) error {
	if manifest.EffectiveKind() != ManifestKindSSR {
		return fmt.Errorf("pbssr: build manifest %q has kind %q (expected %q)", BuildManifestPath, manifest.EffectiveKind(), ManifestKindSSR)
	}
	return nil
}
