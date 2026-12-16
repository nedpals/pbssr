// Package runtimetest provides thin, composable testing.TB helpers over real
// pbssr/runtime execution without inventing a test framework or mocking Goja.
//
// Helpers preserve production security defaults, register deterministic
// cleanup on testing.TB, return ordinary Go and pbssr/runtime values (never
// leaking *goja.Runtime or goja.Value past VM ownership), and support both
// explicit fresh-VM and pooled-VM test scenarios.
//
// # Fresh VMs vs Pooled VMs
//
// Choose execution modes according to the isolation guarantee under test:
//
//   - Fresh VMs (CallFresh, InvokeFresh, CallBytesFresh, ScenarioFresh):
//     required for sensitive, authenticated, or tenant-scoped workloads. Each
//     run executes in a single-use Goja heap and invokes module OnDispose hooks
//     immediately on exit, preventing module-scoped JS closures or singleton
//     caches from leaking across runs. Go stores and native extensions remain
//     shared across VMs unless isolated by the caller.
//   - Pooled VMs (CallPooled, InvokePooled, CallBytesPooled, ScenarioCold,
//     ScenarioWarm, ScenarioReused, ScenarioConcurrent): appropriate only for
//     audited pure/public workloads and for testing module OnReset, global and
//     storage cleanup, warmup, recycling, and concurrent runtime behavior.
//
// # Snippet Evaluation
//
// SnippetBundle, Eval, EvalRaw, EvalBytes, and Exec execute JavaScript snippet
// bodies by wrapping them inside an explicit ES2020 `async function()` entry
// (`__PB_SSR__.__eval__`) and settling the returned Promise through the real
// runtime.VM.Await loop (microtasks, execution-scoped timers, and
// TryDispatchAsync workers). They do not simulate or claim ECMAScript top-level
// `await` support in Goja.
package runtimetest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"testing/fstest"
	"time"

	"github.com/nedpals/playground/pbssr/runtime"
)

const (
	// DefaultTimeout bounds contexts created by Context and nil-context Eval calls.
	DefaultTimeout = 5 * time.Second

	// DefaultShutdownTimeout bounds deterministic runtime drain during tb.Cleanup
	// and Shutdown.
	DefaultShutdownTimeout = 5 * time.Second

	// SnippetEntry is the entry method name exposed by SnippetBundle.
	SnippetEntry = "__eval__"
)

// Context returns a bounded context derived from tb.Context() with
// DefaultTimeout and registers cancellation in tb.Cleanup.
func Context(tb testing.TB) context.Context {
	tb.Helper()
	return ContextWithTimeout(tb, DefaultTimeout)
}

// ContextWithTimeout returns a context derived from tb.Context() bounded by
// timeout (when timeout > 0) and registers cancellation in tb.Cleanup.
func ContextWithTimeout(tb testing.TB, timeout time.Duration) context.Context {
	tb.Helper()
	base := tb.Context()
	if timeout <= 0 {
		return base
	}
	ctx, cancel := context.WithTimeout(base, timeout)
	tb.Cleanup(cancel)
	return ctx
}

// New constructs a real *runtime.Runtime with cfg's production defaults intact
// and registers deterministic shutdown/close cleanup on tb.Cleanup.
//
// Because testing.TB.Context is canceled before tb.Cleanup executes, cleanup
// drains active runs, workers, and idle VM OnDispose hooks under a bounded
// background context so disposal completes deterministically before the test
// or subtest returns.
func New(tb testing.TB, cfg runtime.Config) *runtime.Runtime {
	tb.Helper()
	rt := runtime.New(cfg)
	tb.Cleanup(func() {
		shutdownRuntime(rt)
	})
	return rt
}

func shutdownRuntime(rt *runtime.Runtime) {
	if rt == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), DefaultShutdownTimeout)
	defer cancel()
	if errors.Is(rt.Shutdown(ctx), context.DeadlineExceeded) {
		// Shutdown already triggered cancellation of active operations on timeout;
		// allow cooperative workers a short grace window to exit cleanly.
		drainCtx, drainCancel := context.WithTimeout(context.Background(), time.Second)
		defer drainCancel()
		_ = rt.Shutdown(drainCtx)
	}
}

