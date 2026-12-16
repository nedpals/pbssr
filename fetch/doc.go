// Package fetch implements a bolt-on Web Fetch API module (fetch, Headers,
// FormData, Request, Response, and location) for [runtime.Runtime].
//
// # Ownership & Concurrency
//
// [Module] is stateless across runs once configured and is safe to attach to a
// [runtime.Runtime] shared by concurrent goroutines. Per-request state
// ([RequestScope]) is passed via [WithRequest] on the execution's
// context.Context and is never shared across concurrent or sequential runs.
// Subrequests dispatched by JS Promise.all execute concurrently in Go via
// VM.DispatchAsync while JS settlement remains single-threaded on the VM owner.
//
// # Zero-Value Behavior
//
// Zero-value [Config] disables both in-process and outbound fetch (default-deny)
// and applies documented defaults for subrequest count (32), request/response
// body limits (1 MiB / 8 MiB), redirect hops (5), and header limits (64 KiB).
// Negative bounds fail [Config.ValidateConfig] unless set to [runtime.Unlimited].
//
// # Failure Semantics
//
// Calling fetch() without an active [RequestScope] or with a disallowed route,
// blocked private/loopback outbound IP, or exceeded limit rejects the JS
// Promise with a descriptive error and emits a structured [runtime.DecisionEvent]
// when an Observer is configured. Go-level validation and limit errors wrap
// [runtime.ErrInvalidConfig], [ErrFetchLimitExceeded], [ErrFetchConcurrency],
// [ErrRequestBodyTooLarge], or [ErrResponseBodyTooLarge].
package fetch
