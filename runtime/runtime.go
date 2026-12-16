package runtime

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	goruntime "runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/dop251/goja"
	"github.com/nedpals/playground/pbssr/internal/entry"
	"github.com/nedpals/playground/pbssr/internal/httpcontract"
)

const (
	defaultRenderTimeout   = 3 * time.Second
	defaultMaxRendersPerVM = 500
	defaultMaxIdleTime     = 5 * time.Minute
)

// Resource limit sentinel opt-outs. Zero always selects the documented safe
// default for a limit; positive values set an explicit bound. A negative value
// is a validation error unless it is one of these documented sentinels for a
// field that explicitly supports the corresponding opt-out:
//
//   - NoTimeout disables the optional time bound for Config.RenderTimeout
//     and Config.MaxIdleTime.
//   - Unlimited disables the count/byte limit for fields documented as
//     supporting it (MaxConcurrent, MaxRendersPerVM, Fetch budgets, and HTTP
//     byte limits).
//   - FailFast makes Config.AcquireTimeout fail immediately with ErrBusy,
//     including SiteConfig where a zero AcquireTimeout means the Site's 2s
//     default.
//
// Negative bounds on strictly bounded fields (PoolSize, MaxPendingAsync,
// MaxAsyncWorkers, MaxPendingTimers, MaxTimerTicks) are always invalid.
const (
	NoTimeout time.Duration = -1
	Unlimited               = -1
	FailFast  time.Duration = -1
)

// ErrInvalidConfig wraps every configuration validation error so callers can
// test failures with errors.Is(err, runtime.ErrInvalidConfig).
var ErrInvalidConfig = errors.New("pbssr: invalid configuration")

// ErrBundleNotFound is returned when the configured bundle file does not exist.
var ErrBundleNotFound = httpcontract.ErrBundleNotFound

// ErrBusy indicates that all configured render slots are in use.
var ErrBusy = httpcontract.ErrBusy

// ErrClosed is returned when Run, Call, Validate, or Warmup is called on a closed Runtime.
var ErrClosed = httpcontract.ErrClosed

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
	// Bundle selects the JavaScript source.
	Bundle Bundle
	// GlobalName is the global object name exposed by the bundle. Defaults to "__PB_SSR__".
	GlobalName string
	// RenderTimeout adds a deadline to each run and Validate call. Zero defaults
	// to 3s. Set NoTimeout (-1) to disable the extra timeout; other negative
	// values fail validation.
	RenderTimeout time.Duration
	// MaxConcurrent limits concurrent runs. Zero defaults to
	// max(2, min(8, GOMAXPROCS)). Set Unlimited (-1) for no concurrency cap;
	// other negative values fail validation.
	MaxConcurrent int
	// AcquireTimeout optionally waits up to this duration for a slot before
	// returning ErrBusy. Zero rejects immediately when all slots are busy.
	// Set FailFast (-1) for explicit immediate failure (required in SiteConfig
	// where zero means the Site default 2s); other negative values fail
	// validation.
	AcquireTimeout time.Duration
	// PoolSize sets the maximum number of idle initialized VMs retained across
	// runs. Zero defaults to MaxConcurrent (or max(2, GOMAXPROCS) when
	// MaxConcurrent is Unlimited). Negative values fail validation.
	PoolSize int
	// MaxRendersPerVM recycles a pooled VM after serving this many runs to bound
	// JS heap growth. Zero defaults to 500. Set Unlimited (-1) to disable
	// run-count recycling; other negative values fail validation.
	MaxRendersPerVM int
	// MaxIdleTime discards idle pooled VMs that have sat unused longer than this
	// duration. Zero defaults to 5m. Set NoTimeout (-1) to disable idle
	// eviction; other negative values fail validation.
	MaxIdleTime time.Duration
	// MaxPendingAsync bounds unsettled tasks per run. Zero defaults to 32.
	// Negative values fail validation.
	MaxPendingAsync int
	// MaxAsyncWorkers bounds workers across this runtime, including canceled
	// work until it exits. Zero defaults to 256. Negative values fail
	// validation.
	MaxAsyncWorkers int
	// MaxPendingTimers bounds active execution-scoped timers (zero-delay, delayed,
	// and intervals). Zero defaults to 4096. Negative values fail validation.
	MaxPendingTimers int
	// MaxTimerTicks limits cumulative timer callbacks per execution (zero-delay,
	// delayed, and interval). Zero defaults to 4096. Negative values fail
	// validation. Exhaustion returns ErrTimerTickLimit.
	MaxTimerTicks int
	// ExposeWindow aliases globalThis.window to globalThis for browser-assumed bundles.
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
	// Observer receives structured lifecycle decision events outside internal locks.
	Observer DecisionObserver
}

