package runtime

import (
	"container/heap"
	"container/list"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"sync"
	"time"

	"github.com/dop251/goja"
)

const (
	defaultMaxTimerTicks    = 4096
	defaultMaxPendingTimers = 4096
)

// ErrTimerTickLimit is returned when one execution exhausts its cumulative
// timer callback budget (Config.MaxTimerTicks).
var ErrTimerTickLimit = errors.New("pbssr: timer tick limit reached")

// waitTimer is the small timer-handle seam behind the scheduler's single
// reusable deadline timer. Production uses one lazily allocated *time.Timer
// wrapped here; tests inject a deterministic clock without sleeps.
type waitTimer interface {
	C() <-chan time.Time
	Stop() bool
	Reset(d time.Duration) bool
}

type realWaitTimer struct {
	timer *time.Timer
}

func (t *realWaitTimer) C() <-chan time.Time        { return t.timer.C }
func (t *realWaitTimer) Stop() bool                 { return t.timer.Stop() }
func (t *realWaitTimer) Reset(d time.Duration) bool { return t.timer.Reset(d) }

type timerClock interface {
	now() time.Time
	newTimer(d time.Duration) waitTimer
}

type realTimerClock struct{}

func (realTimerClock) now() time.Time { return time.Now() }
func (realTimerClock) newTimer(d time.Duration) waitTimer {
	return &realWaitTimer{timer: time.NewTimer(d)}
}

type vmPhase uint8

const (
	vmPhaseInit vmPhase = iota
	vmPhaseIdle
	vmPhaseRunning
	vmPhaseDisposed
)

type timerState uint8

const (
	timerQueuedZero timerState = iota
	timerQueuedHeap
	timerRunning
	timerCanceled
	timerDone
)

type timerEntry struct {
	id       int64
	fn       goja.Callable
	args     []goja.Value
	asyncCtx asyncSnapshot

	state     timerState
	interval  bool
	delay     time.Duration
	due       time.Time
	seq       uint64
	heapIndex int
	zeroElem  *list.Element
}

// timerHeap orders delayed callbacks by (dueTime, insertionSeq) so equal
// deadlines fire deterministically in scheduling order.
type timerHeap []*timerEntry

func (h timerHeap) Len() int { return len(h) }
func (h timerHeap) Less(i, j int) bool {
	if h[i].due.Equal(h[j].due) {
		return h[i].seq < h[j].seq
	}
	return h[i].due.Before(h[j].due)
}
func (h timerHeap) Swap(i, j int) {
	h[i], h[j] = h[j], h[i]
	h[i].heapIndex = i
	h[j].heapIndex = j
}
func (h *timerHeap) Push(x any) {
	entry := x.(*timerEntry)
	entry.heapIndex = len(*h)
	*h = append(*h, entry)
}
func (h *timerHeap) Pop() any {
	old := *h
	n := len(old)
	entry := old[n-1]
	old[n-1] = nil
	entry.heapIndex = -1
	*h = old[:n-1]
	return entry
}

// VM wraps a single pooled Goja runtime and its per-run Web platform state.
// VM methods must only be called on the goroutine currently executing a Run
// or lifecycle callback. DispatchAsync workers may only use Go data.
type VM struct {
	vm                   *goja.Runtime
	entry                *goja.Object
	start                time.Time
	activeCtx            context.Context
	subCtx               context.Context
	cancelSubs           context.CancelFunc
	maxTimerTicks        int
	maxPendingTimers     int
	exposeWindow         bool
	disableGlobalCleanup bool
	logger               func(level string, args ...any)

	activity         *sync.WaitGroup
	workers          chan struct{}
	maxPendingAsync  int
	asyncDone        *asyncRun
	runGen           uint64
	asyncProvider    AsyncContextProvider
	asyncTracker     *vmAsyncTracker
	startCallbacks   []func(context.Context) error
	endCallbacks     []func()
	resetCallbacks   []func()
	disposeCallbacks []func()
	phase            vmPhase
	clock            timerClock
	nextTimerID      int64
	nextTimerSeq     uint64
	timerTicks       int
	waitTimer        waitTimer
	zeroTimers       list.List
	timerHeap        timerHeap
	timers           map[int64]*timerEntry
	localStorage     map[string]string
	sessionStorage   map[string]string
	baselineGlobals  map[string]struct{}

	renders  int
	lastUsed time.Time
	created  bool
}

