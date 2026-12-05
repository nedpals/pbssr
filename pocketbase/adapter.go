// Package pocketbase integrates pbssr with PocketBase's router and Goja JSVM runtime.
package pocketbase

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"

	"github.com/dop251/goja"
	"github.com/nedpals/playground/pbssr"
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
	// OriginFunc optionally computes the public origin per request, overriding Origin when non-empty.
	OriginFunc func(*core.RequestEvent) string
	// Context optionally builds JSON-serializable data passed as the second argument to JS fetch(request, context).
	Context func(*core.RequestEvent) (any, error)
	// RequestHeaders optionally selects incoming headers exposed on the JS Request.
	RequestHeaders func(*core.RequestEvent) http.Header
	// SubrequestHeaders optionally selects headers forwarded to in-process subrequests.
	SubrequestHeaders func(*core.RequestEvent) http.Header
	// Fallback is invoked when rendering fails (ErrBundleNotFound, ErrBusy, render errors,
	// or 5xx responses when FallbackOn5xx is true). If nil, Handler returns a PocketBase API error.
	Fallback func(*core.RequestEvent, error) error
	// FallbackOn5xx invokes Fallback when the SSR Response status code is >= 500.
	FallbackOn5xx bool
	// Cache optionally wraps buffered Fetch calls in a pbssr.ResponseCache for
	// singleflight request coalescing and TTL/SWR caching (ignored when Stream is true).
	Cache *pbssr.ResponseCache
	// CachePartition explicitly classifies Context-bearing public requests for caching.
	CachePartition func(*core.RequestEvent) string
	// BypassCache skips caching and coalescing for a request, even with a custom cache key.
	BypassCache func(*core.RequestEvent) bool
	// Stream enables incremental streaming via renderer.ServeFetch, flushing
	// ReadableStream chunks to the client as they arrive.
	Stream bool
	// FreshVM bypasses the VM pool for every request handled by this Handler.
	FreshVM bool
	// FreshVMFunc optionally decides per request whether to isolate the render in a fresh VM.
	FreshVMFunc func(*core.RequestEvent) bool
}

// FreshOnAuth returns true when the PocketBase request has an authenticated
// record (re != nil && re.Auth != nil), isolating authenticated renders in a fresh VM.
func FreshOnAuth(re *core.RequestEvent) bool {
	return re != nil && re.Auth != nil
}

// Handler returns a PocketBase route handler that renders requests via renderer.Fetch
// (or renderer.ServeFetch when Stream is true, or Cache.Fetch when Cache is set),
// guards against SSR subrequest recursion, copies response headers, and streams the body.
func Handler(renderer *pbssr.Renderer, opts HandlerOptions) func(*core.RequestEvent) error {
	return func(re *core.RequestEvent) error {
		if pbssr.IsSubrequest(re.Request) {
			return router.NewNotFoundError("", nil)
		}
		if renderer == nil && (opts.Stream || opts.Cache == nil) {
			return handleRenderError(re, errors.New("pbssr/pocketbase: nil renderer"), opts.Fallback)
		}

		origin := opts.Origin
		if opts.OriginFunc != nil {
			if dynamic := opts.OriginFunc(re); dynamic != "" {
				origin = dynamic
			}
		}

		var ctxData any
		if opts.Context != nil {
			var err error
			ctxData, err = opts.Context(re)
			if err != nil {
				return handleRenderError(re, err, opts.Fallback)
			}
		}

		var reqHeaders http.Header
		if opts.RequestHeaders != nil {
			reqHeaders = opts.RequestHeaders(re)
		}

		var subHeaders http.Header
		if opts.SubrequestHeaders != nil {
			subHeaders = opts.SubrequestHeaders(re)
		}

		fetchOpts := pbssr.FetchOptions{
			Origin:            origin,
			Context:           ctxData,
			RequestHeaders:    reqHeaders,
			SubrequestHeaders: subHeaders,
			FreshVM:           opts.FreshVM || (opts.FreshVMFunc != nil && opts.FreshVMFunc(re)),
		}
		if opts.CachePartition != nil {
			fetchOpts.CachePartition = opts.CachePartition(re)
		}
		fetchOpts.BypassCache = opts.BypassCache != nil && opts.BypassCache(re)

		if opts.Stream {
			tw := &trackingResponseWriter{w: re.Response}
			if err := renderer.ServeFetch(tw, re.Request, fetchOpts); err != nil {
				if !tw.wroteHeader {
					return handleRenderError(re, err, opts.Fallback)
				}
				if re.App != nil {
					re.App.Logger().Error("pbssr stream failed after headers sent", "path", re.Request.URL.Path, "error", err)
				}
				return nil
			}
			return nil
		}

		var (
			res *http.Response
			err error
		)
		if opts.Cache != nil {
			res, err = opts.Cache.Fetch(re.Request, fetchOpts)
		} else {
			res, err = renderer.Fetch(re.Request, fetchOpts)
		}
		if err != nil {
			return handleRenderError(re, err, opts.Fallback)
		}
		defer res.Body.Close()

		if opts.Fallback != nil && opts.FallbackOn5xx && res.StatusCode >= http.StatusInternalServerError {
			return opts.Fallback(re, fmt.Errorf("pbssr/pocketbase: upstream SSR status %d", res.StatusCode))
		}

		return writeSSRResponse(re, res)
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

func (tw *trackingResponseWriter) Flush() {
	if f, ok := tw.w.(http.Flusher); ok {
		f.Flush()
	}
}

func (tw *trackingResponseWriter) Unwrap() http.ResponseWriter {
	return tw.w
}

func handleRenderError(re *core.RequestEvent, err error, fallback func(*core.RequestEvent, error) error) error {
	if fallback != nil {
		return fallback(re, err)
	}
	if errors.Is(err, pbssr.ErrBundleNotFound) {
		return router.NewNotFoundError("", err)
	}
	return router.NewInternalServerError("", err)
}

func writeSSRResponse(re *core.RequestEvent, res *http.Response) error {
	dst := re.Response.Header()
	for k, vals := range res.Header {
		if !strings.EqualFold(k, "Set-Cookie") && !strings.EqualFold(k, "Vary") {
			dst.Del(k)
		}
		for _, v := range vals {
			dst.Add(k, v)
		}
	}

	if re.Request.Method == http.MethodHead ||
		res.StatusCode == http.StatusNoContent ||
		res.StatusCode == http.StatusResetContent ||
		res.StatusCode == http.StatusNotModified {
		return re.NoContent(res.StatusCode)
	}

	if contentType := res.Header.Get("Content-Type"); contentType != "" {
		return re.Stream(res.StatusCode, contentType, res.Body)
	}

	re.Response.WriteHeader(res.StatusCode)
	_, err := io.Copy(re.Response, res.Body)
	return err
}
