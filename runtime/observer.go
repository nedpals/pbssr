package runtime

import (
	"context"
	"log/slog"
	"net/http"
	"slices"
	"strings"
)

// DecisionEventKind identifies the policy or lifecycle domain of a DecisionEvent.
type DecisionEventKind string

const (
	EventIsolationDecision DecisionEventKind = "isolation_decision"
	EventCacheDecision     DecisionEventKind = "cache_decision"
	EventFetchDecision     DecisionEventKind = "fetch_decision"
	EventFallbackDecision  DecisionEventKind = "fallback_decision"
	EventLifecycle         DecisionEventKind = "lifecycle"
)

// DecisionEvent is a bounded, redacted record of a policy or lifecycle decision.
// By default it omits credentials, request and response headers, raw URLs and
// query strings, request and response bodies, private context/bootstrap/email
// values, raw JS arguments, bundle source code, and filesystem paths.
type DecisionEvent struct {
	Event      DecisionEventKind `json:"event"`
	Outcome    string            `json:"outcome"`
	Reason     string            `json:"reason,omitempty"`
	Reasons    []string          `json:"reasons,omitempty"`
	Revision   int64             `json:"revision,omitempty"`
	StatusCode int               `json:"status_code,omitempty"`
	Method     string            `json:"method,omitempty"`
	TargetKind string            `json:"target_kind,omitempty"`
}

// DecisionObserver receives structured decision events synchronously outside
// internal mutexes. The context is the active Go request or run context where
// available, or a documented non-nil lifecycle context for non-request events
// (such as Validate or Shutdown, or context.Background for Close and
// background cache work). Implementations must be safe for concurrent calls
// and must not mutate event fields. Custom slog.Handlers may extract safe
// request-scoped trace attribution from ctx; PBSSR never copies arbitrary
// context values into decision event fields or default slog attributes.
type DecisionObserver func(context.Context, DecisionEvent)

// SanitizeHTTPMethod returns an allowlisted uppercase HTTP method name, "" for
// an empty input, or "OTHER" for any non-standard method so untrusted method
// tokens cannot leak into structured events or logs.
func SanitizeHTTPMethod(method string) string {
	if method == "" {
		return ""
	}
	switch strings.ToUpper(method) {
	case http.MethodGet:
		return http.MethodGet
	case http.MethodHead:
		return http.MethodHead
	case http.MethodPost:
		return http.MethodPost
	case http.MethodPut:
		return http.MethodPut
	case http.MethodPatch:
		return http.MethodPatch
	case http.MethodDelete:
		return http.MethodDelete
	case http.MethodOptions:
		return http.MethodOptions
	case http.MethodTrace:
		return http.MethodTrace
	case http.MethodConnect:
		return http.MethodConnect
	default:
		return "OTHER"
	}
}

// EmitDecision sanitizes bounded event metadata, isolates slice ownership, and
// invokes obs if non-nil. A nil ctx is normalized to context.Background so
// observers always receive a non-nil context. A panicking observer does not
// interrupt the caller. Callers must not hold internal mutexes when calling it.
func EmitDecision(ctx context.Context, obs DecisionObserver, ev DecisionEvent) {
	if obs == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if ev.Method != "" {
		ev.Method = SanitizeHTTPMethod(ev.Method)
	}
	if len(ev.Reasons) > 0 {
		ev.Reasons = slices.Clone(ev.Reasons)
	}
	// Telemetry must not interrupt work or strand lifecycle cleanup.
	defer func() { _ = recover() }()
	obs(ctx, ev)
}

// NewSlogObserver adapts a *slog.Logger to a DecisionObserver emitting
// Info-level structured records. A nil logger returns a nil observer.
func NewSlogObserver(logger *slog.Logger) DecisionObserver {
	return NewSlogObserverWithLevel(logger, slog.LevelInfo)
}

// NewSlogObserverWithLevel adapts a *slog.Logger to a DecisionObserver emitting
// structured records at level. A nil logger returns a nil observer.
func NewSlogObserverWithLevel(logger *slog.Logger, level slog.Level) DecisionObserver {
	if logger == nil {
		return nil
	}
	return func(ctx context.Context, ev DecisionEvent) {
		if ctx == nil {
			ctx = context.Background()
		}
		if !logger.Enabled(ctx, level) {
			return
		}
		var buf [8]slog.Attr
		attrs := buf[:0]
		attrs = append(attrs,
			slog.String("event", string(ev.Event)),
			slog.String("outcome", ev.Outcome),
		)
		if ev.Reason != "" {
			attrs = append(attrs, slog.String("reason", ev.Reason))
		}
		if len(ev.Reasons) > 0 {
			attrs = append(attrs, slog.Any("reasons", slices.Clone(ev.Reasons)))
		}
		if ev.Revision != 0 {
			attrs = append(attrs, slog.Int64("revision", ev.Revision))
		}
		if ev.StatusCode != 0 {
			attrs = append(attrs, slog.Int("status_code", ev.StatusCode))
		}
		if ev.Method != "" {
			attrs = append(attrs, slog.String("method", SanitizeHTTPMethod(ev.Method)))
		}
		if ev.TargetKind != "" {
			attrs = append(attrs, slog.String("target_kind", ev.TargetKind))
		}
		logger.LogAttrs(ctx, level, "pbssr decision", attrs...)
	}
}

// CombineObservers fans out each DecisionEvent to all non-nil observers in order.
// Returns nil when no non-nil observers are provided.
func CombineObservers(observers ...DecisionObserver) DecisionObserver {
	active := make([]DecisionObserver, 0, len(observers))
	for _, obs := range observers {
		if obs != nil {
			active = append(active, obs)
		}
	}
	switch len(active) {
	case 0:
		return nil
	case 1:
		return active[0]
	default:
		return func(ctx context.Context, ev DecisionEvent) {
			for _, obs := range active {
				EmitDecision(ctx, obs, ev)
			}
		}
	}
}
