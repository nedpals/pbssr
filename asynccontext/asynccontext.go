// Package asynccontext provides an optional, minimal AsyncLocalStorage
// implementation for pbssr/runtime wired into Goja's AsyncContextTracker and
// pbssr/runtime's timers, MessageChannel, and DispatchAsync boundaries.
//
// Supported JavaScript API surface:
//   - new AsyncLocalStorage()
//   - als.run(store, callback, ...args)
//   - als.getStore()
//
// Unsupported Node.js async_hooks APIs (intentionally omitted rather than
// partially stubbed): enterWith, exit, disable, AsyncLocalStorage.bind,
// AsyncLocalStorage.snapshot, AsyncResource, createHook, executionAsyncId,
// triggerAsyncId, and asyncWrapProviders.
//
// Security boundary notice: AsyncLocalStorage is a propagation convenience for
// request-scoped values across async continuations. It is NOT a security
// isolation boundary. Authenticated or private requests still require fresh VMs;
// see the [security guide].
//
// # Ownership, Concurrency & Zero-Value Behavior
//
// [New] returns a stateless [runtime.Module] safe to attach to any [runtime.Runtime].
// Each initialized [runtime.VM] owns its own generation-tagged AsyncContextTracker
// state cleared on run boundaries, reset, recycle, and disposal.
//
// # Failure Semantics
//
// Registering a second AsyncContextProvider on the same VM fails initialization
// with [runtime.ErrDuplicateAsyncContextProvider].
//
// [security guide]: https://github.com/nedpals/pbssr/blob/main/guides/security.md
package asynccontext

import (
	"context"
	"errors"
	"fmt"
	"maps"

	"github.com/dop251/goja"
	"github.com/nedpals/playground/pbssr/runtime"
)

// storageID uniquely identifies one JS AsyncLocalStorage instance within a VM
// without retaining short-lived instances in a Go map.
type storageID uint64

// frame is an immutable copy-on-write binding table from AsyncLocalStorage
// instance identity to its active JS value. Frames are never mutated after
// creation so sibling async branches (e.g. Promise.all) cannot clobber each
// other.
type frame map[storageID]goja.Value

type vmState struct {
	nextID  storageID
	current frame
	// streamFrame retains the most recent run-scoped frame so host-driven lazy
	// stream pulls/cancellation within the same run can be resumed under the
	// request scope. It is cleared on run start/end/reset/dispose.
	streamFrame frame
}

func (s *vmState) Capture() any {
	if len(s.current) == 0 {
		return nil
	}
	return s.current
}

// CaptureStreamContext implements runtime.StreamContextProvider.
func (s *vmState) CaptureStreamContext() any {
	if len(s.streamFrame) == 0 {
		return nil
	}
	return s.streamFrame
}

func (s *vmState) Restore(snapshot any) func() {
	prev := s.current
	if f, ok := snapshot.(frame); ok {
		s.current = f
	} else {
		s.current = nil
	}
	return func() {
		s.current = prev
	}
}

func (s *vmState) clear() {
	s.current = nil
	s.streamFrame = nil
}

func (s *vmState) clearStream() {
	s.streamFrame = nil
}

func (s *vmState) with(key storageID, val goja.Value) frame {
	next := make(frame, len(s.current)+1)
	maps.Copy(next, s.current)
	next[key] = val
	return next
}

// Module is a runtime.Module that attaches optional AsyncLocalStorage support
// to each VM and exposes globalThis.AsyncLocalStorage.
//
// For Node-style require("node:async_hooks") / require("async_hooks") without
// exposing a global constructor, use nodejs.New(nodejs.Options{EnableAsyncLocalStorage: true})
// or call Attach directly from a custom runtime.Module.
type Module struct{}

// Capabilities declares the narrow AsyncLocalStorage subset installed by this
// package. It intentionally does not claim full Node.js async_hooks support.
func Capabilities() []runtime.Capability {
	return []runtime.Capability{{
		ID:     "node.async_local_storage.run",
		Status: runtime.CapabilityPartial,
		Notes:  "minimal AsyncLocalStorage run/getStore wired into Goja promises, timers, MessageChannel, and DispatchAsync; not full node:async_hooks",
	}}
}

// Capabilities implements the optional runtime.CapabilityProvider interface.
func (m *Module) Capabilities() []runtime.Capability {
	return Capabilities()
}

// New returns a runtime.Module that installs globalThis.AsyncLocalStorage and
// registers its AsyncContextProvider on each VM.
func New() *Module {
	return &Module{}
}

// Enable installs globalThis.AsyncLocalStorage on v.
func Enable(v *runtime.VM) error {
	return New().InitVM(v)
}

// InitVM implements runtime.Module.
func (m *Module) InitVM(v *runtime.VM) error {
	ctor, err := Attach(v)
	if err != nil {
		return err
	}
	return v.Goja().Set("AsyncLocalStorage", ctor)
}