// Stats reports runtime counters and pool state for a Runtime.
type Stats struct {
	ActiveRenders int64 // Run/Call invocations admitted and not yet returned (including load/acquisition).
	IdleVMs       int   // Reusable VMs currently available in the pool.
	TotalRenders  int64 // Run/Call executions admitted by the runtime.
	VMCreations   int64 // VMs initialized since this Runtime was created.
	VMRecycles    int64 // Pooled VMs retired after their configured render count.
	VMEvictions   int64 // Idle VMs retired by idle-time eviction.
	BundleReloads int64 // Bundle revisions published, including the initial publication.
}

// RunOptions configures a single Runtime.Run invocation.
type RunOptions struct {
	// AllowPooledVM permits reuse for a workload audited for shared JS state.
	// The zero value uses a fresh VM.
	AllowPooledVM bool
	// Timeout overrides Config.RenderTimeout for this run. A positive value sets
	// the deadline; NoTimeout disables it; zero uses the runtime default.
	Timeout time.Duration
}

// CallOptions configures a single Call, Invoke, or CallBytes invocation.
type CallOptions struct {
	// AllowPooledVM permits reuse for a workload audited for shared JS state.
	// The zero value uses a fresh VM.
	AllowPooledVM bool
	// Timeout overrides Config.RenderTimeout for this call. A positive value sets
	// the deadline; NoTimeout disables it; zero uses the runtime default.
	Timeout time.Duration
}

type bundleState struct {
	digest     [sha256.Size]byte
	program    *goja.Program
	idle       chan *VM
	validators int          // in-flight candidate owners, protected by loadMu
	revision   atomic.Int64 // publication number once published
}

// Runtime compiles a JS bundle lazily and pools initialized Goja VMs across runs.
type Runtime struct {
	cfg        Config
	cfgErr     error // validated at construction; every work entry point returns it
	checkEntry func(*goja.Object, string) error
	checks     chan struct{}
	slots      chan struct{}
	workers    chan struct{}
	clock      timerClock

	closing      chan struct{}
	drained      chan struct{}
	drainErr     error // published by closing drained
	activity     sync.WaitGroup
	abort        context.Context
	cancelActive context.CancelFunc

	activeRenders atomic.Int64
	totalRenders  atomic.Int64
	vmCreations   atomic.Int64
	vmRecycles    atomic.Int64
	vmEvictions   atomic.Int64
	bundleReloads int64 // protected by mu

	// loadMu serializes slow loads. mu protects publication, admission and
	// idle transfers. Never invoke lifecycle hooks under either lock.
	loadMu  sync.Mutex
	pending *bundleState // protected by loadMu
	mu      sync.Mutex
	state   *bundleState
}

// ValidateConfig checks resource limit values and sentinel usage. Zero selects
// the documented default, positive values set explicit bounds, and negative
// values are rejected unless the field explicitly documents a sentinel opt-out
// (NoTimeout, Unlimited, or FailFast). Every returned error wraps
// ErrInvalidConfig.
func (cfg Config) ValidateConfig() error {
	checkDuration := func(name string, value, sentinel time.Duration, allowSentinel bool) error {
		if value >= 0 {
			return nil
		}
		if allowSentinel && value == sentinel {
			return nil
		}
		if allowSentinel {
			return fmt.Errorf("%w: %s must be zero, positive, or %v (got %v)", ErrInvalidConfig, name, sentinel, value)
		}
		return fmt.Errorf("%w: %s must not be negative (got %v)", ErrInvalidConfig, name, value)
	}
	checkInt := func(name string, value int, allowUnlimited bool) error {
		if value >= 0 {
			return nil
		}
		if allowUnlimited && value == Unlimited {
			return nil
		}
		if allowUnlimited {
			return fmt.Errorf("%w: %s must be zero, positive, or runtime.Unlimited (%d) (got %d)", ErrInvalidConfig, name, Unlimited, value)
		}
		return fmt.Errorf("%w: %s must not be negative (got %d)", ErrInvalidConfig, name, value)
	}
	if err := checkDuration("RenderTimeout", cfg.RenderTimeout, NoTimeout, true); err != nil {
		return err
	}
	if err := checkInt("MaxConcurrent", cfg.MaxConcurrent, true); err != nil {
		return err
	}
	if err := checkDuration("AcquireTimeout", cfg.AcquireTimeout, FailFast, true); err != nil {
		return err
	}
	if err := checkInt("PoolSize", cfg.PoolSize, false); err != nil {
		return err
	}
	if err := checkInt("MaxRendersPerVM", cfg.MaxRendersPerVM, true); err != nil {
		return err
	}
	if err := checkDuration("MaxIdleTime", cfg.MaxIdleTime, NoTimeout, true); err != nil {
		return err
	}
	for _, check := range []struct {
		name  string
		value int
	}{
		{"MaxPendingAsync", cfg.MaxPendingAsync},
		{"MaxAsyncWorkers", cfg.MaxAsyncWorkers},
		{"MaxPendingTimers", cfg.MaxPendingTimers},
		{"MaxTimerTicks", cfg.MaxTimerTicks},
	} {
		if err := checkInt(check.name, check.value, false); err != nil {
			return err
		}
	}
	_, err := ModuleCapabilities(cfg.Modules)
	return err
}

