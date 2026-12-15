package pbssr

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/nedpals/playground/pbssr/runtime"
)

// HandlerOptions adapts a Renderer to net/http without a framework dependency.
type HandlerOptions struct {
	// Origin is the configured public origin, never inferred from untrusted headers.
	Origin string
	// Options builds per-request inputs. A nonempty Origin overrides the default.
	Options func(*http.Request) (FetchOptions, error)
	// Cache is used for buffered responses. Streaming bypasses the cache.
	Cache *ResponseCache
	// Stream flushes ReadableStream chunks as they arrive.
	Stream bool
	// OnError observes failures, including failures after a stream has committed.
	OnError func(*http.Request, error)
	// Fallback handles failures before response headers are sent. When nil,
	// failures produce a generic HTTP error without exposing JavaScript stacks.
	Fallback func(http.ResponseWriter, *http.Request, error)
	// FallbackOn5xx invokes OnError and Fallback when the buffered SSR response
	// status code is >= 500.
	FallbackOn5xx bool
	// Observer receives structured fallback decision events outside internal locks.
	// Defaults to the renderer's or cache's observer when nil.
	Observer DecisionObserver
}

// Handler serves the bundle's fetch entry. Mount APIs and static assets separately
// on your mux. Recursive in-process SSR subrequests always return 404.
func Handler(renderer *Renderer, opts HandlerOptions) http.Handler {
	obs := opts.Observer
	if obs == nil && renderer != nil {
		obs = renderer.Observer()
	}
	if obs == nil && opts.Cache != nil {
		obs = opts.Cache.Observer()
	}
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if IsSubrequest(req) {
			http.NotFound(w, req)
			return
		}
		fail := func(err error, committed bool, triggerReason string, upstreamStatus int) {
			if opts.OnError != nil {
				opts.OnError(req, err)
			}
			if committed || responseCommitted(w) {
				runtime.EmitDecision(obs, DecisionEvent{
					Event:   EventFallbackDecision,
					Outcome: "skipped",
					Reason:  "headers_committed",
					Method:  reqMethod(req),
				})
				return
			}
			if errors.Is(err, ErrInvalidProxyOrigin) {
				runtime.EmitDecision(obs, DecisionEvent{
					Event:      EventFallbackDecision,
					Outcome:    "denied",
					Reason:     "invalid_proxy_origin",
					StatusCode: http.StatusBadRequest,
					Method:     reqMethod(req),
				})
				writeProxyOriginError(w)
				return
			}
			if errors.Is(err, ErrRequestHeadersTooLarge) {
				runtime.EmitDecision(obs, DecisionEvent{
					Event:      EventFallbackDecision,
					Outcome:    "denied",
					Reason:     "request_headers_too_large",
					StatusCode: http.StatusRequestHeaderFieldsTooLarge,
					Method:     reqMethod(req),
				})
				RequestPrivacyDecision{Visibility: Private}.ApplyResponseHeaders(w.Header())
				http.Error(w, http.StatusText(http.StatusRequestHeaderFieldsTooLarge), http.StatusRequestHeaderFieldsTooLarge)
				return
			}
			if opts.Fallback != nil {
				runtime.EmitDecision(obs, DecisionEvent{
					Event:      EventFallbackDecision,
					Outcome:    "served",
					Reason:     triggerReason,
					StatusCode: upstreamStatus,
					Method:     reqMethod(req),
				})
				opts.Fallback(w, req, err)
				return
			}
			code := http.StatusInternalServerError
			switch {
			case errors.Is(err, ErrBusy):
				code = http.StatusServiceUnavailable
				setBusyRetryAfter(w.Header())
			case errors.Is(err, ErrClosed), errors.Is(err, ErrBundleNotFound):
				code = http.StatusServiceUnavailable
			case errors.Is(err, ErrRequestBodyTooLarge):
				code = http.StatusRequestEntityTooLarge
			case errors.Is(err, context.DeadlineExceeded):
				code = http.StatusGatewayTimeout
			case errors.Is(err, ErrResponseBodyTooLarge), errors.Is(err, ErrResponseHeadersTooLarge):
				code = http.StatusBadGateway
			}
			runtime.EmitDecision(obs, DecisionEvent{
				Event:      EventFallbackDecision,
				Outcome:    "skipped",
				Reason:     "no_fallback",
				StatusCode: code,
				Method:     reqMethod(req),
			})
			http.Error(w, http.StatusText(code), code)
		}
		if renderer == nil && (opts.Stream || opts.Cache == nil) {
			fail(errors.New("pbssr: nil renderer"), false, "render_error", 0)
			return
		}
		input := FetchOptions{Origin: opts.Origin}
		if opts.Options != nil {
			var err error
			input, err = opts.Options(req)
			if err != nil {
				evaluateRequestPrivacy(req, input, w.Header()).ApplyResponseHeaders(w.Header())
				fail(err, false, "options_error", 0)
				return
			}
			if input.Origin == "" {
				input.Origin = opts.Origin
			}
		}
		decision := evaluateRequestPrivacy(req, input, w.Header())
		decision.ApplyResponseHeaders(w.Header())
		if opts.Stream {
			tracked := &responseTracker{ResponseWriter: w}
			if err := renderer.serveFetch(tracked, req, input, decision); err != nil {
				fail(err, tracked.Written(), "render_error", 0)
			}
			return
		}
		var res *http.Response
		var err error
		if opts.Cache != nil {
			res, _, err = opts.Cache.fetchWithStatus(req, input, decision)
		} else {
			res, err = renderer.fetch(req, input, decision)
		}
		if err != nil {
			fail(err, false, "render_error", 0)
			return
		}
		defer res.Body.Close()
		if opts.FallbackOn5xx && res.StatusCode >= http.StatusInternalServerError {
			fail(fmt.Errorf("pbssr: upstream SSR status %d", res.StatusCode), false, "status_5xx", res.StatusCode)
			return
		}
		if err := WritePageResponse(w, req, res); err != nil {
			fail(err, true, "render_error", 0)
		}
	})
}

