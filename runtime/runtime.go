package runtime

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/dop251/goja"
)

const (
	defaultRenderTimeout   = 3 * time.Second
	defaultMaxRendersPerVM = 500
	defaultMaxIdleTime     = 5 * time.Minute
)

// ErrBundleNotFound is returned when the configured SSR bundle file does not exist on disk or in BundleFS.
var ErrBundleNotFound = errors.New("pbssr: SSR bundle not found")

// ErrBusy indicates that all configured render slots are in use.
var ErrBusy = errors.New("pbssr: render capacity exhausted")

// ErrClosed is returned when Run, Call, or Warmup is called on a closed Runtime.
var ErrClosed = errors.New("pbssr: renderer is closed")

// Module extends a pooled VM with additional Web APIs or host bindings.
// Modules run after core Web APIs, before OnInitVM, before bundle execution,
// and before snapshotGlobals() so module-installed globals survive cleanGlobals().
type Module interface {
	InitVM(vm *VM) error
}

// ModuleFunc adapts a function to the Module interface.
type ModuleFunc func(vm *VM) error

// InitVM calls f(vm).
func (f ModuleFunc) InitVM(vm *VM) error { return f(vm) }

// Config configures a reusable Goja Runtime pool.
type Config struct {
	// BuildDir defaults BundlePath to BuildDir/server/entry-server.cjs.
	BuildDir string
	// BundlePath is the path to the compiled SSR bundle (e.g. dist/server/entry-server.cjs).
	// When BundleFS is set, BundlePath is read from BundleFS instead of the OS filesystem.
	BundlePath string
	// BundleFS optionally provides an fs.FS (such as embed.FS) from which BundlePath is read.
	BundleFS fs.FS
	// BundleBytes optionally supplies an in-memory SSR bundle directly, bypassing disk/FS reads.
	BundleBytes []byte
	// BundleName is the virtual filename used in stack traces when BundleBytes is set.
	// Defaults to "entry-server.cjs".
	BundleName string
	// FixedBundle keeps the first successfully compiled bundle for the life of the runtime.
	FixedBundle bool
	// GlobalName is the global object name exposed by the bundle. Defaults to "__PB_SSR__".
	GlobalName string
	// RenderTimeout adds a deadline to each run. Zero defaults to 3s; negative disables the extra timeout.
	RenderTimeout time.Duration
	// MaxConcurrent limits concurrent runs. Zero defaults to max(2, min(8, GOMAXPROCS)); negative is unlimited.
	MaxConcurrent int
	// AcquireTimeout optionally waits up to this duration for a slot before returning ErrBusy.
	// Zero rejects immediately when all slots are busy.
	AcquireTimeout time.Duration
	// PoolSize sets the maximum number of idle initialized VMs retained across runs.
	// Zero defaults to MaxConcurrent (or max(2, GOMAXPROCS) if MaxConcurrent < 0).
	PoolSize int
	// MaxRendersPerVM recycles a pooled VM after serving this many runs to bound JS heap growth.
	// Zero defaults to 500; negative disables run-count recycling.
	MaxRendersPerVM int
	// MaxIdleTime discards idle pooled VMs that have sat unused longer than this duration.
	// Zero defaults to 5m; negative disables idle eviction.
	MaxIdleTime time.Duration
	// MaxTimerTicks limits zero-delay timer ticks drained while awaiting a promise.
	// Zero defaults to 4096.
	MaxTimerTicks int
	// ExposeWindow aliases globalThis.window to globalThis for legacy browser-assumed bundles.
	// False by default so universal frameworks detect SSR via `typeof window === 'undefined'`.
	ExposeWindow bool
	// DisableGlobalCleanup skips deleting own properties added to globalThis during a run
	// when returning a VM to the pool. False by default so stray global writes do not leak.
	DisableGlobalCleanup bool
	// Modules are bolt-on extensions initialized on every new VM after core Web APIs
	// and before OnInitVM, bundle execution, and snapshotGlobals().
	Modules []Module
	// OnInitVM is called after core Web APIs and Modules are installed and before the bundle executes.
	OnInitVM func(*goja.Runtime) error
	// Logger receives console output from the JS runtime if non-nil.
	Logger func(level string, args ...any)
}