// Normalized returns a copy with runtime defaults applied without doing I/O.
// Only zero values receive defaults; explicit bounds and documented sentinel
// values are preserved, and negative values on bounded fields remain visible
// so ValidateConfig can reject them instead of silently replacing them.
func (cfg Config) Normalized() Config {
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
	if cfg.MaxPendingAsync == 0 {
		cfg.MaxPendingAsync = 32
	}
	if cfg.MaxAsyncWorkers == 0 {
		cfg.MaxAsyncWorkers = 256
	}
	if cfg.MaxPendingTimers == 0 {
		cfg.MaxPendingTimers = defaultMaxPendingTimers
	}
	if cfg.MaxRendersPerVM == 0 {
		cfg.MaxRendersPerVM = defaultMaxRendersPerVM
	}
	if cfg.MaxIdleTime == 0 {
		cfg.MaxIdleTime = defaultMaxIdleTime
	}
	if cfg.MaxTimerTicks == 0 {
		cfg.MaxTimerTicks = defaultMaxTimerTicks
	}
	return cfg
}

// New creates a Runtime without reading or compiling its bundle.
func New(cfg Config) *Runtime {
	return NewWithEntryCheck(cfg, nil)
}

// NewWithEntryCheck creates a lazy runtime for an adapter with a mandatory
// entry contract. Before publication and on explicit validation, check runs
// on the initializing VM outside pool locks. The method is the requested
// Call or Invoke name, or "" for other operations. Do not retain the object.
func NewWithEntryCheck(cfg Config, check func(*goja.Object, string) error) *Runtime {
	cfgErr := cfg.ValidateConfig()
	cfg = cfg.Normalized()
	if len(cfg.Modules) > 0 {
		cfg.Modules = append([]Module(nil), cfg.Modules...)
	}
	// Invalid configs are retained and returned by every entry point. Use safe
	// capacities for internal channels so construction never panics.
	workersCap := cfg.MaxAsyncWorkers
	if cfgErr != nil || workersCap <= 0 {
		workersCap = 256
	}
	abort, cancel := context.WithCancel(context.Background())
	r := &Runtime{
		cfg: cfg, cfgErr: cfgErr, checkEntry: check, closing: make(chan struct{}), drained: make(chan struct{}),
		abort: abort, cancelActive: cancel,
		workers: make(chan struct{}, workersCap),
		checks:  make(chan struct{}, 1),
		clock:   realTimerClock{},
	}
	if cfgErr == nil && cfg.MaxConcurrent > 0 {
		r.slots = make(chan struct{}, cfg.MaxConcurrent)
	}
	return r
}

func (r *Runtime) closed() bool {
	select {
	case <-r.closing:
		return true
	default:
		return false
	}
}

func (r *Runtime) current() *bundleState {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.state
}

// Multiple callers can initialize the same candidate concurrently. Only a
// successful owner can publish it, and only while it is still the latest
// observed source. No VM or hook runs under loadMu.
type bundleLoad struct {
	state     *bundleState
	candidate bool
	// Per-owner checks must never be shared through the pending state.
	required [][]string
	method   string
	explicit bool
}

var errSuperseded = errors.New("pbssr: bundle revision superseded during initialization")

func (r *Runtime) emit(ctx context.Context, ev DecisionEvent) {
	EmitDecision(ctx, r.cfg.Observer, ev)
}

// Observer returns the configured decision observer, if any.
func (r *Runtime) Observer() DecisionObserver {
	return r.cfg.Observer
}

func (r *Runtime) loadStateObserved(ctx context.Context) (bundleLoad, error) {
	load, rejectReason, err := r.loadState()
	if err != nil && rejectReason != "" {
		r.emit(ctx, DecisionEvent{
			Event:   EventLifecycle,
			Outcome: "revision_rejected",
			Reason:  rejectReason,
		})
	}
	return load, err
}

func bundleLoadRejectReason(err error) string {
	switch {
	case errors.Is(err, ErrBundleNotFound):
		return "bundle_not_found"
	case errors.Is(err, ErrBundleTooLarge):
		return "bundle_too_large"
	default:
		return "load_error"
	}
}

