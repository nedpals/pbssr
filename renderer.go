package pbssr

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/dop251/goja"
)

// RenderRequest describes a single SSR render invocation.
type RenderRequest struct {
	// URL is the request path and query string (e.g. "/r/abc123?stop=2").
	URL string
	// CanonicalOrigin is the configured public origin (e.g. "https://example.com") or "".
	CanonicalOrigin string
	// Auth carries optional initial authenticated session data exposed as input.auth.
	Auth any
	// Now is the server render timestamp in Unix milliseconds exposed as input.now.
	// When zero, time.Now().UnixMilli() is used.
	Now int64
	// Headers carries optional incoming request headers.
	Headers http.Header
	// Handler optionally overrides Config.Handler for this render call.
	Handler http.Handler
	// FreshVM bypasses the VM pool for this request, running in a new VM that is
	// discarded on completion instead of being returned to the pool.
	FreshVM bool
}

// RenderResult holds the output of an SSR render invocation.
type RenderResult struct {
	Status          int             `json:"status"`
	HeadHTML        string          `json:"headHtml"`
	HTML            string          `json:"html"`
	DehydratedState json.RawMessage `json:"dehydratedState"`
}

// SafeDehydratedJSON returns the dehydrated state serialized as JSON with HTML-breaking characters
// (<, >, &, U+2028, U+2029) escaped so it can be embedded safely inside a <script> tag.
func (r *RenderResult) SafeDehydratedJSON() string {
	if len(r.DehydratedState) == 0 {
		return "null"
	}
	return EscapeScriptJSON(r.DehydratedState)
}

