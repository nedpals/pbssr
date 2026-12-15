// Package kvmod demonstrates a named native import ("app:kv") backed by a
// per-runtime CommonJS registry via nodejs.Options.NativeModules.
package kvmod

import (
	"maps"
	"sync"

	"github.com/dop251/goja"
	"github.com/dop251/goja_nodejs/require"
)

// ModuleName is the explicit specifier bridged from `import { get, has } from "app:kv"`
// to `require("app:kv")` in the compiled ES2020 IIFE bundle.
const ModuleName = "app:kv"

// Store is a thread-safe Go key-value store exposed through "app:kv".
type Store interface {
	Get(key string) (string, bool, error)
}

// MemoryStore is a concurrency-safe in-memory implementation of Store.
type MemoryStore struct {
	mu   sync.RWMutex
	data map[string]string
}

// NewMemoryStore creates a MemoryStore initialized with a copy of initial.
func NewMemoryStore(initial map[string]string) *MemoryStore {
	return &MemoryStore{data: maps.Clone(initial)}
}

// Get returns the value for key if present.
func (s *MemoryStore) Get(key string) (string, bool, error) {
	s.mu.RLock()
	val, ok := s.data[key]
	s.mu.RUnlock()
	return val, ok, nil
}

// Loader returns a per-runtime require.ModuleLoader suitable for
// nodejs.Options.NativeModules[kvmod.ModuleName].
//
// It never touches goja_nodejs's global package-level registry.
func Loader(store Store) require.ModuleLoader {
	return func(vm *goja.Runtime, module *goja.Object) {
		if store == nil {
			panic(vm.NewTypeError(`pbssr: native module "app:kv" store is not configured`))
		}
		exports := module.Get("exports").(*goja.Object)
		_ = exports.Set("get", func(call goja.FunctionCall) goja.Value {
			promise, resolve, reject := vm.NewPromise()
			if len(call.Arguments) < 1 || goja.IsUndefined(call.Arguments[0]) || goja.IsNull(call.Arguments[0]) {
				_ = reject(vm.NewTypeError(`app:kv get(key): key is required`))
				return vm.ToValue(promise)
			}
			val, ok, err := store.Get(call.Arguments[0].String())
			if err != nil {
				_ = reject(vm.NewGoError(err))
				return vm.ToValue(promise)
			}
			if !ok {
				_ = resolve(goja.Null())
				return vm.ToValue(promise)
			}
			_ = resolve(val)
			return vm.ToValue(promise)
		})
		_ = exports.Set("has", func(call goja.FunctionCall) goja.Value {
			if len(call.Arguments) < 1 || goja.IsUndefined(call.Arguments[0]) || goja.IsNull(call.Arguments[0]) {
				return vm.ToValue(false)
			}
			_, ok, err := store.Get(call.Arguments[0].String())
			if err != nil {
				panic(vm.NewGoError(err))
			}
			return vm.ToValue(ok)
		})
	}
}