func (r *Runtime) loadState() (bundleLoad, string, error) {
	if !r.cfg.Bundle.devReload {
		if st := r.current(); st != nil {
			return bundleLoad{state: st}, "", nil
		}
	}
	r.loadMu.Lock()
	defer r.loadMu.Unlock()
	if r.closed() {
		return bundleLoad{}, "", ErrClosed
	}
	old := r.current()
	b := r.cfg.Bundle
	if old != nil && !b.devReload {
		return bundleLoad{state: old}, "", nil
	}

	// Even a failed read or a return to the published source supersedes
	// validation of a different, earlier snapshot.
	pending := r.pending
	r.pending = nil
	st := &bundleState{}
	src, err := b.read()
	if err != nil {
		return bundleLoad{}, bundleLoadRejectReason(err), err
	}
	st.digest = sha256.Sum256(src)
	if b.devReload && old != nil && old.digest == st.digest {
		return bundleLoad{state: old}, "", nil
	}
	if pending != nil && pending.digest == st.digest {
		st = pending
	} else {
		st.program, err = b.compile(src)
		if err != nil {
			return bundleLoad{}, "compile_error", fmt.Errorf("pbssr: compile bundle (pbssr requires ES2020 or earlier syntax): %w", err)
		}
		st.idle = make(chan *VM, r.cfg.PoolSize)
	}
	if r.closed() {
		return bundleLoad{}, "", ErrClosed
	}
	r.pending = st
	st.validators++
	return bundleLoad{state: st, candidate: true}, "", nil
}

// Drop the last reference to an unsuccessful candidate so a later attempt
// starts from the source again, even for immutable bundles.
func (r *Runtime) finishValidation(st *bundleState) {
	r.loadMu.Lock()
	defer r.loadMu.Unlock()
	st.validators--
	if st.validators == 0 && r.pending == st {
		r.pending = nil
	}
}

func (r *Runtime) publish(ctx context.Context, st *bundleState) (*bundleState, int64, error) {
	r.loadMu.Lock()
	defer r.loadMu.Unlock()
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, 0, err
	}
	if r.closed() {
		return nil, 0, ErrClosed
	}
	if r.state == st {
		return nil, 0, nil
	}
	if r.pending != st {
		return nil, 0, errSuperseded
	}
	old := r.state
	r.state = st
	r.pending = nil
	r.bundleReloads++
	rev := r.bundleReloads
	st.revision.Store(rev)
	return old, rev, nil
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

// drain owns the detached pool. No borrower or return can reach it now.
func (r *Runtime) drain(ctx context.Context, st *bundleState, reason string) (err error) {
	rev := st.revision.Load()
	for len(st.idle) > 0 {
		v := <-st.idle
		if e := v.dispose(); e != nil {
			err = errors.Join(err, e)
		}
		if v.created {
			r.emit(ctx, DecisionEvent{
				Event:    EventLifecycle,
				Outcome:  "vm_retired",
				Reason:   reason,
				Revision: rev,
			})
		}
	}
	return err
}

// Recheck the state after every eviction. A disposer can itself trigger
// reload or close. A checkout transfers exclusive ownership to the caller.
func (r *Runtime) checkout(ctx context.Context, fresh bool) (*bundleState, *VM, error) {
	for {
		r.mu.Lock()
		st := r.state
		if st == nil {
			r.mu.Unlock()
			return nil, nil, ErrClosed
		}
		if fresh || len(st.idle) == 0 {
			r.mu.Unlock()
			return st, nil, nil
		}
		v := <-st.idle
		r.mu.Unlock()
		if r.cfg.MaxIdleTime <= 0 || time.Since(v.lastUsed) <= r.cfg.MaxIdleTime {
			return st, v, nil
		}
		r.vmEvictions.Add(1)
		disposeErr := v.dispose()
		if v.created {
			r.emit(ctx, DecisionEvent{
				Event:    EventLifecycle,
				Outcome:  "vm_retired",
				Reason:   "idle_expired",
				Revision: st.revision.Load(),
			})
		}
		if disposeErr != nil {
			return nil, nil, disposeErr
		}
	}
}

func (r *Runtime) put(st *bundleState, v *VM) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.state != st || len(st.idle) == cap(st.idle) {
		return false
	}
	v.lastUsed = time.Now()
	st.idle <- v
	return true
}

// Admission and Close share the same lock. After Close, only an existing
// owner can add work (a DispatchAsync worker) before releasing its count.
func (r *Runtime) admit() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed() {
		return false
	}
	r.activity.Add(1)
	return true
}

// ValidateConfig reports configuration validation errors captured at
// construction. The same error is returned by Validate, Warmup, Run, Call,
// and CheckedRevision.
func (r *Runtime) ValidateConfig() error {
	return r.cfgErr
}

// Validate initializes and disposes a fresh VM, publishing the bundle if
// needed. It checks the configured global and any mandatory entry contract
// configured with NewWithEntryCheck without invoking exports, running run
// hooks or retaining idle VMs; the compiled program stays cached per revision
// so later fresh or pooled runs amortize compilation. RenderTimeout applies as
// it does for Run. Use Warmup only for workloads that explicitly opt into
// pooled VMs.
func (r *Runtime) Validate(ctx context.Context) error {
	return r.ValidateEntry(ctx)
}