// Stats reports runtime counters and pool state for a Runtime.
type Stats struct {
	ActiveRenders int64
	IdleVMs       int
	TotalRenders  int64
	VMCreations   int64
	VMRecycles    int64
	VMEvictions   int64
	BundleReloads int64
}

// RunOptions configures a single Runtime.Run invocation.
type RunOptions struct {
	FreshVM bool
	Timeout time.Duration
}

// CallOptions configures a single Runtime.CallWithOptions invocation.
type CallOptions struct {
	FreshVM bool
	Timeout time.Duration
}

type bundleState struct {
	modTime time.Time
	size    int64
	program *goja.Program
	idle    chan *VM
}

// Runtime compiles a JS bundle once and pools initialized Goja VMs across runs.
// It automatically reloads the bundle if the file's modification time or size changes.
type Runtime struct {
	cfg   Config
	slots chan struct{}

	closed        atomic.Bool
	activeRenders atomic.Int64
	totalRenders  atomic.Int64
	vmCreations   atomic.Int64
	vmRecycles    atomic.Int64
	vmEvictions   atomic.Int64
	bundleReloads atomic.Int64

	mu    sync.RWMutex
	state *bundleState
}

// New creates a new Runtime with the provided configuration.
func New(cfg Config) *Runtime {
	if len(cfg.BundleBytes) > 0 {
		cfg.BundleBytes = bytes.Clone(cfg.BundleBytes)
	}
	if cfg.BundlePath == "" && cfg.BuildDir != "" {
		cfg.BundlePath = filepath.Join(cfg.BuildDir, "server", "entry-server.cjs")
	}
	if cfg.BundleName == "" {
		cfg.BundleName = "entry-server.cjs"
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
	if len(cfg.Modules) > 0 {
		cfg.Modules = append([]Module(nil), cfg.Modules...)
	}
	r := &Runtime{cfg: cfg}
	if cfg.MaxConcurrent > 0 {
		r.slots = make(chan struct{}, cfg.MaxConcurrent)
	}
	return r
}

func (r *Runtime) poolSize() int {
	if r.cfg.PoolSize > 0 {
		return r.cfg.PoolSize
	}
	if r.cfg.MaxConcurrent > 0 {
		return r.cfg.MaxConcurrent
	}
	return max(2, goruntime.GOMAXPROCS(0))
}

func (r *Runtime) fsBundlePath() string {
	return strings.TrimPrefix(filepath.ToSlash(r.cfg.BundlePath), "/")
}

func (s *bundleState) matches(info fs.FileInfo) bool {
	return s != nil && s.modTime.Equal(info.ModTime()) && s.size == info.Size()
}

func (r *Runtime) statBundle() (fs.FileInfo, error) {
	if r.cfg.BundleFS != nil {
		info, err := fs.Stat(r.cfg.BundleFS, r.fsBundlePath())
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil, fmt.Errorf("%w: %w", ErrBundleNotFound, err)
			}
			return nil, fmt.Errorf("pbssr: stat bundle: %w", err)
		}
		return info, nil
	}
	info, err := os.Stat(r.cfg.BundlePath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("%w: %w", ErrBundleNotFound, err)
		}
		return nil, fmt.Errorf("pbssr: stat bundle: %w", err)
	}
	return info, nil
}

func (r *Runtime) readBundle() ([]byte, string, error) {
	if r.cfg.BundleFS != nil {
		p := r.fsBundlePath()
		src, err := fs.ReadFile(r.cfg.BundleFS, p)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil, "", fmt.Errorf("%w: %w", ErrBundleNotFound, err)
			}
			return nil, "", fmt.Errorf("pbssr: read bundle: %w", err)
		}
		return src, p, nil
	}
	src, err := os.ReadFile(r.cfg.BundlePath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, "", fmt.Errorf("%w: %w", ErrBundleNotFound, err)
		}
		return nil, "", fmt.Errorf("pbssr: read bundle: %w", err)
	}
	return src, r.cfg.BundlePath, nil
}

