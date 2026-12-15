package pbssr

import (
	"context"
	"errors"

	"github.com/dop251/goja"
	"github.com/nedpals/playground/pbssr/internal/entry"

	"github.com/nedpals/playground/pbssr/fetch"
	"github.com/nedpals/playground/pbssr/runtime"
)

// Renderer lazily loads an SSR bundle and pools initialized Goja VMs for
// requests that explicitly permit reuse.
type Renderer struct {
	cfg rendererConfig
	rt  *runtime.Runtime
}

// New creates a new SSR Renderer without loading its bundle.
func New(cfg Config) *Renderer {
	return newRenderer(cfg.normalize(cfg.runtimeConfig()))
}

func newRenderer(effective rendererConfig) *Renderer {
	rt := effective.Runtime
	rt.Modules = append([]runtime.Module{fetch.New(effective.Fetch)}, rt.Modules...)
	return &Renderer{cfg: effective, rt: runtime.NewWithEntryCheck(rt, checkHTTPEntry)}
}

var errMissingFetch = errors.New("pbssr: entry \"fetch\" is not a function (expected `export default (req, ctx) => Response` or `export default { fetch(req, ctx) {} }`)")

func checkHTTPEntry(obj *goja.Object, _ string) error {
	if _, _, err := entry.Resolve(obj, "", "fetch"); err != nil {
		return errMissingFetch
	}
	return nil
}

// Runtime returns the underlying pooled Goja runtime.
func (r *Renderer) Runtime() *runtime.Runtime {
	return r.rt
}

// Validate initializes a fresh VM and checks for a callable HTTP entry
// without rendering a request or warming the pool.
func (r *Renderer) Validate(ctx context.Context) error {
	return r.rt.Validate(ctx)
}

// Warmup compiles/loads the bundle and pre-initializes up to min(n, poolSize) VMs into the idle pool.
// If n <= 0, it defaults to poolSize.
func (r *Renderer) Warmup(ctx context.Context, n int) error {
	return r.rt.Warmup(ctx, n)
}

// Close marks the renderer as closed and drains any idle pooled VMs.
// Subsequent Fetch, ServeFetch, and Warmup calls return ErrClosed.
func (r *Renderer) Close() error {
	return r.rt.Close()
}

// Stats returns a snapshot of the renderer's runtime counters and idle pool count.
func (r *Renderer) Stats() Stats {
	return r.rt.Stats()
}

// Observer returns the configured renderer-level decision observer, if any.
func (r *Renderer) Observer() DecisionObserver {
	if r == nil {
		return nil
	}
	return r.cfg.Observer
}

func (r *Renderer) emit(ev DecisionEvent) {
	if r == nil {
		return
	}
	runtime.EmitDecision(r.cfg.Observer, ev)
}