// ValidateEntry performs Validate and checks each group of callable alternatives
// before publishing a candidate. Names follow Call resolution. For example,
// []string{"", "fetch"} accepts a function or a fetch method. Separate groups
// require separate methods. Additional checks apply only to this validation.
func (r *Runtime) ValidateEntry(ctx context.Context, required ...[]string) error {
	_, err := r.validate(ctx, true, required)
	return err
}

// CheckedRevision checks the configured source and validates a cold or changed
// bundle before returning its publication number. Unchanged sources need no VM.
// As with Revision, another run can supersede the result immediately.
func (r *Runtime) CheckedRevision(ctx context.Context) (int64, error) {
	if r.cfgErr != nil {
		return 0, r.cfgErr
	}
	if !r.cfg.Bundle.devReload {
		if rev := r.Revision(); rev != 0 {
			return rev, nil
		}
	}
	return r.validate(ctx, false, nil)
}

func (r *Runtime) validate(ctx context.Context, alwaysInit bool, required [][]string) (int64, error) {
	if r.cfgErr != nil {
		return 0, r.cfgErr
	}
	if !r.admit() {
		return 0, ErrClosed
	}
	defer r.activity.Done()
	if ctx == nil {
		ctx = context.Background()
	}
	if r.cfg.RenderTimeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, r.cfg.RenderTimeout)
		defer cancel()
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if !alwaysInit {
		// Bound concurrent cold starts and reload checks from cache callers.
		// Runs and explicit validation can still publish concurrently.
		select {
		case r.checks <- struct{}{}:
			defer func() { <-r.checks }()
		case <-ctx.Done():
			return 0, ctx.Err()
		case <-r.closing:
			return 0, ErrClosed
		}
	}
	load, err := r.loadStateObserved(ctx)
	if err != nil {
		return 0, err
	}
	if alwaysInit || load.candidate {
		load.explicit = alwaysInit
		load.required = required
		if _, err := r.execute(ctx, load, r.newVMState(), true, nil); err != nil {
			return 0, err
		}
	}
	r.mu.Lock()
	st, revision := r.state, r.bundleReloads
	r.mu.Unlock()
	if st == nil {
		return 0, ErrClosed
	} else if st != load.state {
		return 0, errSuperseded
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	return revision, nil
}

// Warmup compiles/loads the bundle and pre-initializes up to min(n, poolSize)
// reusable VMs into the idle pool ONLY for workloads explicitly opting into
// AllowPooledVM/IsolationAllowPooled reuse. Fresh-only workloads (including
// email, which always renders in fresh VMs) do not consume warmed VMs and
// should use Validate instead. If n <= 0, it defaults to poolSize. A concurrent
// reload supersedes this warmup.
func (r *Runtime) Warmup(ctx context.Context, n int) error {
	if r.cfgErr != nil {
		return r.cfgErr
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if !r.admit() {
		return ErrClosed
	}
	defer r.activity.Done()
	if err := ctx.Err(); err != nil {
		return err
	}
	load, err := r.loadStateObserved(ctx)
	if err != nil {
		return err
	}
	defer func() {
		if load.candidate {
			r.finishValidation(load.state)
		}
	}()
	st := load.state
	if n <= 0 {
		n = r.cfg.PoolSize
	}
	target := min(n, cap(st.idle))
	for created := 0; created < target && len(st.idle) < target; created++ {
		if !load.candidate && r.current() != st {
			break
		}
		v := r.newVMState()
		pooled, err := r.execute(ctx, load, v, false, nil)
		load.candidate = false
		if err == errSuperseded {
			break
		}
		if pooled {
			continue
		}
		if err != nil {
			return err
		}
		break
	}
	if r.closed() {
		return ErrClosed
	}
	return ctx.Err()
}

// Close rejects new work, wakes slot waiters and detaches the idle pool.
// Retirement proceeds asynchronously. Active VM owners may finish normally.
// Close is idempotent and safe from a lifecycle hook.
func (r *Runtime) Close() error {
	r.mu.Lock()
	if r.closed() {
		r.mu.Unlock()
		return nil
	}
	close(r.closing)
	st := r.state
	rev := r.bundleReloads
	r.state = nil
	r.mu.Unlock()

	r.emit(context.Background(), DecisionEvent{
		Event:    EventLifecycle,
		Outcome:  "closed",
		Reason:   "close",
		Revision: rev,
	})

	go func() {
		if st != nil {
			r.drainErr = r.drain(context.Background(), st, "closed")
		}
		r.activity.Wait()
		close(r.drained)
	}()
	return nil
}

// Shutdown calls Close and waits for runs, validations, warmups, DispatchAsync workers
// and idle disposal. On expiry it requests cancellation of active operations
// and returns ctx.Err(). Go code must cooperate. Call Shutdown again to wait
// for completion. Calling it from owned work would wait for that work itself.
func (r *Runtime) Shutdown(ctx context.Context) error {
	_ = r.Close()
	if ctx == nil {
		ctx = context.Background()
	}
	select {
	case <-r.drained:
		return r.drainErr
	case <-ctx.Done():
		r.cancelActive()
		return ctx.Err()
	}
}

// Revision returns the current publication number within this runtime.
// It increases on each validated replacement, including a rollback to prior
// bytes. Zero means no active bundle (before first publication or after Close).
// This snapshot neither checks the source for changes nor pins a future run.
func (r *Runtime) Revision() int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.state == nil {
		return 0
	}
	return r.bundleReloads
}

