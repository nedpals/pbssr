// Package pbssrtest provides thin, optional testing.TB helpers over real
// pbssr.Renderer, pbssr.Site, and pbssr.ResponseCache execution using standard
// net/http and net/http/httptest types.
//
// Helpers construct real Goja-backed renderers and sites with production
// security defaults intact, validate them up front, and register deterministic
// tb.Cleanup shutdown so active renders, cache goroutines, idle VMs, and static
// roots drain before the test or subtest returns.
//
// # No Test Framework or HTTP Abstraction
//
// Tests execute requests through standard httptest.NewRequest,
// httptest.NewRecorder, http.Handler, and *http.Response. Inspection helpers
// operate directly on ordinary status codes, http.Header values, and HTML
// strings. When plain testing and net/http/httptest are sufficient on their
// own, prefer them directly—pbssrtest is strictly optional and never imported
// by production packages.
//
// # Build Prerequisites
//
// Consumer SSR tests run against prebuilt bundles (embedded via embed.FS,
// loaded from a built directory via PublicDir/os.DirFS, or constructed
// in-memory with fstest.MapFS/SiteFS) with zero Node, browser, or listening
// HTTP server at Go test execution time. Build frontend bundles (for example
// `pnpm run build`) before running Go tests against real Vite outputs. Keep
// browser tests for client hydration, service workers, and UI interactions.
package pbssrtest

import (
	"context"
	"errors"
	"maps"
	"testing"
	"testing/fstest"
	"time"

	"github.com/nedpals/playground/pbssr"
	"github.com/nedpals/playground/pbssr/runtime"
	"github.com/nedpals/playground/pbssr/runtime/runtimetest"
)

const (
	// DefaultTimeout bounds contexts created by Context and validation/warmup helpers.
	DefaultTimeout = runtimetest.DefaultTimeout

	// DefaultShutdownTimeout bounds deterministic runtime drain during tb.Cleanup.
	DefaultShutdownTimeout = runtimetest.DefaultShutdownTimeout

	// DefaultBootstrapID is the default id attribute emitted by pbssr/server's
	// createBootstrapScript and renderDocument helpers.
	DefaultBootstrapID = "__PB_SSR_DATA__"
)

// Observer records public pbssr.DecisionEvent notifications safely across
// concurrent goroutines. It aliases runtimetest.Observer so tests share one
// event-inspection type across runtime and SSR layers.
type Observer = runtimetest.Observer

// NewObserver creates an empty thread-safe Observer.
func NewObserver() *Observer {
	return runtimetest.NewObserver()
}

// Context returns a bounded context derived from tb.Context() with
// DefaultTimeout and registers cancellation in tb.Cleanup.
func Context(tb testing.TB) context.Context {
	tb.Helper()
	return runtimetest.Context(tb)
}

// ContextWithTimeout returns a context derived from tb.Context() bounded by
// timeout (when timeout > 0) and registers cancellation in tb.Cleanup.
func ContextWithTimeout(tb testing.TB, timeout time.Duration) context.Context {
	tb.Helper()
	return runtimetest.ContextWithTimeout(tb, timeout)
}

// MapFS constructs an in-memory fstest.MapFS from relative slash-separated
// file paths and UTF-8 contents.
func MapFS(files map[string]string) fstest.MapFS {
	return runtimetest.MapFS(files)
}

const defaultSiteManifestJSON = `{
  "version": 2,
  "kind": "ssr",
  "clientDir": "client",
  "entry": "server/ssr/entry-server.cjs",
  "global": "__PB_SSR__",
  "template": "client/index.html"
}
`

// SiteFS constructs an in-memory split-layout fstest.MapFS matching pbssr/vite's
// production layout (client/index.html, server/ssr/entry-server.cjs, and v2
// server/ssr/pbssr-manifest.json). Optional extra maps overlay additional files
// (such as client/assets/app.css, server/ssr/entry-server.cjs.map, or a custom
// server/ssr/pbssr-manifest.json) without touching disk or running Node.
func SiteFS(indexHTML, entryServerJS string, extra ...map[string]string) fstest.MapFS {
	files := map[string]string{
		"client/index.html":              indexHTML,
		"server/ssr/entry-server.cjs":    entryServerJS,
		"server/ssr/pbssr-manifest.json": defaultSiteManifestJSON,
	}
	for _, overlay := range extra {
		maps.Copy(files, overlay)
	}
	return MapFS(files)
}

// NewRenderer constructs a real *pbssr.Renderer preserving cfg's production
// security defaults, registers deterministic shutdown cleanup on tb.Cleanup,
// and validates the configured bundle entry in a fresh VM.
func NewRenderer(tb testing.TB, cfg pbssr.Config) *pbssr.Renderer {
	tb.Helper()
	r := newRendererUnvalidated(tb, cfg)
	ValidateRenderer(tb, r)
	return r
}

func newRendererUnvalidated(tb testing.TB, cfg pbssr.Config) *pbssr.Renderer {
	tb.Helper()
	r := pbssr.New(cfg)
	tb.Cleanup(func() {
		shutdownRenderer(r)
	})
	return r
}