func (r *Runtime) newVMState() *VM {
	cfg := r.cfg
	clock := r.clock
	if clock == nil {
		clock = realTimerClock{}
	}
	return &VM{
		vm:                   goja.New(),
		activity:             &r.activity,
		workers:              r.workers,
		maxPendingAsync:      cfg.MaxPendingAsync,
		runGen:               1,
		start:                clock.now(),
		maxTimerTicks:        cfg.MaxTimerTicks,
		maxPendingTimers:     cfg.MaxPendingTimers,
		exposeWindow:         cfg.ExposeWindow,
		disableGlobalCleanup: cfg.DisableGlobalCleanup,
		logger:               cfg.Logger,
		clock:                clock,
		timers:               make(map[int64]*timerEntry),
		localStorage:         make(map[string]string),
		sessionStorage:       make(map[string]string),
	}
}

// Goja returns the underlying Goja runtime.
func (v *VM) Goja() *goja.Runtime {
	return v.vm
}

// Entry returns the bundle's global entry object (nil during Module.InitVM,
// populated after the bundle executes).
func (v *VM) Entry() *goja.Object {
	return v.entry
}

// Context returns the active run context, or context.Background() if idle/init.
func (v *VM) Context() context.Context {
	if v.activeCtx != nil {
		return v.activeCtx
	}
	return context.Background()
}

// SubContext returns the derived cancelable context for the current run,
// which is canceled when the run exits or the VM is reset.
func (v *VM) SubContext() context.Context {
	if v.subCtx != nil {
		return v.subCtx
	}
	return context.Background()
}

// Logger returns the configured console logger callback, if any.
func (v *VM) Logger() func(level string, args ...any) {
	return v.logger
}

// OnRunStart registers a per-VM hook called in registration order after
// the run context is installed. The first error or panic skips execution.
func (v *VM) OnRunStart(fn func(context.Context) error) {
	if fn != nil {
		v.startCallbacks = append(v.startCallbacks, fn)
	}
}

// OnRunEnd registers cleanup after task cancellation, including on partial
// start. All end hooks run in reverse order, even if their start was skipped.
func (v *VM) OnRunEnd(fn func()) {
	if fn != nil {
		v.endCallbacks = append(v.endCallbacks, fn)
	}
}

// OnReset registers cleanup before attempted reuse, in reverse order.
// Retirement or a full pool may still prevent reuse after reset.
func (v *VM) OnReset(fn func()) {
	if fn != nil {
		v.resetCallbacks = append(v.resetCallbacks, fn)
	}
}

// OnDispose registers final cleanup in reverse order, including on partial
// initialization. Register immediately after acquiring a VM-owned resource.
func (v *VM) OnDispose(fn func()) {
	if fn != nil {
		v.disposeCallbacks = append(v.disposeCallbacks, fn)
	}
}

// Each hook gets its own recovery boundary so a panic cannot skip its peers.
func cleanupHooks(phase string, hooks []func()) (err error) {
	for i := len(hooks) - 1; i >= 0; i-- {
		func() {
			defer func() {
				if rec := recover(); rec != nil {
					err = errors.Join(err, fmt.Errorf("pbssr: panic during %s: %v", phase, rec))
				}
			}()
			hooks[i]()
		}()
	}
	return err
}

