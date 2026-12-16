// Package asyncmod demonstrates an asynchronous pbssr/runtime.Module that
// executes Go I/O off the Goja goroutine via VM.DispatchAsync, honors
// request context cancellation and worker bounds, and never touches
// *goja.Runtime from background goroutines.
package asyncmod

import (
	"context"
	"errors"
	"maps"
	"sync"

	"github.com/dop251/goja"
	"github.com/nedpals/playground/pbssr/runtime"
)

// ErrNotFound is returned when a key does not exist in the Store.
var ErrNotFound = errors.New("asyncmod: key not found")

// Store is a concurrency-safe Go data source accessed from worker goroutines.
type Store interface {
	Get(ctx context.Context, key string) (string, error)
}

// StoreFunc adapts a function to Store.
type StoreFunc func(ctx context.Context, key string) (string, error)

// Get calls f(ctx, key).
func (f StoreFunc) Get(ctx context.Context, key string) (string, error) {
	return f(ctx, key)
}

// MemoryStore is a minimal thread-safe in-memory Store.
type MemoryStore struct {
	mu   sync.RWMutex
	data map[string]string
}

// NewMemoryStore creates a MemoryStore populated with a defensive copy of initial.
func NewMemoryStore(initial map[string]string) *MemoryStore {
	return &MemoryStore{data: maps.Clone(initial)}
}

// Get reads key while respecting ctx cancellation.
func (s *MemoryStore) Get(ctx context.Context, key string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	s.mu.RLock()
	val, ok := s.data[key]
	s.mu.RUnlock()
	if !ok {
		return "", ErrNotFound
	}
	return val, nil
}

type module struct {
	store Store
}

// New constructs a runtime.Module installing globalThis.asyncKV.get(key, opts?).
func New(store Store) runtime.Module {
	return &module{store: store}
}

// Capabilities implements the optional runtime.CapabilityProvider interface so
// hosts can inspect this extension's installed narrow capability subset without
// creating a VM or executing JavaScript.
func (m *module) Capabilities() []runtime.Capability {
	return []runtime.Capability{{
		ID:     "example.async_kv",
		Status: runtime.CapabilityPartial,
		Notes:  "asyncmod example asyncKV.get(key, opts?) promise helper backed by DispatchAsync with AbortSignal cancellation",
	}}
}

// InitVM implements runtime.Module.
func (m *module) InitVM(v *runtime.VM) error {
	if v == nil || v.Goja() == nil {
		return errors.New("asyncmod: nil runtime VM")
	}
	if m.store == nil {
		return errors.New("asyncmod: nil store")
	}

	var cleanups []func()
	v.OnRunEnd(func() {
		for _, fn := range cleanups {
			fn()
		}
		cleanups = nil
	})

	gojaVM := v.Goja()
	obj := gojaVM.NewObject()
	if err := obj.Set("get", func(call goja.FunctionCall) goja.Value {
		// Copy JS inputs to Go values immediately on the owning goroutine.
		if len(call.Arguments) < 1 || goja.IsUndefined(call.Arguments[0]) || goja.IsNull(call.Arguments[0]) {
			promise, _, reject := gojaVM.NewPromise()
			_ = reject(gojaVM.NewTypeError("asyncKV.get: key is required"))
			return gojaVM.ToValue(promise)
		}
		key := call.Arguments[0].String()

		var signal *goja.Object
		if len(call.Arguments) > 1 && !goja.IsUndefined(call.Arguments[1]) && !goja.IsNull(call.Arguments[1]) {
			if optsObj, ok := call.Arguments[1].(*goja.Object); ok {
				if sigVal := optsObj.Get("signal"); sigVal != nil && !goja.IsUndefined(sigVal) && !goja.IsNull(sigVal) {
					if sigObj, ok := sigVal.(*goja.Object); ok {
						signal = sigObj
					}
				}
			}
		}

		promise, resolve, reject := gojaVM.NewPromise()
		if signal != nil && signal.Get("aborted").ToBoolean() {
			_ = reject(gojaVM.NewGoError(context.Canceled))
			return gojaVM.ToValue(promise)
		}

		subCtx := v.SubContext()
		var detach func()

		cancel, err := v.DispatchAsync(func(ctx context.Context) func() {
			// Worker goroutine: Go data ONLY. Never touch gojaVM or v here.
			val, getErr := m.store.Get(ctx, key)
			return func() {
				// Completion runs back on the VM owner goroutine (or is dropped
				// automatically if the run ended, timed out, or was canceled).
				if detach != nil {
					detach()
				}
				if getErr != nil {
					_ = reject(gojaVM.NewGoError(getErr))
					return
				}
				_ = resolve(val)
			}
		})
		if err != nil {
			_ = reject(gojaVM.NewGoError(err))
			return gojaVM.ToValue(promise)
		}

		if signal != nil {
			if addListener, ok := goja.AssertFunction(signal.Get("addEventListener")); ok {
				removeListener, _ := goja.AssertFunction(signal.Get("removeEventListener"))
				var listener goja.Value
				detach = func() {
					if removeListener != nil && listener != nil {
						_, _ = removeListener(signal, gojaVM.ToValue("abort"), listener)
						listener = nil
					}
				}
				listener = gojaVM.ToValue(func(goja.FunctionCall) goja.Value {
					// Ignore retained AbortSignal events after the run ends.
					if subCtx.Err() != nil {
						return goja.Undefined()
					}
					detach()
					cancel()
					_ = reject(gojaVM.NewGoError(context.Canceled))
					return goja.Undefined()
				})
				_, _ = addListener(signal, gojaVM.ToValue("abort"), listener)
				cleanups = append(cleanups, detach)
			}
		}

		return gojaVM.ToValue(promise)
	}); err != nil {
		return err
	}

	return gojaVM.Set("asyncKV", obj)
}