// NewSite constructs a real *pbssr.Site preserving cfg's production security
// defaults, registers deterministic cleanup on tb.Cleanup, and validates the
// site assets and SSR entry unless cfg.AllowMissingBuild is true.
func NewSite(tb testing.TB, cfg pbssr.SiteConfig) *pbssr.Site {
	tb.Helper()
	site, err := pbssr.NewSite(cfg)
	if err != nil {
		tb.Fatalf("pbssr.NewSite: %v", err)
	}
	tb.Cleanup(func() {
		shutdownSite(site)
	})
	if !cfg.AllowMissingBuild {
		ValidateSite(tb, site)
	}
	return site
}

// NewCache constructs a real *pbssr.ResponseCache wrapping renderer and
// registers deterministic Close cleanup on tb.Cleanup.
func NewCache(tb testing.TB, renderer *pbssr.Renderer, cfg pbssr.CacheConfig) *pbssr.ResponseCache {
	tb.Helper()
	cache := pbssr.NewResponseCache(renderer, cfg)
	tb.Cleanup(func() {
		_ = cache.Close()
	})
	return cache
}

// ValidateRenderer runs r.Validate under a bounded test context and fails tb on error.
func ValidateRenderer(tb testing.TB, r *pbssr.Renderer) {
	tb.Helper()
	if r == nil {
		tb.Fatal("pbssrtest.ValidateRenderer: nil renderer")
	}
	if err := r.Validate(Context(tb)); err != nil {
		tb.Fatalf("pbssr.Renderer.Validate: %v", err)
	}
}

// ValidateSite runs s.Validate under a bounded test context and fails tb on error.
func ValidateSite(tb testing.TB, s *pbssr.Site) {
	tb.Helper()
	if s == nil {
		tb.Fatal("pbssrtest.ValidateSite: nil site")
	}
	if err := s.Validate(Context(tb)); err != nil {
		tb.Fatalf("pbssr.Site.Validate: %v", err)
	}
}

// WarmupRenderer runs r.Warmup(ctx, n) under a bounded test context and fails tb on error.
func WarmupRenderer(tb testing.TB, r *pbssr.Renderer, n int) {
	tb.Helper()
	if r == nil {
		tb.Fatal("pbssrtest.WarmupRenderer: nil renderer")
	}
	if err := r.Warmup(Context(tb), n); err != nil {
		tb.Fatalf("pbssr.Renderer.Warmup(%d): %v", n, err)
	}
}

// WithRendererObserver returns a copy of cfg wired to a new Observer across
// renderer, runtime, and fetch domains while preserving any existing observers.
func WithRendererObserver(cfg pbssr.Config) (pbssr.Config, *Observer) {
	obs := NewObserver()
	cfg.Observer = pbssr.CombineObservers(cfg.Observer, obs.Observe)
	if cfg.Runtime.Observer != nil {
		cfg.Runtime.Observer = pbssr.CombineObservers(cfg.Runtime.Observer, obs.Observe)
	}
	if cfg.Fetch.Observer != nil {
		cfg.Fetch.Observer = pbssr.CombineObservers(cfg.Fetch.Observer, obs.Observe)
	}
	return cfg, obs
}

// WithSiteObserver returns a copy of cfg wired to a new Observer across site,
// renderer, runtime, fetch, and cache domains while preserving any existing
// observers without mutating caller-owned pointers.
func WithSiteObserver(cfg pbssr.SiteConfig) (pbssr.SiteConfig, *Observer) {
	obs := NewObserver()
	cfg.Observer = pbssr.CombineObservers(cfg.Observer, obs.Observe)
	if cfg.Renderer.Observer != nil {
		cfg.Renderer.Observer = pbssr.CombineObservers(cfg.Renderer.Observer, obs.Observe)
	}
	if cfg.Renderer.Runtime.Observer != nil {
		cfg.Renderer.Runtime.Observer = pbssr.CombineObservers(cfg.Renderer.Runtime.Observer, obs.Observe)
	}
	if cfg.Renderer.Fetch.Observer != nil {
		cfg.Renderer.Fetch.Observer = pbssr.CombineObservers(cfg.Renderer.Fetch.Observer, obs.Observe)
	}
	if cfg.Cache != nil && cfg.Cache.Observer != nil {
		cacheCopy := *cfg.Cache
		cacheCopy.Observer = pbssr.CombineObservers(cacheCopy.Observer, obs.Observe)
		cfg.Cache = &cacheCopy
	}
	return cfg, obs
}

// StatsDelta computes the difference of monotonic counters between before and
// after while preserving instantaneous gauges (ActiveRenders, IdleVMs) from
// after.
func StatsDelta(before, after pbssr.Stats) pbssr.Stats {
	return runtimetest.StatsDelta(before, after)
}

func shutdownRenderer(r *pbssr.Renderer) {
	if r == nil {
		return
	}
	shutdownRuntime(r.Runtime())
}

func shutdownSite(s *pbssr.Site) {
	if s == nil {
		return
	}
	_ = s.Close()
	if r := s.Renderer(); r != nil {
		shutdownRuntime(r.Runtime())
	}
}

func shutdownRuntime(rt *runtime.Runtime) {
	if rt == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), DefaultShutdownTimeout)
	defer cancel()
	if errors.Is(rt.Shutdown(ctx), context.DeadlineExceeded) {
		drainCtx, drainCancel := context.WithTimeout(context.Background(), time.Second)
		defer drainCancel()
		_ = rt.Shutdown(drainCtx)
	}
}