const busyRetryAfterSeconds = "1"

func setBusyRetryAfter(h http.Header) {
	if h != nil && h.Get("Retry-After") == "" {
		h.Set("Retry-After", busyRetryAfterSeconds)
	}
}

func writeProxyOriginError(w http.ResponseWriter) {
	RequestPrivacyDecision{Visibility: Private}.ApplyResponseHeaders(w.Header())
	http.Error(w, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
}

// responseCommitState tracks the implicit open -> committed transition that
// protects fallback and streaming error paths from writing after headers.
type responseCommitState uint8

const (
	responseCommitOpen responseCommitState = iota
	responseCommitCommitted
)

type responseTracker struct {
	http.ResponseWriter
	state responseCommitState
}

func (w *responseTracker) commit() {
	w.state = responseCommitCommitted
}

func (w *responseTracker) WriteHeader(status int) {
	// Informational responses (except 101) do not commit the final response.
	if status >= 200 || status == http.StatusSwitchingProtocols {
		w.commit()
	}
	w.ResponseWriter.WriteHeader(status)
}
func (w *responseTracker) Write(body []byte) (int, error) {
	w.commit()
	return w.ResponseWriter.Write(body)
}
func (w *responseTracker) Flush() { _ = w.FlushError() }
func (w *responseTracker) FlushError() error {
	err := http.NewResponseController(w.ResponseWriter).Flush()
	if !errors.Is(err, http.ErrNotSupported) {
		w.commit()
	}
	return err
}
func (w *responseTracker) Written() bool { return w.state == responseCommitCommitted }

func responseCommitted(w http.ResponseWriter) bool {
	for w != nil {
		if tracker, ok := w.(interface{ Written() bool }); ok && tracker.Written() {
			return true
		}
		wrapper, ok := w.(interface{ Unwrap() http.ResponseWriter })
		if !ok {
			break
		}
		w = wrapper.Unwrap()
	}
	return false
}
func (w *responseTracker) Unwrap() http.ResponseWriter { return w.ResponseWriter }
