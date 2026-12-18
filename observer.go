package pbssr

import (
	"log/slog"

	"github.com/nedpals/playground/pbssr/runtime"
)

// DecisionEventKind identifies the policy or lifecycle domain of a DecisionEvent.
type DecisionEventKind = runtime.DecisionEventKind

const (
	EventIsolationDecision = runtime.EventIsolationDecision
	EventCacheDecision     = runtime.EventCacheDecision
	EventFetchDecision     = runtime.EventFetchDecision
	EventFallbackDecision  = runtime.EventFallbackDecision
	EventLifecycle         = runtime.EventLifecycle
)

// DecisionEvent is a bounded, redacted record of a policy or lifecycle decision.
// For EventIsolationDecision, Outcome names the VM mode. Reasons starts with
// "explicit" or "adaptive", TargetKind identifies the mode or Auto branch, and
// Reason records the selection criterion. EventLifecycle reports actual
// vm_created, vm_reused and vm_retired events.
type DecisionEvent = runtime.DecisionEvent

// DecisionObserver receives structured decision events synchronously outside
// internal mutexes with the active request/run context where available, or a
// documented non-nil lifecycle context for non-request events. Implementations
// must be safe for concurrent calls and must not mutate event fields.
type DecisionObserver = runtime.DecisionObserver

// NewSlogObserver adapts a *slog.Logger to a DecisionObserver emitting
// Info-level structured records. It passes the observer context to
// logger.Enabled and logger.LogAttrs so custom slog.Handlers can correlate
// request/run trace attributes safely. A nil logger returns a nil observer.
func NewSlogObserver(logger *slog.Logger) DecisionObserver {
	return runtime.NewSlogObserver(logger)
}

// NewSlogObserverWithLevel adapts a *slog.Logger to a DecisionObserver emitting
// structured records at level. A nil logger returns a nil observer.
func NewSlogObserverWithLevel(logger *slog.Logger, level slog.Level) DecisionObserver {
	return runtime.NewSlogObserverWithLevel(logger, level)
}

// CombineObservers fans out each DecisionEvent to all non-nil observers in order.
// Returns nil when no non-nil observers are provided.
func CombineObservers(observers ...DecisionObserver) DecisionObserver {
	return runtime.CombineObservers(observers...)
}