// Stats returns a snapshot of the runtime's counters and idle pool count.
func (r *Runtime) Stats() Stats {
	r.mu.Lock()
	defer r.mu.Unlock()
	idle := 0
	if r.state != nil {
		idle = len(r.state.idle)
	}
	return Stats{
		ActiveRenders: r.activeRenders.Load(),
		IdleVMs:       idle,
		TotalRenders:  r.totalRenders.Load(),
		VMCreations:   r.vmCreations.Load(),
		VMRecycles:    r.vmRecycles.Load(),
		VMEvictions:   r.vmEvictions.Load(),
		BundleReloads: r.bundleReloads,
	}
}

func (r *Runtime) initVM(v *VM, prog *goja.Program) error {
	gojaVM := v.vm
	if err := installWebAPIs(gojaVM, v); err != nil {
		return fmt.Errorf("pbssr: install web APIs: %w", err)
	}
	coreGlobals := snapshotGlobalValues(gojaVM)
	globalOwners := make(map[string]int)
	for index, mod := range r.cfg.Modules {
		if mod == nil {
			continue
		}
		overrides, err := moduleGlobalOverrides(mod, coreGlobals, index)
		if err != nil {
			return fmt.Errorf("pbssr: init module: %w", err)
		}
		before := snapshotGlobalValues(gojaVM)
		if err := mod.InitVM(v); err != nil {
			return fmt.Errorf("pbssr: init module: %w", err)
		}
		after := snapshotGlobalValues(gojaVM)
		if err := checkGlobalRegistrations(index, before, after, coreGlobals, globalOwners, overrides); err != nil {
			return fmt.Errorf("pbssr: init module: %w", err)
		}
	}
	if r.cfg.OnInitVM != nil {
		if err := r.cfg.OnInitVM(gojaVM); err != nil {
			return fmt.Errorf("pbssr: init vm hook: %w", err)
		}
	}
	if _, err := gojaVM.RunProgram(prog); err != nil {
		return wrapBundleExecError(jsException(gojaVM, err))
	}
	v.snapshotGlobals()

	globalObj := gojaVM.Get(r.cfg.GlobalName)
	if globalObj == nil || goja.IsUndefined(globalObj) || goja.IsNull(globalObj) {
		return fmt.Errorf("pbssr: global %q not found after executing bundle (verify the bundle was built as an IIFE exposing %q, e.g. via the pbssr/vite plugin)", r.cfg.GlobalName, r.cfg.GlobalName)
	}
	v.entry = globalObj.ToObject(gojaVM)
	v.phase = vmPhaseIdle
	v.created = true
	r.vmCreations.Add(1)
	return nil
}

// Run invokes fn(ctx, vm) in a fresh VM unless opts allows reuse.
func (r *Runtime) Run(ctx context.Context, opts RunOptions, fn func(context.Context, *VM) error) error {
	return r.run(ctx, opts, "", fn)
}

func (r *Runtime) run(ctx context.Context, opts RunOptions, method string, fn func(context.Context, *VM) error) error {
	if r.cfgErr != nil {
		return r.cfgErr
	}
	if !r.admit() {
		return ErrClosed
	}
	defer r.activity.Done()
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
				case <-r.closing:
					return ErrClosed
				case <-ctx.Done():
					return ctx.Err()
				case <-timer.C:
					return ErrBusy
				}
			}
		}
	}
	if r.closed() {
		return ErrClosed
	}
	r.activeRenders.Add(1)
	defer r.activeRenders.Add(-1)
	r.totalRenders.Add(1)

	if fn == nil {
		return errors.New("pbssr: nil run callback")
	}
	load, err := r.loadStateObserved(ctx)
	if err != nil {
		return err
	}
	load.method = method
	fresh := !opts.AllowPooledVM
	var v *VM
	if !load.candidate {
		if err := ctx.Err(); err != nil {
			return err
		}
		load.state, v, err = r.checkout(ctx, fresh)
		if err != nil {
			return err
		}
	}
	if v == nil {
		v = r.newVMState()
	}
	_, err = r.execute(ctx, load, v, fresh, fn)
	return err
}