// Attach registers an AsyncLocalStorage AsyncContextProvider on v and returns
// the per-VM AsyncLocalStorage JavaScript constructor without mutating
// globalThis.
//
// Calling Attach on a VM that already has an AsyncContextProvider fails with
// an error wrapping runtime.ErrDuplicateAsyncContextProvider.
func Attach(v *runtime.VM) (*goja.Object, error) {
	if v == nil || v.Goja() == nil {
		return nil, errors.New("pbssr/asynccontext: nil runtime VM")
	}

	vm := v.Goja()
	state := &vmState{}
	ctor, err := buildConstructor(vm, state)
	if err != nil {
		return nil, fmt.Errorf("pbssr/asynccontext: build constructor: %w", err)
	}

	if err := v.SetAsyncContextProvider(state); err != nil {
		return nil, fmt.Errorf("pbssr/asynccontext: register provider: %w", err)
	}

	v.OnRunStart(func(context.Context) error {
		state.clearStream()
		return nil
	})
	v.OnRunEnd(state.clear)
	v.OnReset(state.clear)
	v.OnDispose(state.clear)

	return ctor, nil
}

var compiledALSFactory = goja.MustCompile("pbssr-asynccontext/als.js", `
(function(initInstance, getStoreFn, runFn) {
  return class AsyncLocalStorage {
    constructor() {
      initInstance(this);
    }
    getStore() {
      return getStoreFn.call(this);
    }
    run(store, callback) {
      return runFn.apply(this, arguments);
    }
  };
})
`, false)

func buildConstructor(vm *goja.Runtime, state *vmState) (*goja.Object, error) {
	idSym := goja.NewSymbol("pbssr.asynccontext.id")

	extractKey := func(this goja.Value, method string) storageID {
		obj, ok := this.(*goja.Object)
		if !ok || obj == nil {
			panic(vm.NewTypeError("AsyncLocalStorage.prototype.%s requires an AsyncLocalStorage receiver", method))
		}
		raw := obj.GetSymbol(idSym)
		if raw == nil || goja.IsUndefined(raw) {
			panic(vm.NewTypeError("AsyncLocalStorage.prototype.%s requires an AsyncLocalStorage receiver", method))
		}
		key, ok := raw.Export().(storageID)
		if !ok || key == 0 {
			panic(vm.NewTypeError("AsyncLocalStorage.prototype.%s requires an AsyncLocalStorage receiver", method))
		}
		return key
	}

	initInstance := func(call goja.FunctionCall) goja.Value {
		obj, ok := call.Argument(0).(*goja.Object)
		if !ok || obj == nil {
			panic(vm.NewTypeError("AsyncLocalStorage constructor requires an object receiver"))
		}
		state.nextID++
		key := state.nextID
		if err := obj.DefineDataPropertySymbol(
			idSym,
			vm.ToValue(key),
			goja.FLAG_FALSE, // writable
			goja.FLAG_FALSE, // configurable
			goja.FLAG_FALSE, // enumerable
		); err != nil {
			panic(err)
		}
		return goja.Undefined()
	}

	getStoreFn := func(call goja.FunctionCall) goja.Value {
		key := extractKey(call.This, "getStore")
		if state.current == nil {
			return goja.Undefined()
		}
		val, ok := state.current[key]
		if !ok || val == nil {
			return goja.Undefined()
		}
		return val
	}

	runFn := func(call goja.FunctionCall) goja.Value {
		key := extractKey(call.This, "run")
		storeVal := call.Argument(0)
		fn, ok := goja.AssertFunction(call.Argument(1))
		if !ok {
			panic(vm.NewTypeError("AsyncLocalStorage.prototype.run: callback must be a function"))
		}
		var fnArgs []goja.Value
		if len(call.Arguments) > 2 {
			fnArgs = call.Arguments[2:]
		}

		prev := state.current
		next := state.with(key, storeVal)
		state.current = next
		state.streamFrame = next
		defer func() {
			state.current = prev
		}()

		res, err := fn(goja.Undefined(), fnArgs...)
		if err != nil {
			panic(err)
		}
		return res
	}

	factoryVal, err := vm.RunProgram(compiledALSFactory)
	if err != nil {
		return nil, err
	}
	factoryFn, ok := goja.AssertFunction(factoryVal)
	if !ok {
		return nil, errors.New("AsyncLocalStorage factory is not callable")
	}
	ctorVal, err := factoryFn(
		goja.Undefined(),
		vm.ToValue(initInstance),
		vm.ToValue(getStoreFn),
		vm.ToValue(runFn),
	)
	if err != nil {
		return nil, err
	}
	ctorObj, ok := ctorVal.(*goja.Object)
	if !ok || ctorObj == nil {
		return nil, errors.New("AsyncLocalStorage factory did not return a constructor object")
	}
	return ctorObj, nil
}