// Only the exclusive owner can dispose a VM, including a detached idle VM.
func (v *VM) dispose() error {
	if v.phase == vmPhaseDisposed {
		return nil
	}
	v.invalidateAsyncContext()
	if v.vm != nil {
		v.vm.SetAsyncContextTracker(nil)
	}
	v.asyncProvider = nil
	v.asyncTracker = nil
	v.phase = vmPhaseDisposed
	v.clearTimers()
	v.waitTimer = nil
	hooks := v.disposeCallbacks
	v.startCallbacks, v.endCallbacks, v.resetCallbacks, v.disposeCallbacks = nil, nil, nil, nil
	return cleanupHooks("dispose", hooks)
}

func (v *VM) snapshotGlobals() {
	if v.disableGlobalCleanup || v.vm == nil {
		return
	}
	keys := v.vm.GlobalObject().Keys()
	v.baselineGlobals = make(map[string]struct{}, len(keys))
	for _, k := range keys {
		v.baselineGlobals[k] = struct{}{}
	}
}

func (v *VM) cleanGlobals() {
	if v.disableGlobalCleanup || v.vm == nil || v.baselineGlobals == nil {
		return
	}
	global := v.vm.GlobalObject()
	for _, k := range global.Keys() {
		if _, ok := v.baselineGlobals[k]; !ok {
			_ = global.Delete(k)
		}
	}
}

func (v *VM) beginRun(ctx context.Context) {
	v.runGen++
	v.timerTicks = 0
	v.phase = vmPhaseRunning
	v.activeCtx = ctx
	v.subCtx, v.cancelSubs = context.WithCancel(ctx)
	v.asyncDone = &asyncRun{pending: make(map[*asyncTask]struct{}), wake: make(chan struct{}, 1)}
}

func (v *VM) cancelPendingAsync() {
	v.cancelSubs()
	v.asyncDone.close()
	v.asyncDone, v.subCtx, v.cancelSubs = nil, nil, nil
}

