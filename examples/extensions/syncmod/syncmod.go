// Package syncmod demonstrates a synchronous pbssr/runtime.Module with VM-local
// state and explicit OnRunStart, OnRunEnd, OnReset, and OnDispose lifecycle hooks.
package syncmod

import (
	"context"
	"errors"
	"fmt"

	"github.com/dop251/goja"
	"github.com/nedpals/playground/pbssr/runtime"
)

type runTagKey struct{}

// WithRunTag attaches a per-run label to ctx for syncExt.tag().
func WithRunTag(ctx context.Context, tag string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, runTagKey{}, tag)
}

func runTagFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	tag, _ := ctx.Value(runTagKey{}).(string)
	return tag
}

// Options configures the synchronous example module.
type Options struct {
	// Prefix is prepended to values returned by syncExt.tag().
	Prefix string
	// OnEvent optionally records VM lifecycle events ("init", "start", "end",
	// "reset", "dispose") for observability and tests.
	OnEvent func(event string)
}

type module struct {
	opts Options
}

// New constructs a runtime.Module that installs globalThis.syncExt with
// VM-local state isolated per VM and reset cleanly between pooled runs.
func New(opts Options) runtime.Module {
	return &module{opts: opts}
}

// Capabilities implements the optional runtime.CapabilityProvider interface so
// hosts can inspect this extension's installed narrow capability subset without
// creating a VM or executing JavaScript.
func (m *module) Capabilities() []runtime.Capability {
	return []runtime.Capability{{
		ID:     "example.sync_ext",
		Status: runtime.CapabilityPartial,
		Notes:  "syncmod example globalThis.syncExt tag/scratch helpers with VM-local lifecycle state; not a general API",
	}}
}

func (m *module) record(event string) {
	if m.opts.OnEvent != nil {
		m.opts.OnEvent(event)
	}
}

type vmState struct {
	runCount int
	runTag   string
	scratch  map[string]string
	disposed bool
}

// InitVM implements runtime.Module.
func (m *module) InitVM(v *runtime.VM) error {
	if v == nil || v.Goja() == nil {
		return errors.New("syncmod: nil runtime VM")
	}

	// Keep mutable state strictly VM-local inside InitVM closures.
	state := &vmState{
		scratch: make(map[string]string),
	}

	// Register OnDispose immediately after acquiring VM-owned state so even a
	// partial InitVM failure cleans up deterministically.
	v.OnDispose(func() {
		clear(state.scratch)
		state.runTag = ""
		state.disposed = true
		m.record("dispose")
	})

	v.OnRunStart(func(ctx context.Context) error {
		state.runCount++
		state.runTag = runTagFromContext(ctx)
		m.record("start")
		return nil
	})

	v.OnRunEnd(func() {
		state.runTag = ""
		m.record("end")
	})

	v.OnReset(func() {
		clear(state.scratch)
		m.record("reset")
	})

	gojaVM := v.Goja()
	obj := gojaVM.NewObject()
	if err := obj.Set("tag", func(call goja.FunctionCall) goja.Value {
		if !v.InRun() {
			panic(gojaVM.NewTypeError("syncExt.tag: requires an active run"))
		}
		input := ""
		if len(call.Arguments) > 0 && !goja.IsUndefined(call.Arguments[0]) && !goja.IsNull(call.Arguments[0]) {
			input = call.Arguments[0].String()
		}
		label := state.runTag
		if label == "" {
			label = "default"
		}
		return gojaVM.ToValue(fmt.Sprintf("%s:%s:%s", m.opts.Prefix, label, input))
	}); err != nil {
		return err
	}
	if err := obj.Set("runCount", func(goja.FunctionCall) goja.Value {
		return gojaVM.ToValue(state.runCount)
	}); err != nil {
		return err
	}
	if err := obj.Set("putScratch", func(call goja.FunctionCall) goja.Value {
		if !v.InRun() {
			panic(gojaVM.NewTypeError("syncExt.putScratch: requires an active run"))
		}
		if len(call.Arguments) < 2 {
			panic(gojaVM.NewTypeError("syncExt.putScratch: key and value required"))
		}
		state.scratch[call.Arguments[0].String()] = call.Arguments[1].String()
		return goja.Undefined()
	}); err != nil {
		return err
	}
	if err := obj.Set("getScratch", func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) < 1 {
			return goja.Null()
		}
		val, ok := state.scratch[call.Arguments[0].String()]
		if !ok {
			return goja.Null()
		}
		return gojaVM.ToValue(val)
	}); err != nil {
		return err
	}

	if err := gojaVM.Set("syncExt", obj); err != nil {
		return err
	}
	m.record("init")
	return nil
}