func ctxLifecycleReason(err error) string {
	if errors.Is(err, context.DeadlineExceeded) {
		return "timeout"
	}
	return "canceled"
}

func (r *Runtime) initialize(ctx context.Context, load bundleLoad, v *VM, createReason string) error {
	if load.candidate {
		defer r.finishValidation(load.state)
	}
	if err := ctx.Err(); err != nil {
		if load.candidate {
			r.emit(ctx, DecisionEvent{
				Event:   EventLifecycle,
				Outcome: "revision_rejected",
				Reason:  ctxLifecycleReason(err),
			})
		}
		return err
	}
	if v.entry == nil {
		if err := r.initVM(v, load.state.program); err != nil {
			if load.candidate {
				reason := "init_error"
				if strings.Contains(err.Error(), "not found after executing bundle") {
					reason = "missing_global"
				}
				r.emit(ctx, DecisionEvent{
					Event:   EventLifecycle,
					Outcome: "revision_rejected",
					Reason:  reason,
				})
			}
			return err
		}
		r.emit(ctx, DecisionEvent{
			Event:    EventLifecycle,
			Outcome:  "vm_created",
			Reason:   createReason,
			Revision: load.state.revision.Load(),
		})
	}
	if r.checkEntry != nil && (load.candidate || load.explicit) {
		if err := r.checkEntry(v.entry, load.method); err != nil {
			if load.candidate {
				r.emit(ctx, DecisionEvent{
					Event:   EventLifecycle,
					Outcome: "revision_rejected",
					Reason:  "entry_invalid",
				})
			}
			return err
		}
	}
	for _, alternatives := range load.required {
		if _, _, err := entry.Resolve(v.entry, alternatives...); err != nil {
			if load.candidate {
				r.emit(ctx, DecisionEvent{
					Event:   EventLifecycle,
					Outcome: "revision_rejected",
					Reason:  "entry_invalid",
				})
			}
			return err
		}
	}
	if !load.candidate {
		return nil
	}
	old, publishedRev, err := r.publish(ctx, load.state)
	if err != nil {
		if !errors.Is(err, ErrClosed) {
			reason := "publish_error"
			switch {
			case errors.Is(err, errSuperseded):
				reason = "superseded"
			case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
				reason = ctxLifecycleReason(err)
			}
			r.emit(ctx, DecisionEvent{
				Event:   EventLifecycle,
				Outcome: "revision_rejected",
				Reason:  reason,
			})
		}
		return err
	}
	if publishedRev > 0 {
		reason := "initial"
		if old != nil {
			reason = "reloaded"
		}
		r.emit(ctx, DecisionEvent{
			Event:    EventLifecycle,
			Outcome:  "revision_published",
			Reason:   reason,
			Revision: publishedRev,
		})
	}
	if old != nil {
		return r.drain(ctx, old, "revision_superseded")
	}
	return nil
}

