// Package runtime provides a general-purpose, pooled Goja ECMAScript 2020
// execution engine with Web Platform APIs, execution-scoped timers, and bounded
// asynchronous Go-to-JS dispatch.
//
// # Ownership & Concurrency
//
// A [Runtime] owns its compiled bundle revisions, bounded VM pool, and idle
// reclamation state; callers must call Close or Shutdown when done. [Runtime]
// methods are safe for concurrent use. A [VM] is exclusively owned by a single
// goroutine during Run or lifecycle callbacks—never share *VM, *goja.Runtime,
// goja.Value, or slices returned by [ExtractBytes] across goroutines or beyond
// the owning callback. [VM.DispatchAsync] workers run concurrently in Go and
// must communicate back to the VM owner exclusively via their returned
// completion closure.
//
// # Zero-Value Behavior
//
// Zero-value [Config] selects documented bounded defaults (pool size, concurrency,
// render timeout, timer/async limits, and global cleanup enabled). Zero-value
// [RunOptions] and [CallOptions] execute in a fresh single-use VM ([AllowPooledVM: false])
// with the runtime's default RenderTimeout; pooled reuse requires explicit opt-in.
// Negative numeric bounds fail ValidateConfig unless set to [NoTimeout] or [Unlimited].
//
// # Failure Semantics
//
// [New] and [NewWithEntryCheck] initialize lazily; invalid configuration,
// missing bundles, or failed entry checks are reported on Validate, Warmup,
// CheckedRevision, Run, Call, or Invoke without replacing an already-published
// active revision. Panics in JS initialization, execution, or hooks are
// converted to errors, and errors preserve sentinel identity for
// [ErrInvalidConfig], [ErrBundleNotFound], [ErrBundleTooLarge], [ErrBusy],
// [ErrClosed], [ErrTimerTickLimit], [ErrNoActiveRun], and [*JSError].
package runtime