func (v *VM) run(ctx context.Context, fn func(context.Context, *VM) error) (err error) {
	v.beginRun(ctx)
	defer func() {
		if rec := recover(); rec != nil {
			err = fmt.Errorf("pbssr: panic during render: %v", rec)
		}
		if v.phase == vmPhaseRunning {
			v.phase = vmPhaseIdle
		}
		v.invalidateAsyncContext()
		v.cancelPendingAsync()
		v.clearTimers()
		v.timerTicks = 0
		if cleanupErr := cleanupHooks("run end", v.endCallbacks); cleanupErr != nil {
			err = errors.Join(err, cleanupErr)
		}
	}()
	for _, start := range v.startCallbacks {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := start(ctx); err != nil {
			return fmt.Errorf("pbssr: run start: %w", err)
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return jsException(v.vm, fn(ctx, v))
}

func (v *VM) reset() error {
	v.invalidateAsyncContext()
	if err := cleanupHooks("reset", v.resetCallbacks); err != nil {
		return err
	}
	clear(v.localStorage)
	clear(v.sessionStorage)
	v.cleanGlobals()
	v.clearTimers()
	return nil
}

// InRun reports whether the VM is currently inside an active Runtime.Run invocation.
func (v *VM) InRun() bool {
	return v.phase == vmPhaseRunning
}

func (v *VM) timerTickLimit() int {
	if v.maxTimerTicks <= 0 {
		return defaultMaxTimerTicks
	}
	return v.maxTimerTicks
}

func (v *VM) pendingTimerLimit() int {
	if v.maxPendingTimers <= 0 {
		return defaultMaxPendingTimers
	}
	return v.maxPendingTimers
}

func (v *VM) stopWaitTimer() {
	if v.waitTimer == nil {
		return
	}
	if !v.waitTimer.Stop() {
		select {
		case <-v.waitTimer.C():
		default:
		}
	}
}

func (v *VM) armWaitTimer(d time.Duration) <-chan time.Time {
	if v.waitTimer == nil {
		v.waitTimer = v.clock.newTimer(d)
		return v.waitTimer.C()
	}
	v.stopWaitTimer()
	v.waitTimer.Reset(d)
	return v.waitTimer.C()
}

func (e *timerEntry) releaseRefs() {
	e.fn = nil
	e.args = nil
	e.asyncCtx = asyncSnapshot{}
	e.zeroElem = nil
	e.heapIndex = -1
}

func (v *VM) clearTimers() {
	v.stopWaitTimer()
	v.zeroTimers.Init()
	for i := range v.timerHeap {
		v.timerHeap[i] = nil
	}
	v.timerHeap = v.timerHeap[:0]
	for _, entry := range v.timers {
		entry.state = timerCanceled
		entry.releaseRefs()
	}
	clear(v.timers)
	v.timerTicks = 0
}

func (v *VM) cancelTimer(id int64) {
	entry := v.timers[id]
	if entry == nil {
		return
	}
	delete(v.timers, id)
	switch entry.state {
	case timerQueuedZero:
		if entry.zeroElem != nil {
			v.zeroTimers.Remove(entry.zeroElem)
		}
		entry.state = timerCanceled
		entry.releaseRefs()
	case timerQueuedHeap:
		if entry.heapIndex >= 0 {
			heap.Remove(&v.timerHeap, entry.heapIndex)
		}
		entry.state = timerCanceled
		entry.releaseRefs()
	case timerRunning:
		// Suppress interval re-arming once the active callback returns.
		entry.state = timerCanceled
	default:
		entry.state = timerCanceled
		entry.releaseRefs()
	}
}

func (v *VM) pushTimerHeap(entry *timerEntry) {
	entry.state = timerQueuedHeap
	entry.zeroElem = nil
	entry.seq = v.nextTimerSeq
	v.nextTimerSeq++
	heap.Push(&v.timerHeap, entry)
}

func (v *VM) pushZeroTimer(entry *timerEntry) {
	entry.state = timerQueuedZero
	entry.heapIndex = -1
	entry.zeroElem = v.zeroTimers.PushBack(entry)
}

func (v *VM) fireEntry(entry *timerEntry) error {
	entry.state = timerRunning
	v.timerTicks++
	var callErr error
	func() {
		release := v.restoreAsyncContext(entry.asyncCtx)
		defer release()
		_, callErr = entry.fn(goja.Undefined(), entry.args...)
	}()

	canRearm := entry.interval &&
		entry.state == timerRunning &&
		callErr == nil &&
		v.phase == vmPhaseRunning &&
		(v.activeCtx == nil || v.activeCtx.Err() == nil)
	if !canRearm {
		if entry.state == timerRunning {
			entry.state = timerDone
		}
		if v.timers[entry.id] == entry {
			delete(v.timers, entry.id)
		}
		entry.releaseRefs()
		return callErr
	}
	if entry.delay <= 0 {
		v.pushZeroTimer(entry)
	} else {
		entry.due = v.clock.now().Add(entry.delay)
		v.pushTimerHeap(entry)
	}
	return nil
}

func (v *VM) fireNextZeroTimer() (bool, error) {
	if v.zeroTimers.Len() == 0 {
		return false, nil
	}
	if v.timerTicks >= v.timerTickLimit() {
		return false, ErrTimerTickLimit
	}
	elem := v.zeroTimers.Front()
	entry := elem.Value.(*timerEntry)
	v.zeroTimers.Remove(elem)
	entry.zeroElem = nil
	if !entry.interval && v.timers[entry.id] == entry {
		delete(v.timers, entry.id)
	}
	if err := v.fireEntry(entry); err != nil {
		return true, err
	}
	return true, nil
}

func (v *VM) fireNextDueTimer(now time.Time) (bool, error) {
	if len(v.timerHeap) == 0 || v.timerHeap[0].due.After(now) {
		return false, nil
	}
	if v.timerTicks >= v.timerTickLimit() {
		return false, ErrTimerTickLimit
	}
	entry := heap.Pop(&v.timerHeap).(*timerEntry)
	if !entry.interval && v.timers[entry.id] == entry {
		delete(v.timers, entry.id)
	}
	if err := v.fireEntry(entry); err != nil {
		return true, err
	}
	return true, nil
}

// DrainZeroTimers drains queued zero-delay timers (setTimeout(..., 0),
// setImmediate, MessageChannel) until the queue empties, settled returns true,
// or the active context cancels. MaxTimerTicks is a cumulative per-execution
// callback budget; exceeding it returns ErrTimerTickLimit.
func (v *VM) DrainZeroTimers(settled func() bool) error {
	for v.zeroTimers.Len() > 0 {
		if settled != nil && settled() {
			return nil
		}
		if v.activeCtx != nil {
			if err := v.activeCtx.Err(); err != nil {
				return err
			}
		}
		if _, err := v.fireNextZeroTimer(); err != nil {
			return err
		}
		if settled != nil && settled() {
			return nil
		}
	}
	return nil
}

func awaitTimerError(v *VM, err error) error {
	if errors.Is(err, ErrTimerTickLimit) {
		return err
	}
	return fmt.Errorf("pbssr: timer error: %w", jsException(v.vm, err))
}

// Await settles a Goja Promise or thenable by multiplexing due zero-delay and
// delayed timers, repeating intervals, background async completions
// (DispatchAsync), and active context cancellation. Completion dequeue is
// non-blocking; the owner waits on the single reusable deadline timer, the
// host completion wake channel, or context cancellation.
func (v *VM) Await(val goja.Value) (goja.Value, error) {
	if val == nil || goja.IsUndefined(val) || goja.IsNull(val) {
		return val, nil
	}

	var promise *goja.Promise
	if val.ExportType() == reflect.TypeFor[*goja.Promise]() {
		promise = val.Export().(*goja.Promise)
	} else if obj, ok := val.(*goja.Object); ok {
		if _, isFn := goja.AssertFunction(obj.Get("then")); isFn {
			promiseVal := v.vm.Get("Promise")
			if promiseVal == nil || goja.IsUndefined(promiseVal) || goja.IsNull(promiseVal) {
				return nil, errors.New("pbssr: Promise unavailable")
			}
			promiseCtor := promiseVal.ToObject(v.vm)
			resolveFn, ok := goja.AssertFunction(promiseCtor.Get("resolve"))
			if !ok {
				return nil, errors.New("pbssr: Promise.resolve unavailable")
			}
			resolved, err := resolveFn(promiseCtor, val)
			if err != nil {
				return nil, fmt.Errorf("pbssr: resolve thenable: %w", jsException(v.vm, err))
			}
			if resolved != nil && resolved.ExportType() == reflect.TypeFor[*goja.Promise]() {
				promise = resolved.Export().(*goja.Promise)
			}
		}
	}

	if promise != nil {
		defer v.stopWaitTimer()
		settled := func() bool { return promise.State() != goja.PromiseStatePending }
		preferDelayed := false
		for promise.State() == goja.PromiseStatePending {
			if v.activeCtx != nil {
				if err := v.activeCtx.Err(); err != nil {
					return nil, err
				}
			}

			progressed := false

			zeroReady := v.zeroTimers.Len() > 0
			now := time.Time{}
			delayedReady := false
			if len(v.timerHeap) > 0 {
				now = v.clock.now()
				delayedReady = !v.timerHeap[0].due.After(now)
			}
			if zeroReady || delayedReady {
				fireDelayed := delayedReady
				if zeroReady && delayedReady {
					fireDelayed = preferDelayed
				}
				if fireDelayed {
					preferDelayed = false
				} else {
					preferDelayed = true
				}
				var fired bool
				var err error
				if fireDelayed {
					fired, err = v.fireNextDueTimer(now)
				} else {
					fired, err = v.fireNextZeroTimer()
				}
				if err != nil {
					return nil, awaitTimerError(v, err)
				}
				if fired {
					progressed = true
					if settled() {
						break
					}
				}
			}

			if v.asyncDone != nil {
				done, err := v.asyncDone.tryCompleteNext(v.activeCtx, v)
				if err != nil {
					return nil, err
				}
				if done {
					progressed = true
					if settled() {
						break
					}
				}
			}

			if settled() {
				break
			}
			if v.activeCtx != nil {
				if err := v.activeCtx.Err(); err != nil {
					return nil, err
				}
			}
			if progressed {
				continue
			}

			hasTimers := len(v.timerHeap) > 0
			hasHost := v.asyncDone != nil && len(v.asyncDone.pending) > 0
			if !hasTimers && !hasHost {
				if v.zeroTimers.Len() > 0 {
					continue
				}
				break
			}

			var timerC <-chan time.Time
			if hasTimers {
				wait := v.timerHeap[0].due.Sub(v.clock.now())
				if wait < 0 {
					wait = 0
				}
				timerC = v.armWaitTimer(wait)
			}
			var wake <-chan struct{}
			if hasHost {
				wake = v.asyncDone.wake
			}
			var ctxDone <-chan struct{}
			if v.activeCtx != nil {
				ctxDone = v.activeCtx.Done()
			}

			select {
			case <-ctxDone:
				v.stopWaitTimer()
				if v.activeCtx != nil {
					if err := v.activeCtx.Err(); err != nil {
						return nil, err
					}
				}
				return nil, context.Canceled
			case <-wake:
				v.stopWaitTimer()
			case <-timerC:
				v.stopWaitTimer()
			}
		}
		if v.activeCtx != nil {
			if err := v.activeCtx.Err(); err != nil {
				return nil, err
			}
		}
		switch promise.State() {
		case goja.PromiseStateFulfilled:
			val = promise.Result()
		case goja.PromiseStateRejected:
			return nil, fmt.Errorf("pbssr: render promise rejected: %w", jsError(v.vm, promise.Result(), true))
		case goja.PromiseStatePending:
			return nil, errors.New("pbssr: render promise did not settle synchronously")
		}
	}

	return val, nil
}

// CallEntry invokes the named method on entry with args and awaits any
// returned Promise or thenable.
func (v *VM) CallEntry(entry *goja.Object, name string, args ...goja.Value) (goja.Value, error) {
	if entry == nil {
		return nil, fmt.Errorf("pbssr: entry %q is nil", name)
	}
	fn, ok := goja.AssertFunction(entry.Get(name))
	if !ok {
		return nil, fmt.Errorf("pbssr: entry %q is not a function", name)
	}
	val, err := fn(entry, args...)
	if err != nil {
		return nil, fmt.Errorf("pbssr: entry %q failed: %w", name, jsException(v.vm, err))
	}
	return v.Await(val)
}

// ExtractBytes borrows the visible bytes of an ArrayBuffer, typed array or
// DataView. Writes affect the backing buffer. Use only on the owning goroutine
// during the current VM callback and copy before retaining the bytes.
func ExtractBytes(vm *goja.Runtime, val goja.Value) ([]byte, error) {
	return borrowBytes(vm, val)
}

func borrowBytes(vm *goja.Runtime, val goja.Value) ([]byte, error) {
	obj, ok := val.(*goja.Object)
	if !ok {
		return nil, errExpectedBytes
	}
	if obj.ExportType() == reflect.TypeFor[goja.ArrayBuffer]() {
		ab := obj.Export().(goja.ArrayBuffer)
		if ab.Detached() {
			return nil, errExpectedBytes
		}
		b := ab.Bytes()
		return b[:len(b):len(b)], nil
	}

	var raw []byte
	var err error
	// Property access on malformed inputs can throw.
	if ex := vm.Try(func() {
		raw, err = viewBytes(vm, obj)
	}); ex != nil {
		return nil, jsException(vm, ex)
	}
	if err != nil {
		return nil, jsException(vm, err)
	}
	return raw[:len(raw):len(raw)], nil
}

func viewBytes(vm *goja.Runtime, obj *goja.Object) ([]byte, error) {
	ctor, ok := vm.Get("ArrayBuffer").(*goja.Object)
	if !ok {
		return nil, errExpectedBytes
	}
	isView, ok := goja.AssertFunction(ctor.Get("isView"))
	if !ok {
		return nil, errExpectedBytes
	}
	view, err := isView(ctor, obj)
	if err != nil {
		return nil, err
	}
	if !view.ToBoolean() {
		return nil, errExpectedBytes
	}
	buf := obj.Get("buffer")
	if buf == nil || buf.ExportType() != reflect.TypeFor[goja.ArrayBuffer]() {
		return nil, errExpectedBytes
	}
	ab := buf.Export().(goja.ArrayBuffer)
	if ab.Detached() {
		return nil, errExpectedBytes
	}
	// Goja uses internal bounds and element size even if own properties
	// shadow byteOffset or byteLength. ExportTo also accepts plain arrays,
	// so check ArrayBuffer.isView first.
	var raw []byte
	err = vm.ExportTo(obj, &raw)
	return raw, err
}

var errExpectedBytes = errors.New("expected ArrayBuffer, typed array or DataView")

// ParseJSON marshals a Go value to JSON and parses it into a Goja value via JSON.parse.
func ParseJSON(vm *goja.Runtime, value any) (goja.Value, error) {
	if value == nil {
		return goja.Null(), nil
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	jsonObj := vm.Get("JSON").ToObject(vm)
	parse, ok := goja.AssertFunction(jsonObj.Get("parse"))
	if !ok {
		return nil, errors.New("pbssr: JSON.parse unavailable")
	}
	return parse(jsonObj, vm.ToValue(string(raw)))
}

// StringifyJSON encodes a Goja value using JSON.stringify.
// It returns nil if val is undefined (or unstringifiable), and "null" if val is null.
func StringifyJSON(vm *goja.Runtime, val goja.Value) (json.RawMessage, error) {
	if val == nil || goja.IsUndefined(val) {
		return nil, nil
	}
	if goja.IsNull(val) {
		return json.RawMessage("null"), nil
	}
	jsonObj := vm.Get("JSON").ToObject(vm)
	stringify, ok := goja.AssertFunction(jsonObj.Get("stringify"))
	if !ok {
		return nil, errors.New("pbssr: JSON.stringify unavailable")
	}
	result, err := stringify(jsonObj, val)
	if err != nil {
		return nil, fmt.Errorf("pbssr: stringify result: %w", jsException(vm, err))
	}
	if result == nil || goja.IsUndefined(result) {
		return nil, nil
	}
	return json.RawMessage(result.String()), nil
}

// FormatJSValue formats a Goja value (preferring stack/message on Error objects) for error messages.
func FormatJSValue(v goja.Value) string {
	if v == nil || goja.IsUndefined(v) {
		return "undefined"
	}
	if obj, ok := v.(*goja.Object); ok {
		if stack := obj.Get("stack"); stack != nil && !goja.IsUndefined(stack) {
			return stack.String()
		}
		if msg := obj.Get("message"); msg != nil && !goja.IsUndefined(msg) {
			return msg.String()
		}
	}
	return v.String()
}

// SummarizeJSValue returns a concise type/value summary of a Goja value for diagnostics.
func SummarizeJSValue(v goja.Value) string {
	if v == nil || goja.IsUndefined(v) {
		return "undefined"
	}
	if goja.IsNull(v) {
		return "null"
	}
	if obj, ok := v.(*goja.Object); ok {
		return obj.ClassName()
	}
	t := v.ExportType()
	typeName := "value"
	if t != nil {
		typeName = t.String()
	}
	s := v.String()
	if len(s) > 48 {
		s = s[:45] + "..."
	}
	return fmt.Sprintf("%s (%s)", typeName, s)
}