// execute owns v from checkout through initialization, execution and reset.
// Stop and join the interrupt before transferring ownership or disposing.
// A nil callback denotes initialization only (Warmup or Validate).
func (r *Runtime) execute(ctx context.Context, load bundleLoad, v *VM, fresh bool, fn func(context.Context, *VM) error) (pooled bool, err error) {
	st := load.state
	createReason := "pool_miss"
	switch {
	case load.candidate:
		createReason = "validation"
	case fn == nil && load.explicit:
		createReason = "validate"
	case fn == nil:
		createReason = "warmup"
	case fresh:
		createReason = "fresh_vm"
	}
	retireReason := ""

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stopAbort := context.AfterFunc(r.abort, cancel)
	defer stopAbort()
	if r.abort.Err() != nil {
		cancel()
	}

	interrupted := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		v.vm.Interrupt(ctx.Err())
		close(interrupted)
	})
	defer func() {
		if !stop() {
			<-interrupted
		}
		if rec := recover(); rec != nil {
			err = fmt.Errorf("pbssr: panic during VM execution: %v", rec)
		}
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		v.activeCtx = nil
		if err == nil && pooled && r.put(st, v) {
			return
		}
		pooled = false
		if cleanupErr := v.dispose(); cleanupErr != nil {
			err = errors.Join(err, cleanupErr)
		}
		if v.created {
			reason := retireReason
			if reason == "" {
				switch {
				case err != nil && (errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled)):
					reason = ctxLifecycleReason(err)
				case err != nil:
					reason = "run_error"
				case r.closed():
					reason = "closed"
				case r.current() != st:
					reason = "revision_superseded"
				case fresh:
					reason = "fresh_vm"
				default:
					reason = "pool_full"
				}
			}
			r.emit(ctx, DecisionEvent{
				Event:    EventLifecycle,
				Outcome:  "vm_retired",
				Reason:   reason,
				Revision: st.revision.Load(),
			})
		}
	}()
	if err := r.initialize(ctx, load, v, createReason); err != nil {
		retireReason = "init_failed"
		return false, err
	}
	if fn != nil {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		if err := v.run(ctx, fn); err != nil {
			return false, err
		}
		if fresh || ctx.Err() != nil {
			if fresh && ctx.Err() == nil {
				retireReason = "fresh_vm"
			}
			return false, nil
		}
		v.renders++
		if r.cfg.MaxRendersPerVM > 0 && v.renders >= r.cfg.MaxRendersPerVM {
			r.vmRecycles.Add(1)
			retireReason = "max_renders"
			return false, nil
		}
		if r.current() != st {
			retireReason = "revision_superseded"
			return false, nil
		}
		if err := v.reset(); err != nil {
			retireReason = "reset_error"
			return false, err
		}
	} else if fresh {
		retireReason = "validation_complete"
	}
	return !fresh, nil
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
	err := r.call(ctx, opts, method, args, func(vm *goja.Runtime, val goja.Value) error {
		var err error
		out, err = StringifyJSON(vm, val)
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// Invoke calls an entry function for its side effects. It awaits the result
// and reports failures without serializing the return value.
func (r *Runtime) Invoke(ctx context.Context, method string, args ...any) error {
	return r.InvokeWithOptions(ctx, CallOptions{}, method, args...)
}

// InvokeWithOptions is Invoke with per-call VM and timeout options.
func (r *Runtime) InvokeWithOptions(ctx context.Context, opts CallOptions, method string, args ...any) error {
	return r.call(ctx, opts, method, args, nil)
}

// CallBytes awaits an entry function and returns a Go-owned copy of its
// ArrayBuffer or the visible bytes of its typed array or DataView.
// Arguments use the same JSON conversion as Call.
func (r *Runtime) CallBytes(ctx context.Context, method string, args ...any) ([]byte, error) {
	return r.CallBytesWithOptions(ctx, CallOptions{}, method, args...)
}

// CallBytesWithOptions is CallBytes with per-call VM and timeout options.
func (r *Runtime) CallBytesWithOptions(ctx context.Context, opts CallOptions, method string, args ...any) ([]byte, error) {
	var out []byte
	err := r.call(ctx, opts, method, args, func(vm *goja.Runtime, val goja.Value) error {
		raw, err := borrowBytes(vm, val)
		if err != nil {
			return fmt.Errorf("pbssr: decode %q result: %w", method, err)
		}
		out = make([]byte, len(raw))
		copy(out, raw)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// Consume the settled result while this run still owns the VM.
func (r *Runtime) call(ctx context.Context, opts CallOptions, method string, args []any, consume func(*goja.Runtime, goja.Value) error) error {
	return r.run(ctx, RunOptions(opts), method, func(_ context.Context, v *VM) error {
		gojaVM := v.Goja()
		jsArgs := make([]goja.Value, len(args))
		for i, arg := range args {
			jsVal, err := ParseJSON(gojaVM, arg)
			if err != nil {
				return fmt.Errorf("pbssr: encode argument %d: %w", i, err)
			}
			jsArgs[i] = jsVal
		}

		fn, thisObj, err := entry.Resolve(v.Entry(), method)
		if err != nil {
			return err
		}
		val, err := fn(thisObj, jsArgs...)
		if err != nil {
			err = jsException(gojaVM, err)
			if method == "" {
				return fmt.Errorf("pbssr: entry failed: %w", err)
			}
			return fmt.Errorf("pbssr: entry %q failed: %w", method, err)
		}
		val, err = v.Await(val)
		if err != nil || consume == nil {
			return err
		}
		return consume(gojaVM, val)
	})
}

// Call awaits an entry function and JSON-decodes its result into Out.
// A missing JSON result (including undefined) is an error. Top-level null
// requires a nil-capable Out. Use Runtime.Call to inspect the raw JSON.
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
	if raw == nil {
		return zero, fmt.Errorf("pbssr: decode %q result: undefined or no JSON representation", method)
	}
	if bytes.Equal(bytes.Trim(raw, " \t\r\n"), []byte("null")) {
		// encoding/json silently accepts null even for scalars and structs.
		typ := reflect.TypeFor[Out]()
		switch typ.Kind() {
		case reflect.Pointer, reflect.Map, reflect.Slice, reflect.Interface, reflect.Chan, reflect.Func, reflect.UnsafePointer:
			return zero, nil
		default:
			return zero, fmt.Errorf("pbssr: decode %q result: cannot decode null into %s", method, typ)
		}
	}
	var out Out
	if err := json.Unmarshal(raw, &out); err != nil {
		return zero, fmt.Errorf("pbssr: decode %q result: %w", method, err)
	}
	return out, nil
}