// BundleSource returns an in-memory runtime.Bundle from inline JavaScript
// source text. An empty name defaults to "test.cjs".
func BundleSource(name, source string) runtime.Bundle {
	if name == "" {
		name = "test.cjs"
	}
	return runtime.BundleBytes(name, []byte(source))
}

// MapFS constructs an in-memory fstest.MapFS from relative slash-separated
// file paths and UTF-8 contents.
func MapFS(files map[string]string) fstest.MapFS {
	mfs := make(fstest.MapFS, len(files))
	for name, content := range files {
		mfs[name] = &fstest.MapFile{
			Data: []byte(content),
			Mode: 0o644,
		}
	}
	return mfs
}

// BundleMapFS constructs an in-memory fstest.MapFS from files and returns a
// runtime.Bundle reading entryPath (and any sibling external source maps) from
// that filesystem.
func BundleMapFS(files map[string]string, entryPath string) runtime.Bundle {
	return runtime.BundleFS(MapFS(files), entryPath)
}

// SnippetBundle wraps a JavaScript function body in an explicit ES2020 async
// entry function on globalThis.__PB_SSR__.__eval__ (SnippetEntry).
//
// Inside body, `await`, `return`, `throw`, and positional `arguments` work
// through real Goja Promise settlement without claiming top-level await.
// An empty name defaults to "snippet.cjs".
func SnippetBundle(name, body string) runtime.Bundle {
	return snippetBundle(name, "", body)
}

func snippetBundle(name, globalName, body string) runtime.Bundle {
	if name == "" {
		name = "snippet.cjs"
	}
	if globalName == "" {
		globalName = "__PB_SSR__"
	}
	wrapped := fmt.Sprintf("globalThis[%q] = {\n  %s: async function() {\n%s\n  }\n};\n", globalName, SnippetEntry, body)
	return runtime.BundleBytes(name, []byte(wrapped))
}

// Validate runs rt.Validate with a bounded test context and fails tb on error.
func Validate(tb testing.TB, rt *runtime.Runtime) {
	tb.Helper()
	if err := rt.Validate(Context(tb)); err != nil {
		tb.Fatalf("runtime.Validate: %v", err)
	}
}

// Warmup runs rt.Warmup(ctx, n) with a bounded test context and fails tb on error.
func Warmup(tb testing.TB, rt *runtime.Runtime, n int) {
	tb.Helper()
	if err := rt.Warmup(Context(tb), n); err != nil {
		tb.Fatalf("runtime.Warmup(%d): %v", n, err)
	}
}

// Shutdown drains and closes rt deterministically under a bounded context and
// fails tb on error. Useful when a test wants to assert OnDispose or closed
// lifecycle events before returning.
func Shutdown(tb testing.TB, rt *runtime.Runtime) {
	tb.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), DefaultShutdownTimeout)
	defer cancel()
	if err := rt.Shutdown(ctx); err != nil {
		tb.Fatalf("runtime.Shutdown: %v", err)
	}
}

func evalContext(tb testing.TB, ctx context.Context) context.Context {
	tb.Helper()
	if ctx != nil {
		return ctx
	}
	return Context(tb)
}

func newEvalRuntime(cfg runtime.Config, body string) *runtime.Runtime {
	cfg.Bundle = snippetBundle("snippet.cjs", cfg.GlobalName, body)
	return runtime.New(cfg)
}

// Eval evaluates body inside an explicit ES2020 async function wrapper on a
// real fresh Goja VM, awaits any returned Promise, JSON-decodes the result into
// Out, and shuts down the ephemeral runtime before returning.
//
// When ctx is nil, a bounded Context(tb) is used. Returned values are ordinary
// Go types completely detached from the disposed VM.
func Eval[Out any](tb testing.TB, ctx context.Context, cfg runtime.Config, body string, args ...any) (Out, error) {
	tb.Helper()
	rt := newEvalRuntime(cfg, body)
	defer shutdownRuntime(rt)
	return runtime.CallWithOptions[Out](rt, evalContext(tb, ctx), runtime.CallOptions{FreshVM: true}, SnippetEntry, args...)
}

// EvalRaw evaluates body inside an explicit ES2020 async function wrapper on a
// real fresh Goja VM and returns the JSON-encoded result (nil for undefined,
// "null" for null), shutting down the ephemeral runtime before returning.
func EvalRaw(tb testing.TB, ctx context.Context, cfg runtime.Config, body string, args ...any) (json.RawMessage, error) {
	tb.Helper()
	rt := newEvalRuntime(cfg, body)
	defer shutdownRuntime(rt)
	return rt.CallWithOptions(evalContext(tb, ctx), runtime.CallOptions{FreshVM: true}, SnippetEntry, args...)
}

