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

// New creates a new SSR Renderer without loading its bundle. Invalid
// configuration is retained and reported by ValidateConfig, Validate, Warmup,
// and every render entry point instead of panicking or silently falling back.
func New(cfg Config) *Renderer {
	effective := cfg.normalize(cfg.runtimeConfig())
	effective.cfgErr = cfg.ValidateConfig()
	return newRenderer(effective)
}

// ValidateConfig reports configuration validation errors captured at
// construction. It is also checked by Validate, Warmup, and render entry
// points.
func (r *Renderer) ValidateConfig() error {
	if r == nil {
		return nil
	}
	return r.cfg.cfgErr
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

// Runtime returns the underlying pooled Goja runtime. The reference is
// borrowed from this Renderer: ownership is not transferred, and closing or
// shutting down the Renderer also closes the returned Runtime.
func (r *Renderer) Runtime() *runtime.Runtime {
	return r.rt
}

// Validate validates configuration, initializes a fresh VM, and checks for a
// callable HTTP entry without rendering a request or retaining idle VMs. The
// compiled program is cached per build revision; use Warmup only when a
// workload explicitly opts into pooled VMs.
func (r *Renderer) Validate(ctx context.Context) error {
	if err := r.ValidateConfig(); err != nil {
		return err
	}
	return r.rt.Validate(ctx)
}

// Warmup compiles/loads the bundle and pre-initializes up to min(n, poolSize)
// VMs into the idle pool for workloads that explicitly opt into reused VMs.
// If n <= 0, it defaults to poolSize. Fresh-only render policies do not consume
// warmed VMs. A concurrent reload supersedes this warmup.
func (r *Renderer) Warmup(ctx context.Context, n int) error {
	if err := r.ValidateConfig(); err != nil {
		return err
	}
	return r.rt.Warmup(ctx, n)
}

// Close marks the renderer as closed and starts draining any idle pooled VMs
// without waiting for active work. Subsequent Fetch, ServeFetch, Validate, and
// Warmup calls return ErrClosed. Close is idempotent and safe under
// concurrent/repeated shutdown.
func (r *Renderer) Close() error {
	return r.rt.Close()
}

// Shutdown calls Close and waits for active renders, validations, warmups,
// DispatchAsync workers, and idle disposal to finish, respecting ctx's
// deadline. On expiry it requests cancellation of active operations and
// returns ctx.Err(); call Shutdown again with a fresh context to wait for
// completion. Shutdown is idempotent and safe under concurrent/repeated calls.
func (r *Renderer) Shutdown(ctx context.Context) error {
	return r.rt.Shutdown(ctx)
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

func (r *Renderer) emit(ctx context.Context, ev DecisionEvent) {
	if r == nil {
		return
	}
	runtime.EmitDecision(ctx, r.cfg.Observer, ev)
}