func (r *Runtime) loadState() (*bundleState, error) {
	if len(r.cfg.BundleBytes) > 0 {
		r.mu.RLock()
		st := r.state
		r.mu.RUnlock()
		if st != nil {
			return st, nil
		}

		r.mu.Lock()
		defer r.mu.Unlock()
		if r.state != nil {
			return r.state, nil
		}
		prog, err := goja.Compile(r.cfg.BundleName, string(r.cfg.BundleBytes), false)
		if err != nil {
			return nil, fmt.Errorf("pbssr: compile bundle (pbssr requires ES2020 or earlier syntax): %w", err)
		}
		st = &bundleState{
			program: prog,
			idle:    make(chan *VM, r.poolSize()),
		}
		r.state = st
		r.bundleReloads.Add(1)
		return st, nil
	}

	if r.cfg.FixedBundle {
		r.mu.RLock()
		st := r.state
		r.mu.RUnlock()
		if st != nil {
			return st, nil
		}
	}
	info, err := r.statBundle()
	if err != nil {
		return nil, err
	}

	r.mu.RLock()
	st := r.state
	r.mu.RUnlock()
	if st.matches(info) {
		return st, nil
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if r.cfg.FixedBundle && r.state != nil {
		return r.state, nil
	}
	info, err = r.statBundle()
	if err != nil {
		return nil, err
	}
	if r.state.matches(info) {
		return r.state, nil
	}

	src, name, err := r.readBundle()
	if err != nil {
		return nil, err
	}
	prog, err := goja.Compile(name, string(src), false)
	if err != nil {
		return nil, fmt.Errorf("pbssr: compile bundle (pbssr requires ES2020 or earlier syntax): %w", err)
	}
	st = &bundleState{
		modTime: info.ModTime(),
		size:    info.Size(),
		program: prog,
		idle:    make(chan *VM, r.poolSize()),
	}
	old := r.state
	r.state = st
	r.bundleReloads.Add(1)
	if old != nil {
		drainIdlePool(old.idle)
	}
	return st, nil
}

var browserOnlyGlobals = []string{"window", "document", "HTMLElement", "Element", "MutationObserver"}

func wrapBundleExecError(err error) error {
	msg := err.Error()
	if strings.Contains(msg, "ReferenceError:") {
		for _, g := range browserOnlyGlobals {
			if strings.Contains(msg, g+" is not defined") {
				return fmt.Errorf("pbssr: execute bundle (%s is browser-only; configure clientOnlyPackages/clientStubs in pbssr/vite or guard with typeof window !== 'undefined'): %w", g, err)
			}
		}
	}
	return fmt.Errorf("pbssr: execute bundle: %w", err)
}

func drainIdlePool(ch chan *VM) {
	if ch == nil {
		return
	}
	for {
		select {
		case <-ch:
		default:
			return
		}
	}
}

// Warmup compiles/loads the bundle and pre-initializes up to min(n, poolSize) VMs into the idle pool.
// If n <= 0, it defaults to poolSize.
func (r *Runtime) Warmup(ctx context.Context, n int) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if r.closed.Load() {
		return ErrClosed
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	st, err := r.loadState()
	if err != nil {
		return err
	}
	if n <= 0 {
		n = r.poolSize()
	}
	target := min(n, cap(st.idle))
	for created := 0; created < target && len(st.idle) < target; created++ {
		if r.closed.Load() {
			return ErrClosed
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		gojaVM := goja.New()
		interrupted := make(chan struct{})
		stopInterrupt := context.AfterFunc(ctx, func() {
			gojaVM.Interrupt(ctx.Err())
			close(interrupted)
		})
		v, err := r.newVM(gojaVM, st.program)
		if !stopInterrupt() {
			<-interrupted
		}
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		if err != nil {
			return err
		}
		if r.closed.Load() {
			return ErrClosed
		}
		v.lastUsed = time.Now()
		select {
		case st.idle <- v:
		default:
			return nil
		}
	}
	return nil
}

// Close marks the runtime as closed and drains any idle pooled VMs.
// Subsequent Run, Call, and Warmup calls return ErrClosed.
func (r *Runtime) Close() error {
	r.closed.Store(true)
	r.mu.RLock()
	st := r.state
	r.mu.RUnlock()
	if st != nil {
		drainIdlePool(st.idle)
	}
	return nil
}

// Stats returns a snapshot of the runtime's counters and idle pool count.
func (r *Runtime) Stats() Stats {
	r.mu.RLock()
	st := r.state
	r.mu.RUnlock()
	idle := 0
	if st != nil {
		idle = len(st.idle)
	}
	return Stats{
		ActiveRenders: r.activeRenders.Load(),
		IdleVMs:       idle,
		TotalRenders:  r.totalRenders.Load(),
		VMCreations:   r.vmCreations.Load(),
		VMRecycles:    r.vmRecycles.Load(),
		VMEvictions:   r.vmEvictions.Load(),
		BundleReloads: r.bundleReloads.Load(),
	}
}

func (r *Runtime) newVM(gojaVM *goja.Runtime, prog *goja.Program) (*VM, error) {
	v := newVMState(gojaVM, r.cfg)
	if err := installWebAPIs(gojaVM, v); err != nil {
		return nil, fmt.Errorf("pbssr: install web APIs: %w", err)
	}
	for _, mod := range r.cfg.Modules {
		if mod == nil {
			continue
		}
		if err := mod.InitVM(v); err != nil {
			return nil, fmt.Errorf("pbssr: init module: %w", err)
		}
	}
	if r.cfg.OnInitVM != nil {
		if err := r.cfg.OnInitVM(gojaVM); err != nil {
			return nil, fmt.Errorf("pbssr: init vm hook: %w", err)
		}
	}
	if _, err := gojaVM.RunProgram(prog); err != nil {
		return nil, wrapBundleExecError(err)
	}
	v.snapshotGlobals()

	globalObj := gojaVM.Get(r.cfg.GlobalName)
	if globalObj == nil || goja.IsUndefined(globalObj) || goja.IsNull(globalObj) {
		return nil, fmt.Errorf("pbssr: global %q not found after executing bundle (verify the bundle was built as an IIFE exposing %q, e.g. via the pbssr/vite plugin)", r.cfg.GlobalName, r.cfg.GlobalName)
	}
	v.entry = globalObj.ToObject(gojaVM)
	r.vmCreations.Add(1)
	return v, nil
}

// Run acquires a pooled VM (or creates a fresh one if opts.FreshVM is true),
// sets up the run context and interrupt handling, and invokes fn(ctx, vm).
func (r *Runtime) Run(ctx context.Context, opts RunOptions, fn func(context.Context, *VM) error) (retErr error) {
	if r.closed.Load() {
		return ErrClosed
	}
	if ctx == nil {
		ctx = context.Background()
	}
	timeout := r.cfg.RenderTimeout
	if opts.Timeout > 0 {
		timeout = opts.Timeout
	} else if opts.Timeout < 0 {
		timeout = -1
	}
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if r.slots != nil {
		if r.cfg.AcquireTimeout <= 0 {
			select {
			case r.slots <- struct{}{}:
				defer func() { <-r.slots }()
			default:
				return ErrBusy
			}
		} else {
			select {
			case r.slots <- struct{}{}:
				defer func() { <-r.slots }()
			default:
				timer := time.NewTimer(r.cfg.AcquireTimeout)
				defer timer.Stop()
				select {
				case r.slots <- struct{}{}:
					defer func() { <-r.slots }()
				case <-ctx.Done():
					return ctx.Err()
				case <-timer.C:
					return ErrBusy
				}
			}
		}
	}
	if r.closed.Load() {
		return ErrClosed
	}
	r.activeRenders.Add(1)
	defer r.activeRenders.Add(-1)
	r.totalRenders.Add(1)

	st, err := r.loadState()
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	var v *VM
	var gojaVM *goja.Runtime
	if !opts.FreshVM {
		for {
			select {
			case candidate := <-st.idle:
				if r.cfg.MaxIdleTime > 0 && !candidate.lastUsed.IsZero() && time.Since(candidate.lastUsed) > r.cfg.MaxIdleTime {
					r.vmEvictions.Add(1)
					continue
				}
				v = candidate
				gojaVM = v.vm
			default:
			}
			break
		}
	}
	if gojaVM == nil {
		gojaVM = goja.New()
	}

	interrupted := make(chan struct{})
	stopInterrupt := context.AfterFunc(ctx, func() {
		gojaVM.Interrupt(ctx.Err())
		close(interrupted)
	})
	defer func() {
		if !stopInterrupt() {
			<-interrupted
		}
		if rec := recover(); rec != nil {
			retErr = fmt.Errorf("pbssr: panic during render: %v", rec)
		}
		if v != nil {
			v.cancelPendingAsync()
		}
		if err := ctx.Err(); err != nil {
			retErr = err
		}
		if retErr == nil && v != nil && !opts.FreshVM {
			v.renders++
			if r.cfg.MaxRendersPerVM > 0 && v.renders >= r.cfg.MaxRendersPerVM {
				r.vmRecycles.Add(1)
			} else if !r.closed.Load() {
				v.reset()
				v.lastUsed = time.Now()
				select {
				case st.idle <- v:
				default:
				}
			}
		}
	}()

	if v == nil {
		v, err = r.newVM(gojaVM, st.program)
		if err != nil {
			return err
		}
	}

	v.beginRun(ctx)
	return fn(ctx, v)
}

// Call invokes a JS function on the bundle's entry object, passing JSON-encoded
// args, awaiting any returned Promise/thenable, and returning the JSON-encoded
// result (nil if undefined, "null" if null).
func (r *Runtime) Call(ctx context.Context, method string, args ...any) (json.RawMessage, error) {
	return r.CallWithOptions(ctx, CallOptions{}, method, args...)
}

// CallWithOptions invokes a JS function on the bundle's entry object with custom CallOptions.
func (r *Runtime) CallWithOptions(ctx context.Context, opts CallOptions, method string, args ...any) (json.RawMessage, error) {
	var out json.RawMessage
	err := r.Run(ctx, RunOptions{
		FreshVM: opts.FreshVM,
		Timeout: opts.Timeout,
	}, func(_ context.Context, v *VM) error {
		gojaVM := v.Goja()
		jsArgs := make([]goja.Value, len(args))
		for i, arg := range args {
			jsVal, err := ParseJSON(gojaVM, arg)
			if err != nil {
				return fmt.Errorf("pbssr: encode argument %d: %w", i, err)
			}
			jsArgs[i] = jsVal
		}

		fn, thisObj, err := resolveEntryCallable(v.Entry(), method)
		if err != nil {
			return err
		}
		val, err := fn(thisObj, jsArgs...)
		if err != nil {
			if method == "" {
				return fmt.Errorf("pbssr: entry failed: %w", err)
			}
			return fmt.Errorf("pbssr: entry %q failed: %w", method, err)
		}
		val, err = v.Await(val)
		if err != nil {
			return err
		}
		encoded, err := StringifyJSON(gojaVM, val)
		if err != nil {
			return err
		}
		out = encoded
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func resolveEntryCallable(entry *goja.Object, method string) (goja.Callable, goja.Value, error) {
	if entry == nil {
		return nil, nil, errors.New("pbssr: entry object is nil")
	}
	if method == "" {
		if def := entry.Get("default"); def != nil && !goja.IsUndefined(def) && !goja.IsNull(def) {
			if fn, ok := goja.AssertFunction(def); ok {
				return fn, entry, nil
			}
		}
		if fn, ok := goja.AssertFunction(entry); ok {
			return fn, goja.Undefined(), nil
		}
		return nil, nil, errors.New("pbssr: entry is not a function")
	}

	if def := entry.Get("default"); def != nil && !goja.IsUndefined(def) && !goja.IsNull(def) {
		if defObj, ok := def.(*goja.Object); ok {
			if fn, ok := goja.AssertFunction(defObj.Get(method)); ok {
				return fn, defObj, nil
			}
		}
	}
	if fn, ok := goja.AssertFunction(entry.Get(method)); ok {
		return fn, entry, nil
	}
	return nil, nil, fmt.Errorf("pbssr: entry %q is not a function", method)
}

// Call invokes a JS function on the bundle's entry object and JSON-unmarshals the result into Out.
func Call[Out any](r *Runtime, ctx context.Context, method string, args ...any) (Out, error) {
	return CallWithOptions[Out](r, ctx, CallOptions{}, method, args...)
}

// CallWithOptions invokes a JS function on the bundle's entry object with custom CallOptions
// and JSON-unmarshals the result into Out.
func CallWithOptions[Out any](r *Runtime, ctx context.Context, opts CallOptions, method string, args ...any) (Out, error) {
	var zero Out
	raw, err := r.CallWithOptions(ctx, opts, method, args...)
	if err != nil {
		return zero, err
	}
	if len(raw) == 0 {
		return zero, nil
	}
	var out Out
	if err := json.Unmarshal(raw, &out); err != nil {
		return zero, fmt.Errorf("pbssr: decode %q result: %w", method, err)
	}
	return out, nil
}