// EvalBytes evaluates body inside an explicit ES2020 async function wrapper on a
// real fresh Goja VM and returns a Go-owned copy of the returned ArrayBuffer,
// typed array, or DataView bytes, shutting down the ephemeral runtime before
// returning.
func EvalBytes(tb testing.TB, ctx context.Context, cfg runtime.Config, body string, args ...any) ([]byte, error) {
	tb.Helper()
	rt := newEvalRuntime(cfg, body)
	defer shutdownRuntime(rt)
	return rt.CallBytesWithOptions(evalContext(tb, ctx), runtime.CallOptions{FreshVM: true}, SnippetEntry, args...)
}

// Exec evaluates body inside an explicit ES2020 async function wrapper on a
// real fresh Goja VM for its side effects (skipping result serialization) and
// shuts down the ephemeral runtime before returning.
func Exec(tb testing.TB, ctx context.Context, cfg runtime.Config, body string, args ...any) error {
	tb.Helper()
	rt := newEvalRuntime(cfg, body)
	defer shutdownRuntime(rt)
	return rt.InvokeWithOptions(evalContext(tb, ctx), runtime.CallOptions{FreshVM: true}, SnippetEntry, args...)
}

// RunFresh executes fn on a single-use fresh VM. Use for sensitive or
// tenant-scoped workloads that require JS heap isolation across runs.
func RunFresh(rt *runtime.Runtime, ctx context.Context, fn func(context.Context, *runtime.VM) error) error {
	return rt.Run(ctx, runtime.RunOptions{FreshVM: true}, fn)
}

// RunPooled executes fn on a pooled VM (reusing an idle VM when available).
// Use only for audited pure/public workloads.
func RunPooled(rt *runtime.Runtime, ctx context.Context, fn func(context.Context, *runtime.VM) error) error {
	return rt.Run(ctx, runtime.RunOptions{AllowPooledVM: true}, fn)
}

// CallFresh invokes method on a single-use fresh VM and JSON-decodes the result
// into Out. Use for sensitive or tenant-scoped workloads that require JS heap
// isolation across runs.
func CallFresh[Out any](rt *runtime.Runtime, ctx context.Context, method string, args ...any) (Out, error) {
	return runtime.CallWithOptions[Out](rt, ctx, runtime.CallOptions{FreshVM: true}, method, args...)
}

// CallPooled invokes method on a pooled VM (reusing an idle VM when available)
// and JSON-decodes the result into Out. Use only for audited pure/public
// workloads.
func CallPooled[Out any](rt *runtime.Runtime, ctx context.Context, method string, args ...any) (Out, error) {
	return runtime.CallWithOptions[Out](rt, ctx, runtime.CallOptions{AllowPooledVM: true}, method, args...)
}

// CallBytesFresh invokes method on a single-use fresh VM and returns a Go-owned
// copy of its returned binary view or ArrayBuffer.
func CallBytesFresh(rt *runtime.Runtime, ctx context.Context, method string, args ...any) ([]byte, error) {
	return rt.CallBytesWithOptions(ctx, runtime.CallOptions{FreshVM: true}, method, args...)
}

// CallBytesPooled invokes method on a pooled VM and returns a Go-owned copy of
// its returned binary view or ArrayBuffer.
func CallBytesPooled(rt *runtime.Runtime, ctx context.Context, method string, args ...any) ([]byte, error) {
	return rt.CallBytesWithOptions(ctx, runtime.CallOptions{AllowPooledVM: true}, method, args...)
}

// InvokeFresh invokes method on a single-use fresh VM for its side effects.
func InvokeFresh(rt *runtime.Runtime, ctx context.Context, method string, args ...any) error {
	return rt.InvokeWithOptions(ctx, runtime.CallOptions{FreshVM: true}, method, args...)
}

// InvokePooled invokes method on a pooled VM for its side effects.
func InvokePooled(rt *runtime.Runtime, ctx context.Context, method string, args ...any) error {
	return rt.InvokeWithOptions(ctx, runtime.CallOptions{AllowPooledVM: true}, method, args...)
}
