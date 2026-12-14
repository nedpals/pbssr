package pbssr

import (
	"context"
	"path/filepath"
	goruntime "runtime"
	"time"

	"github.com/nedpals/playground/pbssr/fetch"
	"github.com/nedpals/playground/pbssr/runtime"
)

const (
	defaultRenderTimeout         = 3 * time.Second
	defaultMaxRendersPerVM       = 500
	defaultMaxIdleTime           = 5 * time.Minute
	defaultMaxFetchCount         = 32
	defaultMaxFetchResponseBytes = 8 << 20 // 8 MiB
)

// Renderer compiles an SSR bundle once and pools initialized Goja VMs across requests.
// It automatically reloads the bundle if the file's modification time or size changes.
type Renderer struct {
	cfg Config
	rt  *runtime.Runtime
}

// New creates a new SSR Renderer with the provided configuration.
func New(cfg Config) *Renderer {
	if cfg.BundlePath == "" && cfg.BuildDir != "" {
		cfg.BundlePath = filepath.Join(cfg.BuildDir, "server", "entry-server.cjs")
	}
	if cfg.GlobalName == "" {
		cfg.GlobalName = "__PB_SSR__"
	}
	if cfg.RenderTimeout == 0 {
		cfg.RenderTimeout = defaultRenderTimeout
	}
	if cfg.MaxConcurrent == 0 {
		cfg.MaxConcurrent = max(2, min(8, goruntime.GOMAXPROCS(0)))
	}
	if cfg.PoolSize == 0 {
		if cfg.MaxConcurrent > 0 {
			cfg.PoolSize = cfg.MaxConcurrent
		} else {
			cfg.PoolSize = max(2, goruntime.GOMAXPROCS(0))
		}
	}
	if cfg.MaxRendersPerVM == 0 {
		cfg.MaxRendersPerVM = defaultMaxRendersPerVM
	}
	if cfg.MaxIdleTime == 0 {
		cfg.MaxIdleTime = defaultMaxIdleTime
	}
	if cfg.MaxFetchCount == 0 {
		cfg.MaxFetchCount = defaultMaxFetchCount
	}
	if cfg.MaxFetchResponseBytes == 0 {
		cfg.MaxFetchResponseBytes = defaultMaxFetchResponseBytes
	}
	if cfg.MaxRequestBodyBytes == 0 {
		cfg.MaxRequestBodyBytes = defaultMaxRequestBodyBytes
	}
	if cfg.MaxResponseBodyBytes == 0 {
		cfg.MaxResponseBodyBytes = defaultMaxResponseBodyBytes
	}
	if cfg.MaxRequestHeaderBytes == 0 {
		cfg.MaxRequestHeaderBytes = defaultMaxHeaderBytes
	}
	if cfg.MaxResponseHeaderBytes == 0 {
		cfg.MaxResponseHeaderBytes = defaultMaxHeaderBytes
	}

	fetchMod := fetch.New(fetch.Config{
		Handler:               cfg.Handler,
		AllowFetch:            cfg.AllowFetch,
		AllowJSCredentials:    cfg.AllowJSCredentials,
		Transport:             cfg.Transport,
		DisableOutboundFetch:  cfg.DisableOutboundFetch,
		AllowOutboundFetch:    cfg.AllowOutboundFetch,
		MaxFetchCount:         cfg.MaxFetchCount,
		MaxConcurrentFetches:  cfg.MaxConcurrentFetches,
		MaxTotalFetchBytes:    cfg.MaxTotalFetchBytes,
		MaxFetchResponseBytes: cfg.MaxFetchResponseBytes,
		MaxRequestBodyBytes:   cfg.MaxRequestBodyBytes,
	})

	modules := make([]runtime.Module, 0, 1+len(cfg.Modules))
	modules = append(modules, fetchMod)
	modules = append(modules, cfg.Modules...)

	rt := runtime.New(runtime.Config{
		BuildDir:             cfg.BuildDir,
		BundlePath:           cfg.BundlePath,
		BundleFS:             cfg.BundleFS,
		BundleBytes:          cfg.BundleBytes,
		BundleName:           cfg.BundleName,
		FixedBundle:          cfg.FixedBundle,
		GlobalName:           cfg.GlobalName,
		RenderTimeout:        cfg.RenderTimeout,
		MaxConcurrent:        cfg.MaxConcurrent,
		AcquireTimeout:       cfg.AcquireTimeout,
		PoolSize:             cfg.PoolSize,
		MaxRendersPerVM:      cfg.MaxRendersPerVM,
		MaxIdleTime:          cfg.MaxIdleTime,
		MaxPendingAsync:      cfg.MaxPendingAsync,
		MaxAsyncWorkers:      cfg.MaxAsyncWorkers,
		MaxPendingTimers:     cfg.MaxPendingTimers,
		MaxTimerTicks:        cfg.MaxTimerTicks,
		ExposeWindow:         cfg.ExposeWindow,
		DisableGlobalCleanup: cfg.DisableGlobalCleanup,
		Modules:              modules,
		OnInitVM:             cfg.OnInitVM,
		Logger:               cfg.Logger,
	})

	cfg.BundleBytes = nil // runtime.New owns the checked snapshot.
	return &Renderer{
		cfg: cfg,
		rt:  rt,
	}
}

// Runtime returns the underlying pooled Goja runtime.
func (r *Renderer) Runtime() *runtime.Runtime {
	return r.rt
}

// Validate initializes a fresh VM and checks for a callable HTTP entry
// without rendering a request or warming the pool.
func (r *Renderer) Validate(ctx context.Context) error {
	return r.rt.ValidateEntry(ctx, []string{"", "fetch"})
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
