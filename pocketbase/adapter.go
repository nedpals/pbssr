// Package pocketbase integrates pbssr with PocketBase's router and Goja JSVM runtime.
package pocketbase

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"

	"github.com/dop251/goja"
	"github.com/nedpals/playground/pbssr"
	"github.com/nedpals/playground/pbssr/internal/httpcontract"
	"github.com/nedpals/playground/pbssr/runtime"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/plugins/jsvm"
	"github.com/pocketbase/pocketbase/tools/router"
)

// NewRouterHandler returns an http.Handler that lazily builds e.Router.BuildMux()
// once on the first subrequest and serves in-process requests against the full
// PocketBase router without TCP loopback.
func NewRouterHandler(app core.App, e *core.ServeEvent) http.Handler {
	var once sync.Once
	var mux http.Handler

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		once.Do(func() {
			if e == nil || e.Router == nil {
				return
			}
			built, err := e.Router.BuildMux()
			if err != nil {
				if app != nil {
					app.Logger().Error("pbssr: failed to build PocketBase router mux", "error", err)
				}
				return
			}
			mux = built
		})
		if mux == nil {
			http.Error(w, "router unavailable", http.StatusInternalServerError)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

// BindJSVM returns an OnInitVM hook for pbssr.Config that installs PocketBase's
// Goja JSVM bindings (core, dbx, security, apis), sets $app, and configures
// jsvm.FieldMapper so SSR bundles can access PocketBase APIs directly.
func BindJSVM(app core.App) func(*goja.Runtime) error {
	return func(vm *goja.Runtime) error {
		if vm == nil {
			return errors.New("pbssr/pocketbase: nil goja runtime")
		}
		jsvm.BindCore(vm)
		jsvm.BindDbx(vm)
		jsvm.BindSecurity(vm)
		jsvm.BindApis(vm)
		vm.SetFieldNameMapper(jsvm.FieldMapper{})
		if err := vm.Set("$app", app); err != nil {
			return fmt.Errorf("pbssr/pocketbase: bind $app: %w", err)
		}
		return nil
	}
}

// HandlerOptions configures how Handler invokes pbssr.Renderer for a PocketBase request.
type HandlerOptions struct {
	// Origin sets the default public origin (e.g. "https://example.com").
	Origin string
	// Options optionally builds per-request FetchOptions. A nonempty Origin overrides HandlerOptions.Origin.
	// Errors bypass render fallback and retain any PocketBase API status.
	Options func(*core.RequestEvent) (pbssr.FetchOptions, error)
	// Cache optionally wraps buffered Fetch calls in a pbssr.ResponseCache for
	// singleflight request coalescing and TTL/SWR caching (ignored when Stream is true).
	Cache *pbssr.ResponseCache
	// Stream enables incremental streaming via renderer.ServeFetch, flushing
	// ReadableStream chunks to the client as they arrive.
	Stream bool
	// OnError observes failures, including failures after a stream has committed.
	OnError func(*core.RequestEvent, error)
	// Fallback is invoked when rendering fails (ErrBundleNotFound, ErrBusy, render errors,
	// or 5xx responses when FallbackOn5xx is true). If nil, Handler returns a PocketBase API error.
	Fallback func(*core.RequestEvent, error) error
	// FallbackOn5xx invokes Fallback when the SSR Response status code is >= 500.
	FallbackOn5xx bool
	// Observer receives structured fallback decision events outside internal locks.
	// Defaults to the renderer's or cache's observer when nil.
	Observer pbssr.DecisionObserver
}

// eventFetchOptions carries PocketBase authentication and the host's response
// headers into buffered rendering. Authentication grants no forwarding rights.
func eventFetchOptions(re *core.RequestEvent, opts pbssr.FetchOptions) pbssr.FetchOptions {
	if re != nil && re.Auth != nil {
		opts.Policy.Visibility = pbssr.Private
	}
	if re == nil {
		return opts
	}
	if len(opts.HostResponseHeaders) == 0 {
		opts.HostResponseHeaders = re.Response.Header()
	} else {
		headers := opts.HostResponseHeaders.Clone()
		for key, values := range re.Response.Header() {
			headers[key] = append(headers[key], values...)
		}
		opts.HostResponseHeaders = headers
	}
	return opts
}

func reqMethod(req *http.Request) string {
	if req == nil {
		return ""
	}
	return req.Method
}

func apiErrorFallbackReason(apiErr *router.ApiError) string {
	if apiErr != nil && (apiErr.Status == http.StatusUnauthorized || apiErr.Status == http.StatusForbidden) {
		return "privacy_denied"
	}
	return "api_error"
}

// requestEventContext returns the active PocketBase request context, or
// context.Background() for lifecycle paths without a request.
func requestEventContext(re *core.RequestEvent) context.Context {
	if re != nil && re.Request != nil && re.Request.Context() != nil {
		return re.Request.Context()
	}
	return context.Background()
}

func emitOptionsErrorFallback(obs pbssr.DecisionObserver, re *core.RequestEvent, err error) {
	if re.Written() {
		runtime.EmitDecision(requestEventContext(re), obs, pbssr.DecisionEvent{
			Event:   pbssr.EventFallbackDecision,
			Outcome: "skipped",
			Reason:  "headers_committed",
			Method:  reqMethod(re.Request),
		})
		return
	}
	if disp := httpcontract.Classify(err, re.Request); disp.Action == httpcontract.ActionIgnoreCanceled {
		runtime.EmitDecision(requestEventContext(re), obs, pbssr.DecisionEvent{
			Event:   pbssr.EventFallbackDecision,
			Outcome: "skipped",
			Reason:  disp.DenialReason,
			Method:  reqMethod(re.Request),
		})
		return
	}
	var apiErr *router.ApiError
	if errors.As(err, &apiErr) {
		runtime.EmitDecision(requestEventContext(re), obs, pbssr.DecisionEvent{
			Event:      pbssr.EventFallbackDecision,
			Outcome:    "denied",
			Reason:     apiErrorFallbackReason(apiErr),
			StatusCode: apiErr.Status,
			Method:     reqMethod(re.Request),
		})
		return
	}
	runtime.EmitDecision(requestEventContext(re), obs, pbssr.DecisionEvent{
		Event:   pbssr.EventFallbackDecision,
		Outcome: "denied",
		Reason:  "options_error",
		Method:  reqMethod(re.Request),
	})
}

// Handler returns a PocketBase route handler that renders requests via renderer.Fetch
// (or renderer.ServeFetch when Stream is true, or Cache.Fetch when Cache is set),
// guards against SSR subrequest recursion, copies response headers, and streams the body.
func Handler(renderer *pbssr.Renderer, opts HandlerOptions) func(*core.RequestEvent) error {
	obs := opts.Observer
	if obs == nil && renderer != nil {
		obs = renderer.Observer()
	}
	if obs == nil && opts.Cache != nil {
		obs = opts.Cache.Observer()
	}
	return func(re *core.RequestEvent) error {
		if pbssr.IsSubrequest(re.Request) {
			return router.NewNotFoundError("", nil)
		}
		fail := func(err error, committed bool, triggerReason string, upstreamStatus int) error {
			if opts.OnError != nil {
				opts.OnError(re, err)
			}
			if committed || re.Written() {
				runtime.EmitDecision(requestEventContext(re), obs, pbssr.DecisionEvent{
					Event:   pbssr.EventFallbackDecision,
					Outcome: "skipped",
					Reason:  "headers_committed",
					Method:  reqMethod(re.Request),
				})
				return nil
			}
			disp := httpcontract.Classify(err, re.Request)
			if disp.Action == httpcontract.ActionIgnoreCanceled {
				runtime.EmitDecision(requestEventContext(re), obs, pbssr.DecisionEvent{
					Event:   pbssr.EventFallbackDecision,
					Outcome: "skipped",
					Reason:  disp.DenialReason,
					Method:  reqMethod(re.Request),
				})
				return nil
			}
			return handleRenderErrorObserved(re, err, opts.Fallback, obs, triggerReason, upstreamStatus)
		}
		if renderer == nil && (opts.Stream || opts.Cache == nil) {
			return fail(errors.New("pbssr/pocketbase: nil renderer"), false, "render_error", 0)
		}

		fetchOpts := pbssr.FetchOptions{Origin: opts.Origin}
		if opts.Options != nil {
			var err error
			fetchOpts, err = opts.Options(re)
			if err != nil {
				if !re.Written() {
					fetchOpts.Policy.Visibility = pbssr.Private
					input := eventFetchOptions(re, fetchOpts)
					pbssr.EvaluateRequestPrivacy(re.Request, input).ApplyResponseHeaders(re.Response.Header())
				}
				if opts.OnError != nil {
					opts.OnError(re, err)
				}
				emitOptionsErrorFallback(obs, re, err)
				if re.Written() || httpcontract.Classify(err, re.Request).Action == httpcontract.ActionIgnoreCanceled {
					return nil
				}
				return handleRenderError(re, err, nil)
			}
			if fetchOpts.Origin == "" {
				fetchOpts.Origin = opts.Origin
			}
		}

		fetchOpts = eventFetchOptions(re, fetchOpts)
		if opts.Stream {
			tw := &trackingResponseWriter{w: re.Response}
			if err := renderer.ServeFetch(tw, re.Request, fetchOpts); err != nil {
				if tw.wroteHeader && re.App != nil {
					re.App.Logger().Error("pbssr stream failed after headers sent", renderErrorAttrs(re.App, re.Request, err)...)
				}
				return fail(err, tw.wroteHeader, "render_error", 0)
			}
			return nil
		}

		decision := pbssr.EvaluateRequestPrivacy(re.Request, fetchOpts)
		var (
			res *http.Response
			err error
		)
		if opts.Cache != nil {
			res, err = opts.Cache.Fetch(re.Request, fetchOpts)
		} else {
			res, err = renderer.Fetch(re.Request, fetchOpts)
		}
		decision.ApplyResponseHeaders(re.Response.Header())
		if err != nil {
			return fail(err, false, "render_error", 0)
		}
		defer res.Body.Close()

		if opts.FallbackOn5xx && res.StatusCode >= http.StatusInternalServerError {
			return fail(fmt.Errorf("pbssr/pocketbase: upstream SSR status %d", res.StatusCode), false, "status_5xx", res.StatusCode)
		}

		if err := pbssr.WritePageResponse(re.Response, re.Request, res); err != nil {
			logSSRError(re.App, re.Request, err)
			return fail(err, true, "render_error", 0)
		}
		return nil
	}
}

type trackingResponseWriter struct {
	w           http.ResponseWriter
	wroteHeader bool
}

func (tw *trackingResponseWriter) Header() http.Header {
	return tw.w.Header()
}

func (tw *trackingResponseWriter) WriteHeader(statusCode int) {
	tw.wroteHeader = true
	tw.w.WriteHeader(statusCode)
}

func (tw *trackingResponseWriter) Write(p []byte) (int, error) {
	tw.wroteHeader = true
	return tw.w.Write(p)
}

func (tw *trackingResponseWriter) FlushError() error {
	err := http.NewResponseController(tw.w).Flush()
	if !errors.Is(err, http.ErrNotSupported) {
		tw.wroteHeader = true
	}
	return err
}

func (tw *trackingResponseWriter) Unwrap() http.ResponseWriter {
	return tw.w
}

func handleRenderError(re *core.RequestEvent, err error, fallback func(*core.RequestEvent, error) error) error {
	return handleRenderErrorObserved(re, err, fallback, nil, "", 0)
}

func handleRenderErrorObserved(re *core.RequestEvent, err error, fallback func(*core.RequestEvent, error) error, obs pbssr.DecisionObserver, triggerReason string, upstreamStatus int) error {
	var apiErr *router.ApiError
	if errors.As(err, &apiErr) {
		runtime.EmitDecision(requestEventContext(re), obs, pbssr.DecisionEvent{
			Event:      pbssr.EventFallbackDecision,
			Outcome:    "denied",
			Reason:     apiErrorFallbackReason(apiErr),
			StatusCode: apiErr.Status,
			Method:     reqMethod(re.Request),
		})
		return apiErr
	}
	disp := httpcontract.Classify(err, re.Request)
	switch disp.Action {
	case httpcontract.ActionIgnoreCanceled:
		runtime.EmitDecision(requestEventContext(re), obs, pbssr.DecisionEvent{
			Event:   pbssr.EventFallbackDecision,
			Outcome: "skipped",
			Reason:  disp.DenialReason,
			Method:  reqMethod(re.Request),
		})
		return nil
	case httpcontract.ActionDeny:
		runtime.EmitDecision(requestEventContext(re), obs, pbssr.DecisionEvent{
			Event:      pbssr.EventFallbackDecision,
			Outcome:    "denied",
			Reason:     disp.DenialReason,
			StatusCode: disp.StatusCode,
			Method:     reqMethod(re.Request),
		})
		if disp.PrivateHeaders {
			pbssr.RequestPrivacyDecision{Visibility: pbssr.Private}.ApplyResponseHeaders(re.Response.Header())
		}
		if errors.Is(err, pbssr.ErrInvalidProxyOrigin) {
			return router.NewBadRequestError("", nil)
		}
		return router.NewApiError(disp.StatusCode, "", nil)
	}
	if re.Request != nil && !httpcontract.IsSupportedDocumentMethod(re.Request.Method) {
		runtime.EmitDecision(requestEventContext(re), obs, pbssr.DecisionEvent{
			Event:      pbssr.EventFallbackDecision,
			Outcome:    "denied",
			Reason:     "method_not_allowed",
			StatusCode: disp.StatusCode,
			Method:     reqMethod(re.Request),
		})
		return router.NewInternalServerError("", nil)
	}
	if fallback != nil {
		runtime.EmitDecision(requestEventContext(re), obs, pbssr.DecisionEvent{
			Event:      pbssr.EventFallbackDecision,
			Outcome:    "served",
			Reason:     triggerReason,
			StatusCode: upstreamStatus,
			Method:     reqMethod(re.Request),
		})
		return fallback(re, err)
	}
	runtime.EmitDecision(requestEventContext(re), obs, pbssr.DecisionEvent{
		Event:      pbssr.EventFallbackDecision,
		Outcome:    "skipped",
		Reason:     "no_fallback",
		StatusCode: disp.StatusCode,
		Method:     reqMethod(re.Request),
	})
	if disp.PrivateHeaders {
		pbssr.RequestPrivacyDecision{Visibility: pbssr.Private}.ApplyResponseHeaders(re.Response.Header())
	}
	if disp.RetryAfter && re.Response != nil && re.Response.Header().Get("Retry-After") == "" {
		re.Response.Header().Set("Retry-After", "1")
	}
	switch disp.StatusCode {
	case http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return router.NewApiError(disp.StatusCode, "", renderErrorDetails(re.App, err))
	case http.StatusBadGateway:
		return router.NewApiError(http.StatusBadGateway, "", nil)
	case http.StatusRequestEntityTooLarge:
		return router.NewApiError(http.StatusRequestEntityTooLarge, "", nil)
	}
	return router.NewInternalServerError("", renderErrorDetails(re.App, err))
}