// EscapeScriptJSON escapes characters that can break out of an HTML <script> tag or cause
// JS/HTML parser ambiguity (<, >, &, U+2028, U+2029) while preserving valid JSON.
func EscapeScriptJSON(raw []byte) string {
	var b strings.Builder
	b.Grow(len(raw))
	for _, r := range string(raw) {
		switch r {
		case '<':
			b.WriteString(`\u003c`)
		case '>':
			b.WriteString(`\u003e`)
		case '&':
			b.WriteString(`\u0026`)
		case '\u2028':
			b.WriteString(`\u2028`)
		case '\u2029':
			b.WriteString(`\u2029`)
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

type bundleState struct {
	modTime time.Time
	size    int64
	program *goja.Program
	idle    chan *pooledVM
}

type pooledVM struct {
	vm       *goja.Runtime
	ctx      *vmContext
	entry    *goja.Object
	renders  int
	lastUsed time.Time
}

// Renderer compiles an SSR bundle once and pools initialized Goja VMs across requests.
// It automatically reloads the bundle if the file's modification time or size changes.
type Renderer struct {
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

// New creates a new SSR Renderer with the provided configuration.
func New(cfg Config) *Renderer {
	if len(cfg.BundleBytes) > 0 {
		cfg.BundleBytes = bytes.Clone(cfg.BundleBytes)
	}
	if cfg.BundlePath == "" && cfg.BuildDir != "" {
		cfg.BundlePath = filepath.Join(cfg.BuildDir, "server", "entry-server.cjs")
	}
	if cfg.GlobalName == "" {
		cfg.GlobalName = "__PB_SSR__"
	}
	if cfg.RenderFunc == "" {
		cfg.RenderFunc = "render"
	}
	r := &Renderer{cfg: cfg}
	if cfg.MaxConcurrent > 0 {
		r.slots = make(chan struct{}, cfg.MaxConcurrent)
	}
	return r
}

func (r *Renderer) poolSize() int {
	if r.cfg.PoolSize > 0 {
		return r.cfg.PoolSize
	}
	if r.cfg.MaxConcurrent > 0 {
		return r.cfg.MaxConcurrent
	}
	return max(2, runtime.GOMAXPROCS(0))
}

func (r *Renderer) fsBundlePath() string {
	return strings.TrimPrefix(filepath.ToSlash(r.cfg.BundlePath), "/")
}

func (s *bundleState) matches(info fs.FileInfo) bool {
	return s != nil && s.modTime.Equal(info.ModTime()) && s.size == info.Size()
}

func (r *Renderer) statBundle() (fs.FileInfo, error) {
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

func (r *Renderer) readBundle() ([]byte, string, error) {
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

func (r *Renderer) loadState() (*bundleState, error) {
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
		name := r.cfg.BundleName
		if name == "" {
			name = "entry-server.cjs"
		}
		prog, err := goja.Compile(name, string(r.cfg.BundleBytes), false)
		if err != nil {
			return nil, fmt.Errorf("pbssr: compile bundle: %w", err)
		}
		st = &bundleState{
			program: prog,
			idle:    make(chan *pooledVM, r.poolSize()),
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
		return nil, fmt.Errorf("pbssr: compile bundle: %w", err)
	}
	st = &bundleState{
		modTime: info.ModTime(),
		size:    info.Size(),
		program: prog,
		idle:    make(chan *pooledVM, r.poolSize()),
	}
	old := r.state
	r.state = st
	r.bundleReloads.Add(1)
	if old != nil {
		drainIdlePool(old.idle)
	}
	return st, nil
}

func drainIdlePool(ch chan *pooledVM) {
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
func (r *Renderer) Warmup(ctx context.Context, n int) error {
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
		vm := goja.New()
		interrupted := make(chan struct{})
		stopInterrupt := context.AfterFunc(ctx, func() {
			vm.Interrupt(ctx.Err())
			close(interrupted)
		})
		pvm, err := r.newVM(vm, st.program)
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
		pvm.lastUsed = time.Now()
		select {
		case st.idle <- pvm:
		default:
			return nil
		}
	}
	return nil
}

// Close marks the renderer as closed and drains any idle pooled VMs.
// Subsequent Render, RenderContext, Fetch, and Warmup calls return ErrClosed.
func (r *Renderer) Close() error {
	r.closed.Store(true)
	r.mu.RLock()
	st := r.state
	r.mu.RUnlock()
	if st != nil {
		drainIdlePool(st.idle)
	}
	return nil
}

// Stats returns a snapshot of the renderer's runtime counters and idle pool count.
func (r *Renderer) Stats() Stats {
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

func (r *Renderer) newVM(vm *goja.Runtime, prog *goja.Program) (*pooledVM, error) {
	ctx := newVMContext(vm, r.cfg)
	if err := installWebAPIs(vm, ctx); err != nil {
		return nil, fmt.Errorf("pbssr: install web APIs: %w", err)
	}
	if r.cfg.OnInitVM != nil {
		if err := r.cfg.OnInitVM(vm); err != nil {
			return nil, fmt.Errorf("pbssr: init vm hook: %w", err)
		}
	}
	if _, err := vm.RunProgram(prog); err != nil {
		return nil, fmt.Errorf("pbssr: execute bundle: %w", err)
	}
	ctx.snapshotGlobals()

	globalObj := vm.Get(r.cfg.GlobalName)
	if globalObj == nil || goja.IsUndefined(globalObj) || goja.IsNull(globalObj) {
		return nil, fmt.Errorf("pbssr: global %q not found after executing bundle", r.cfg.GlobalName)
	}
	r.vmCreations.Add(1)
	return &pooledVM{vm: vm, ctx: ctx, entry: globalObj.ToObject(vm)}, nil
}

// Render executes the SSR entry point for the given request using a pooled Goja VM.
func (r *Renderer) Render(req RenderRequest) (res *RenderResult, retErr error) {
	return r.RenderContext(context.Background(), req)
}

// RenderContext executes a render until it completes or ctx is canceled.
// In-process handlers must honor the subrequest context to stop work on cancellation.
func (r *Renderer) RenderContext(ctx context.Context, req RenderRequest) (*RenderResult, error) {
	return runWithOptions(r, ctx, req.FreshVM, func(ctx context.Context, pvm *pooledVM) (*RenderResult, error) {
		handler := req.Handler
		if handler == nil {
			handler = r.cfg.Handler
		}
		pvm.ctx.setRequest(ctx, renderLocation(req.CanonicalOrigin, req.URL), req.Headers, handler)
		return pvm.render(r.cfg.RenderFunc, req)
	})
}

// All entry formats share the same deadline, capacity, and VM lifecycle.
func run[T any](r *Renderer, ctx context.Context, execute func(context.Context, *pooledVM) (*T, error)) (res *T, retErr error) {
	return runWithOptions(r, ctx, false, execute)
}

func runWithOptions[T any](r *Renderer, ctx context.Context, freshVM bool, execute func(context.Context, *pooledVM) (*T, error)) (res *T, retErr error) {
	if r.closed.Load() {
		return nil, ErrClosed
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if r.cfg.RenderTimeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, r.cfg.RenderTimeout)
		defer cancel()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if r.slots != nil {
		if r.cfg.AcquireTimeout <= 0 {
			select {
			case r.slots <- struct{}{}:
				defer func() { <-r.slots }()
			default:
				return nil, ErrBusy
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
					return nil, ctx.Err()
				case <-timer.C:
					return nil, ErrBusy
				}
			}
		}
	}
	if r.closed.Load() {
		return nil, ErrClosed
	}
	r.activeRenders.Add(1)
	defer r.activeRenders.Add(-1)
	r.totalRenders.Add(1)

	st, err := r.loadState()
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	var pvm *pooledVM
	var vm *goja.Runtime
	if !freshVM {
		for {
			select {
			case candidate := <-st.idle:
				if r.cfg.MaxIdleTime > 0 && !candidate.lastUsed.IsZero() && time.Since(candidate.lastUsed) > r.cfg.MaxIdleTime {
					r.vmEvictions.Add(1)
					continue
				}
				pvm = candidate
				vm = pvm.vm
			default:
			}
			break
		}
	}
	if vm == nil {
		vm = goja.New()
	}

	interrupted := make(chan struct{})
	stopInterrupt := context.AfterFunc(ctx, func() {
		vm.Interrupt(ctx.Err())
		close(interrupted)
	})
	defer func() {
		if !stopInterrupt() {
			<-interrupted
		}
		if rec := recover(); rec != nil {
			res = nil
			retErr = fmt.Errorf("pbssr: panic during render: %v", rec)
		}
		if pvm != nil && pvm.ctx != nil {
			pvm.ctx.cancelPendingAsync()
		}
		if err := ctx.Err(); err != nil {
			res = nil
			retErr = err
		}
		if retErr == nil && pvm != nil && !freshVM {
			pvm.renders++
			if r.cfg.MaxRendersPerVM > 0 && pvm.renders >= r.cfg.MaxRendersPerVM {
				r.vmRecycles.Add(1)
			} else if !r.closed.Load() {
				pvm.ctx.reset()
				pvm.lastUsed = time.Now()
				select {
				case st.idle <- pvm:
				default:
				}
			}
		}
	}()
	if pvm == nil {
		pvm, err = r.newVM(vm, st.program)
		if err != nil {
			return nil, err
		}
	}

	return execute(ctx, pvm)
}

func (pvm *pooledVM) render(name string, req RenderRequest) (*RenderResult, error) {
	vm := pvm.vm
	nowMs := req.Now
	if nowMs == 0 {
		nowMs = time.Now().UnixMilli()
	}

	input := pvm.vm.NewObject()
	_ = input.Set("url", req.URL)
	_ = input.Set("canonicalOrigin", req.CanonicalOrigin)
	_ = input.Set("now", nowMs)
	auth, err := parseJSON(vm, req.Auth)
	if err != nil {
		return nil, fmt.Errorf("pbssr: encode auth: %w", err)
	}
	_ = input.Set("auth", auth)
	val, err := pvm.call(pvm.entry, name, input)
	if err != nil {
		return nil, err
	}

	obj := val.ToObject(pvm.vm)
	status := http.StatusOK
	if sVal := obj.Get("status"); sVal != nil && !goja.IsUndefined(sVal) && !goja.IsNull(sVal) {
		if n := int(sVal.ToInteger()); n > 0 {
			status = n
		}
	}

	var headHTML string
	if hVal := obj.Get("headHtml"); hVal != nil && !goja.IsUndefined(hVal) && !goja.IsNull(hVal) {
		headHTML = hVal.String()
	}

	var htmlOut string
	if hVal := obj.Get("html"); hVal != nil && !goja.IsUndefined(hVal) && !goja.IsNull(hVal) {
		htmlOut = hVal.String()
	}

	dehydrated, err := stringifyProperty(vm, obj, "dehydratedState")
	if err != nil {
		return nil, err
	}

	return &RenderResult{
		Status:          status,
		HeadHTML:        headHTML,
		HTML:            htmlOut,
		DehydratedState: dehydrated,
	}, nil
}

func (pvm *pooledVM) call(entry *goja.Object, name string, args ...goja.Value) (goja.Value, error) {
	fn, ok := goja.AssertFunction(entry.Get(name))
	if !ok {
		return nil, fmt.Errorf("pbssr: entry %q is not a function", name)
	}
	val, err := fn(entry, args...)
	if err != nil {
		return nil, fmt.Errorf("pbssr: entry %q failed: %w", name, err)
	}
	val, err = pvm.await(val)
	if err != nil {
		return nil, err
	}
	if val == nil || goja.IsUndefined(val) || goja.IsNull(val) {
		return nil, fmt.Errorf("pbssr: entry %q returned no result", name)
	}
	return val, nil
}

func (pvm *pooledVM) await(val goja.Value) (goja.Value, error) {
	if val == nil || goja.IsUndefined(val) || goja.IsNull(val) {
		return val, nil
	}

	var promise *goja.Promise
	if val.ExportType() == reflect.TypeFor[*goja.Promise]() {
		promise = val.Export().(*goja.Promise)
	} else if obj, ok := val.(*goja.Object); ok {
		if _, isFn := goja.AssertFunction(obj.Get("then")); isFn {
			promiseVal := pvm.vm.Get("Promise")
			if promiseVal == nil || goja.IsUndefined(promiseVal) || goja.IsNull(promiseVal) {
				return nil, errors.New("pbssr: Promise unavailable")
			}
			promiseCtor := promiseVal.ToObject(pvm.vm)
			resolveFn, ok := goja.AssertFunction(promiseCtor.Get("resolve"))
			if !ok {
				return nil, errors.New("pbssr: Promise.resolve unavailable")
			}
			resolved, err := resolveFn(promiseCtor, val)
			if err != nil {
				return nil, fmt.Errorf("pbssr: resolve thenable: %w", err)
			}
			if resolved != nil && resolved.ExportType() == reflect.TypeFor[*goja.Promise]() {
				promise = resolved.Export().(*goja.Promise)
			}
		}
	}

	if promise != nil {
		for promise.State() == goja.PromiseStatePending {
			if pvm.ctx.request != nil {
				if err := pvm.ctx.request.Err(); err != nil {
					return nil, err
				}
			}
			if len(pvm.ctx.zeroTimers) > 0 {
				if err := pvm.ctx.drainZeroTimers(func() bool {
					return promise.State() != goja.PromiseStatePending
				}); err != nil {
					return nil, fmt.Errorf("pbssr: timer error: %w", err)
				}
				if promise.State() != goja.PromiseStatePending {
					break
				}
			}
			if pvm.ctx.pendingAsync > 0 && pvm.ctx.asyncDone != nil {
				var done <-chan struct{}
				if pvm.ctx.request != nil {
					done = pvm.ctx.request.Done()
				}
				select {
				case complete := <-pvm.ctx.asyncDone:
					pvm.ctx.pendingAsync--
					complete()
				case <-done:
					return nil, pvm.ctx.request.Err()
				}
				continue
			}
			break
		}
		if pvm.ctx.request != nil {
			if err := pvm.ctx.request.Err(); err != nil {
				return nil, err
			}
		}
		switch promise.State() {
		case goja.PromiseStateFulfilled:
			val = promise.Result()
		case goja.PromiseStateRejected:
			return nil, fmt.Errorf("pbssr: render promise rejected: %v", formatJSValue(promise.Result()))
		case goja.PromiseStatePending:
			return nil, errors.New("pbssr: render promise did not settle synchronously")
		}
	}

	return val, nil
}

func parseJSON(vm *goja.Runtime, value any) (goja.Value, error) {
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

func stringifyProperty(vm *goja.Runtime, obj *goja.Object, name string) (json.RawMessage, error) {
	value := obj.Get(name)
	if value == nil || goja.IsUndefined(value) || goja.IsNull(value) {
		return nil, nil
	}
	jsonObj := vm.Get("JSON").ToObject(vm)
	stringify, ok := goja.AssertFunction(jsonObj.Get("stringify"))
	if !ok {
		return nil, errors.New("pbssr: JSON.stringify unavailable")
	}
	result, err := stringify(jsonObj, value)
	if err != nil {
		return nil, fmt.Errorf("pbssr: stringify %s: %w", name, err)
	}
	if result == nil || goja.IsUndefined(result) {
		return nil, nil
	}
	return json.RawMessage(result.String()), nil
}
