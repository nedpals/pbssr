package pbssr

import (
	"errors"
	"fmt"
	"net/http"

	"github.com/nedpals/playground/pbssr/internal/httpcontract"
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
		fail := func(err error, committed bool, triggerReason string, upstreamStatus int, allowFallback bool) {
			if opts.OnError != nil {
				opts.OnError(req, err)
			}
			if committed || responseCommitted(w) {
				runtime.EmitDecision(requestContext(req), obs, DecisionEvent{
					Event:   EventFallbackDecision,
					Outcome: "skipped",
					Reason:  "headers_committed",
					Method:  reqMethod(req),
				})
				return
			}
			disp := httpcontract.Classify(err, req)
			if disp.Action == httpcontract.ActionIgnoreCanceled {
				runtime.EmitDecision(requestContext(req), obs, DecisionEvent{
					Event:   EventFallbackDecision,
					Outcome: "skipped",
					Reason:  disp.DenialReason,
					Method:  reqMethod(req),
				})
				return
			}
			methodDisallowed := req != nil && !isSupportedDocumentMethod(req.Method)
			if !allowFallback || disp.Action == httpcontract.ActionDeny || methodDisallowed {
				reason := disp.DenialReason
				if methodDisallowed && reason == "" {
					reason = "method_not_allowed"
				} else if reason == "" {
					reason = triggerReason
				}
				runtime.EmitDecision(requestContext(req), obs, DecisionEvent{
					Event:      EventFallbackDecision,
					Outcome:    "denied",
					Reason:     reason,
					StatusCode: disp.StatusCode,
					Method:     reqMethod(req),
				})
				writeHTTPError(w, disp)
				return
			}
			if opts.Fallback != nil {
				runtime.EmitDecision(requestContext(req), obs, DecisionEvent{
					Event:      EventFallbackDecision,
					Outcome:    "served",
					Reason:     triggerReason,
					StatusCode: upstreamStatus,
					Method:     reqMethod(req),
				})
				opts.Fallback(w, req, err)
				return
			}
			runtime.EmitDecision(requestContext(req), obs, DecisionEvent{
				Event:      EventFallbackDecision,
				Outcome:    "skipped",
				Reason:     "no_fallback",
				StatusCode: disp.StatusCode,
				Method:     reqMethod(req),
			})
			writeHTTPError(w, disp)
		}
		if renderer == nil && (opts.Stream || opts.Cache == nil) {
			fail(errors.New("pbssr: nil renderer"), false, "render_error", 0, true)
			return
		}
		input := FetchOptions{Origin: opts.Origin}
		if opts.Options != nil {
			var err error
			input, err = opts.Options(req)
			if err != nil {
				RequestPrivacyDecision{Visibility: Private}.ApplyResponseHeaders(w.Header())
				fail(err, false, "options_error", 0, false)
				return
			}
			if input.Origin == "" {
				input.Origin = opts.Origin
			}
		}
		prepared, prepErr := prepareFetchOptions(input)
		if prepErr != nil {
			RequestPrivacyDecision{Visibility: Private}.ApplyResponseHeaders(w.Header())
			fail(prepErr, false, "invalid_request_context", 0, false)
			return
		}
		input = prepared
		decision := evaluateRequestPrivacy(req, input, w.Header())
		decision.ApplyResponseHeaders(w.Header())
		if opts.Stream {
			tracked := &responseTracker{ResponseWriter: w}
			if err := renderer.serveFetch(tracked, req, input, decision); err != nil {
				fail(err, tracked.Written(), "render_error", 0, true)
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
			fail(err, false, "render_error", 0, true)
			return
		}
		defer res.Body.Close()
		if opts.FallbackOn5xx && res.StatusCode >= http.StatusInternalServerError {
			fail(fmt.Errorf("pbssr: upstream SSR status %d", res.StatusCode), false, "status_5xx", res.StatusCode, true)
			return
		}
		if err := WritePageResponse(w, req, res); err != nil {
			fail(err, true, "render_error", 0, true)
		}
	})
}

const busyRetryAfterSeconds = "1"

func setBusyRetryAfter(h http.Header) {
	if h != nil && h.Get("Retry-After") == "" {
		h.Set("Retry-After", busyRetryAfterSeconds)
	}
}

func writeHTTPError(w http.ResponseWriter, disp httpcontract.Disposition) {
	if disp.Action == httpcontract.ActionIgnoreCanceled || disp.StatusCode == 0 {
		return
	}
	if disp.PrivateHeaders {
		RequestPrivacyDecision{Visibility: Private}.ApplyResponseHeaders(w.Header())
	}
	if disp.RetryAfter {
		setBusyRetryAfter(w.Header())
	}
	http.Error(w, http.StatusText(disp.StatusCode), disp.StatusCode)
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
