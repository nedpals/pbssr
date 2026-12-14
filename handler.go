package pbssr

import (
	"context"
	"errors"
	"fmt"
	"net/http"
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
}

// Handler serves the bundle's fetch entry. Mount APIs and static assets separately
// on your mux. Recursive in-process SSR subrequests always return 404.
func Handler(renderer *Renderer, opts HandlerOptions) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if IsSubrequest(req) {
			http.NotFound(w, req)
			return
		}
		fail := func(err error, committed bool) {
			if opts.OnError != nil {
				opts.OnError(req, err)
			}
			if committed || responseCommitted(w) {
				return
			}
			if errors.Is(err, ErrInvalidProxyOrigin) {
				writeProxyOriginError(w)
				return
			}
			if opts.Fallback != nil && !errors.Is(err, ErrRequestHeadersTooLarge) {
				opts.Fallback(w, req, err)
				return
			}
			code := http.StatusInternalServerError
			switch {
			case errors.Is(err, ErrBusy), errors.Is(err, ErrClosed), errors.Is(err, ErrBundleNotFound):
				code = http.StatusServiceUnavailable
			case errors.Is(err, ErrRequestHeadersTooLarge):
				RequestPrivacyDecision{Visibility: Private}.ApplyResponseHeaders(w.Header())
				code = http.StatusRequestHeaderFieldsTooLarge
			case errors.Is(err, ErrRequestBodyTooLarge):
				code = http.StatusRequestEntityTooLarge
			case errors.Is(err, context.DeadlineExceeded):
				code = http.StatusGatewayTimeout
			case errors.Is(err, ErrResponseBodyTooLarge), errors.Is(err, ErrResponseHeadersTooLarge):
				code = http.StatusBadGateway
			}
			http.Error(w, http.StatusText(code), code)
		}
		if renderer == nil && (opts.Stream || opts.Cache == nil) {
			fail(errors.New("pbssr: nil renderer"), false)
			return
		}
		input := FetchOptions{Origin: opts.Origin}
		if opts.Options != nil {
			var err error
			input, err = opts.Options(req)
			if err != nil {
				evaluateRequestPrivacy(req, input, w.Header()).ApplyResponseHeaders(w.Header())
				fail(err, false)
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
				fail(err, tracked.committed)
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
			fail(err, false)
			return
		}
		defer res.Body.Close()
		if opts.FallbackOn5xx && res.StatusCode >= http.StatusInternalServerError {
			fail(fmt.Errorf("pbssr: upstream SSR status %d", res.StatusCode), false)
			return
		}
		if err := WritePageResponse(w, req, res); err != nil {
			fail(err, true)
		}
	})
}

func writeProxyOriginError(w http.ResponseWriter) {
	RequestPrivacyDecision{Visibility: Private}.ApplyResponseHeaders(w.Header())
	http.Error(w, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
}

type responseTracker struct {
	http.ResponseWriter
	committed bool
}

func (w *responseTracker) WriteHeader(status int) {
	if status >= 200 || status == http.StatusSwitchingProtocols {
		w.committed = true
	}
	w.ResponseWriter.WriteHeader(status)
}
func (w *responseTracker) Write(body []byte) (int, error) {
	w.committed = true
	return w.ResponseWriter.Write(body)
}
func (w *responseTracker) Flush() { _ = w.FlushError() }
func (w *responseTracker) FlushError() error {
	err := http.NewResponseController(w.ResponseWriter).Flush()
	if !errors.Is(err, http.ErrNotSupported) {
		w.committed = true
	}
	return err
}
func (w *responseTracker) Written() bool { return w.committed }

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
