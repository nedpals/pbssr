package pbssr

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"

	"github.com/dop251/goja"
	"github.com/nedpals/playground/pbssr/fetch"
	"github.com/nedpals/playground/pbssr/internal/httpcontract"
	"github.com/nedpals/playground/pbssr/runtime"
)

// FetchOptions controls what the bundle can see and fetch for one document request.
type FetchOptions struct {
	// Policy is the canonical render policy. Its zero value evaluates as
	// private, fresh on a cache miss, and cache-denied.
	Policy RenderPolicy
	// HostResponseHeaders supplies headers already chosen by the host for a
	// buffered call. PBSSR reads these for privacy policy. Writer-based paths
	// also consider the headers on their ResponseWriter.
	HostResponseHeaders http.Header
	// Origin is the host-configured public origin and takes precedence over
	// trusted proxy metadata. With neither source, PBSSR uses http://127.0.0.1.
	Origin string
	// Context is JSON data passed as the second argument to fetch.
	Context any
	// ContextIsPublic explicitly classifies application Context for a Public render.
	// A cache partition alone makes no assertion about Context.
	ContextIsPublic bool
	// RequestHeaders are exposed on the JavaScript Request. Incoming headers are opt-in.
	RequestHeaders http.Header
	// SubrequestHeaders are forwarded to the in-process handler.
	SubrequestHeaders http.Header
	// Handler optionally overrides Config.Handler for this fetch call.
	Handler http.Handler
	// CachePartition names the cache variant for a public render. Public renders
	// with application Context need a partition for shared cache eligibility.
	CachePartition string

	// prepared holds the immutable input snapshot once an execution is
	// prepared. Internal only; callers never set it.
	prepared *preparedFetchInput
}

// maxRequestContextBytes bounds the once-per-execution JSON snapshot of
// FetchOptions.Context.
const maxRequestContextBytes int64 = 1 << 20

// ErrRequestContextTooLarge indicates that the serialized FetchOptions.Context
// exceeded the bounded per-execution snapshot limit.
var ErrRequestContextTooLarge = errors.New("pbssr: request context too large")

// preparedFetchInput is the immutable snapshot of Go-selected request inputs
// used for rendering. Headers are cloned into FetchOptions and Context is
// serialized once to bounded JSON before any VM acquisition, cache key
// decision or background refresh.
type preparedFetchInput struct {
	contextJSON []byte
	hasContext  bool
}

func cloneFetchHeaders(headers http.Header) http.Header {
	if headers == nil {
		return nil
	}
	return headers.Clone()
}

func marshalFetchContext(ctx any) ([]byte, error) {
	raw, err := json.Marshal(ctx)
	if err != nil {
		return nil, fmt.Errorf("pbssr: encode request context: %w", err)
	}
	if int64(len(raw)) > maxRequestContextBytes {
		return nil, fmt.Errorf("pbssr: encode request context: %w", ErrRequestContextTooLarge)
	}
	return raw, nil
}

// prepareFetchOptions snapshots caller-owned mutable inputs once. It is
// idempotent so the exact same snapshot serves privacy evaluation, cache key
// selection, rendering and SWR background refresh.
func prepareFetchOptions(opts FetchOptions) (FetchOptions, error) {
	if opts.prepared != nil {
		return opts, nil
	}
	opts.HostResponseHeaders = cloneFetchHeaders(opts.HostResponseHeaders)
	opts.RequestHeaders = cloneFetchHeaders(opts.RequestHeaders)
	opts.SubrequestHeaders = cloneFetchHeaders(opts.SubrequestHeaders)
	snap := &preparedFetchInput{}
	if opts.Context != nil {
		raw, err := marshalFetchContext(opts.Context)
		if err != nil {
			return FetchOptions{}, err
		}
		snap.contextJSON = raw
		snap.hasContext = true
		// Expose the snapshot as immutable JSON to host callbacks such as
		// CacheConfig.KeyFunc. Rendering reads prepared.contextJSON directly.
		opts.Context = json.RawMessage(raw)
	}
	opts.prepared = snap
	return opts, nil
}

// prepareResolvedFetchOptions snapshots caller-owned mutable inputs once. It is
// idempotent so the exact same snapshot serves cache key selection, rendering
// and SWR background refresh.
func prepareResolvedFetchOptions(resolved resolvedFetchOptions) (resolvedFetchOptions, error) {
	if resolved.prepared != nil {
		return resolved, nil
	}
	if resolved.FetchOptions.prepared != nil {
		resolved.prepared = resolved.FetchOptions.prepared
		return resolved, nil
	}
	opts, err := prepareFetchOptions(resolved.FetchOptions)
	if err != nil {
		return resolvedFetchOptions{}, err
	}
	resolved.FetchOptions = opts
	resolved.prepared = opts.prepared
	return resolved, nil
}

// callbackOptions returns a defensive copy for host callbacks. Mutating it
// cannot change the prepared snapshot used for rendering or refresh.
func (resolved resolvedFetchOptions) callbackOptions() FetchOptions {
	opts := resolved.FetchOptions
	if resolved.prepared != nil && resolved.prepared.hasContext {
		opts.Context = json.RawMessage(bytes.Clone(resolved.prepared.contextJSON))
	}
	opts.HostResponseHeaders = cloneFetchHeaders(opts.HostResponseHeaders)
	opts.RequestHeaders = cloneFetchHeaders(opts.RequestHeaders)
	opts.SubrequestHeaders = cloneFetchHeaders(opts.SubrequestHeaders)
	return opts
}

func isSupportedDocumentMethod(method string) bool {
	return httpcontract.IsSupportedDocumentMethod(method)
}

func reqMethod(req *http.Request) string {
	if req == nil {
		return ""
	}
	return req.Method
}

// requestContext returns the active HTTP request context, or
// context.Background() for lifecycle paths without a request.
func requestContext(req *http.Request) context.Context {
	if req != nil && req.Context() != nil {
		return req.Context()
	}
	return context.Background()
}

func (r *Renderer) emitIsolationDenied(req *http.Request, reason string, statusCode int) {
	r.emit(requestContext(req), DecisionEvent{
		Event:      EventIsolationDecision,
		Outcome:    "denied",
		Reason:     reason,
		StatusCode: statusCode,
		Method:     reqMethod(req),
	})
}

func (r *Renderer) emitIsolationDecision(req *http.Request, decision RequestPrivacyDecision) {
	outcome := "reusable_vm"
	if decision.FreshVM {
		outcome = "fresh_vm"
	}
	reason := "public_pooled"
	var reasons []string
	if len(decision.Reasons) > 0 {
		reason = string(decision.Reasons[0])
		reasons = make([]string, len(decision.Reasons))
		for i, pr := range decision.Reasons {
			reasons[i] = string(pr)
		}
	} else if decision.FreshVM {
		reason = "public_fresh_default"
	}
	r.emit(requestContext(req), DecisionEvent{
		Event:   EventIsolationDecision,
		Outcome: outcome,
		Reason:  reason,
		Reasons: reasons,
		Method:  reqMethod(req),
	})
}

func canProceedToFetch(req *http.Request) bool {
	return req != nil && req.URL != nil && isSupportedDocumentMethod(req.Method)
}

func (r *Renderer) resolveFetchOptions(req *http.Request, opts FetchOptions) (resolvedFetchOptions, error) {
	if err := r.checkFetchHeaders(req, opts); err != nil {
		r.emitIsolationDenied(req, "request_headers_too_large", http.StatusRequestHeaderFieldsTooLarge)
		return resolvedFetchOptions{}, rejectRequestBody(req, err)
	}
	resolved, err := resolveFetchOptions(req, opts, r.cfg.TrustedProxy)
	if err != nil {
		reason := "invalid_origin"
		if errors.Is(err, ErrInvalidProxyOrigin) {
			reason = "invalid_proxy_origin"
		}
		r.emitIsolationDenied(req, reason, http.StatusBadRequest)
		return resolvedFetchOptions{}, err
	}
	return resolved, nil
}

func (r *Renderer) prepareFetch(req *http.Request, location url.URL) (*url.URL, []byte, error) {
	if req == nil || req.URL == nil {
		r.emitIsolationDenied(req, "invalid_request", 0)
		return nil, nil, errors.New("pbssr: fetch requires an HTTP request with a URL")
	}
	if !isSupportedDocumentMethod(req.Method) {
		r.emitIsolationDenied(req, "unsupported_method", 0)
		return nil, nil, fmt.Errorf("pbssr: unsupported document request method %q", req.Method)
	}
	if req.URL.Path != "" {
		location.Path, location.RawPath = req.URL.Path, req.URL.RawPath
	}
	location.RawQuery, location.ForceQuery = req.URL.RawQuery, req.URL.ForceQuery

	reqBody, err := readBoundedRequestBody(req, r.cfg.MaxRequestBodyBytes)
	if err != nil {
		if errors.Is(err, ErrRequestBodyTooLarge) {
			r.emitIsolationDenied(req, "request_body_too_large", http.StatusRequestEntityTooLarge)
		} else {
			r.emitIsolationDenied(req, "request_body_error", 0)
		}
		return nil, nil, err
	}
	return &location, reqBody, nil
}

// Fetch calls the bundle's fetch(Request, context) entry and returns a buffered
// HTTP response. The caller owns its response body.
func (r *Renderer) Fetch(req *http.Request, options FetchOptions) (*http.Response, error) {
	if err := r.ValidateConfig(); err != nil {
		return nil, err
	}
	prepared, err := prepareFetchOptions(options)
	if err != nil {
		r.emitIsolationDenied(req, "invalid_request_context", 0)
		return nil, err
	}
	return r.fetch(req, prepared, EvaluateRequestPrivacy(req, prepared))
}

func (r *Renderer) fetch(req *http.Request, options FetchOptions, decision RequestPrivacyDecision) (*http.Response, error) {
	if err := r.ValidateConfig(); err != nil {
		return nil, err
	}
	resolved, err := r.resolveFetchOptions(req, options)
	if err != nil {
		return nil, err
	}
	if canProceedToFetch(req) {
		r.emitIsolationDecision(req, decision)
	}
	return r.fetchResolved(req, resolved, decision)
}

func (r *Renderer) fetchResolved(req *http.Request, resolved resolvedFetchOptions, decision RequestPrivacyDecision) (*http.Response, error) {
	if err := r.ValidateConfig(); err != nil {
		return nil, err
	}
	var err error
	resolved, err = prepareResolvedFetchOptions(resolved)
	if err != nil {
		return nil, err
	}
	location, reqBody, err := r.prepareFetch(req, resolved.origin)
	if err != nil {
		return nil, err
	}

	options := resolved.FetchOptions
	handler := options.Handler
	if handler == nil {
		handler = r.cfg.Fetch.Handler
	}
	runCtx := fetch.WithRequest(req.Context(), fetch.RequestScope{
		Location:          location,
		SubrequestHeaders: options.SubrequestHeaders,
		Handler:           handler,
	})

	var out *http.Response
	err = r.rt.Run(runCtx, runtime.RunOptions{AllowPooledVM: !decision.FreshVM}, func(_ context.Context, v *runtime.VM) error {
		resp, err := r.fetchFromVM(v, location, req, options, resolved.prepared, reqBody)
		if err != nil {
			return err
		}
		out = resp
		return nil
	})
	if err != nil {
		return nil, err
	}
	decision.ApplyResponseHeaders(out.Header)
	return out, nil
}

// ServeFetch calls the bundle's fetch(Request, context) entry and streams the
// response incrementally to w, flushing each ReadableStream chunk as it arrives.
func (r *Renderer) ServeFetch(w http.ResponseWriter, req *http.Request, options FetchOptions) error {
	if err := r.ValidateConfig(); err != nil {
		return err
	}
	if w == nil {
		return errors.New("pbssr: ServeFetch requires a non-nil ResponseWriter")
	}
	prepared, err := prepareFetchOptions(options)
	if err != nil {
		r.emitIsolationDenied(req, "invalid_request_context", 0)
		RequestPrivacyDecision{Visibility: Private}.ApplyResponseHeaders(w.Header())
		return err
	}
	return r.serveFetch(w, req, prepared, evaluateRequestPrivacy(req, prepared, w.Header()))
}

func (r *Renderer) serveFetch(w http.ResponseWriter, req *http.Request, options FetchOptions, decision RequestPrivacyDecision) error {
	if err := r.ValidateConfig(); err != nil {
		return err
	}
	if responseCommitted(w) {
		return errResponseCommitted
	}
	resolved, err := r.resolveFetchOptions(req, options)
	if err != nil {
		decision.ApplyResponseHeaders(w.Header())
		return err
	}
	if canProceedToFetch(req) {
		r.emitIsolationDecision(req, decision)
	}
	return r.serveFetchResolved(w, req, resolved, decision)
}

func (r *Renderer) serveFetchResolved(w http.ResponseWriter, req *http.Request, resolved resolvedFetchOptions, decision RequestPrivacyDecision) error {
	if err := r.ValidateConfig(); err != nil {
		return err
	}
	decision.ApplyResponseHeaders(w.Header())
	var err error
	resolved, err = prepareResolvedFetchOptions(resolved)
	if err != nil {
		return err
	}
	location, reqBody, err := r.prepareFetch(req, resolved.origin)
	if err != nil {
		return err
	}

	options := resolved.FetchOptions
	handler := options.Handler
	if handler == nil {
		handler = r.cfg.Fetch.Handler
	}
	runCtx := fetch.WithRequest(req.Context(), fetch.RequestScope{
		Location:          location,
		SubrequestHeaders: options.SubrequestHeaders,
		Handler:           handler,
	})

	return r.rt.Run(runCtx, runtime.RunOptions{AllowPooledVM: !decision.FreshVM}, func(_ context.Context, v *runtime.VM) error {
		return r.serveFetchFromVM(v, location, w, req, options, resolved.prepared, reqBody)
	})
}

func (r *Renderer) invokeFetchEntry(v *runtime.VM, location *url.URL, req *http.Request, options FetchOptions, input *preparedFetchInput, reqBody []byte) (*goja.Object, int, http.Header, error) {
	vm := v.Goja()
	data := goja.Null()
	if input != nil && input.hasContext {
		parsed, err := runtime.ParseJSON(vm, json.RawMessage(input.contextJSON))
		if err != nil {
			return nil, 0, nil, fmt.Errorf("pbssr: encode request context: %w", err)
		}
		data = parsed
	}
	init := vm.NewObject()
	_ = init.Set("method", req.Method)
	var headers []any
	for key, values := range options.RequestHeaders {
		for _, value := range values {
			headers = append(headers, vm.NewArray(key, value))
		}
	}
	_ = init.Set("headers", vm.NewArray(headers...))
	if len(reqBody) > 0 {
		ab := vm.NewArrayBuffer(reqBody)
		u8, err := vm.New(vm.Get("Uint8Array"), vm.ToValue(ab))
		if err != nil {
			return nil, 0, nil, fmt.Errorf("pbssr: encode request body: %w", err)
		}
		_ = init.Set("body", u8)
	}
	request, err := vm.New(vm.Get("Request"), vm.ToValue(location.String()), init)
	if err != nil {
		return nil, 0, nil, fmt.Errorf("pbssr: create request: %w", err)
	}
	entry := v.Entry()
	exported := entry.Get("default")
	var value goja.Value
	if fn, ok := goja.AssertFunction(exported); ok {
		value, err = fn(goja.Undefined(), request, data)
		if err == nil {
			value, err = v.Await(value)
		}
	} else if fn, ok := goja.AssertFunction(entry); ok {
		value, err = fn(goja.Undefined(), request, data)
		if err == nil {
			value, err = v.Await(value)
		}
	} else {
		if object, ok := exported.(*goja.Object); ok {
			if _, callable := goja.AssertFunction(object.Get("fetch")); callable {
				entry = object
			}
		}
		if _, ok := goja.AssertFunction(entry.Get("fetch")); !ok {
			return nil, 0, nil, errMissingFetch
		}
		value, err = v.CallEntry(entry, "fetch", request, data)
		if err == nil && (value == nil || goja.IsUndefined(value) || goja.IsNull(value)) {
			return nil, 0, nil, fmt.Errorf("pbssr: entry %q returned no result", "fetch")
		}
	}
	if err != nil {
		return nil, 0, nil, err
	}
	if !vm.InstanceOf(value, vm.Get("Response").ToObject(vm)) {
		return nil, 0, nil, fmt.Errorf("pbssr: fetch entry must return a Response (got %s)", runtime.SummarizeJSValue(value))
	}
	response := value.ToObject(vm)
	accepted := false
	defer func() {
		if !accepted {
			_ = vm.Try(func() {
				if stream := responseStream(vm, response); stream != nil {
					scope := newResponseStreamScope(v)
					scope.tryInvoke(stream, "cancel", vm.ToValue("invalid response metadata"))
				}
			})
		}
	}()
	code := int(response.Get("status").ToInteger())
	if code < 200 || code > 599 {
		return nil, 0, nil, fmt.Errorf("pbssr: invalid response status %d", code)
	}
	jsHeaders, ok := response.Get("headers").(*goja.Object)
	if !ok {
		return nil, 0, nil, errors.New("pbssr: response has no Headers object")
	}
	header, err := readResponseHeaders(vm, jsHeaders, r.cfg.MaxResponseHeaderBytes)
	if err != nil {
		return nil, 0, nil, err
	}
	accepted = true
	return response, code, header, nil
}

func readResponseBytes(v *runtime.VM, response *goja.Object, maxRespBytes int64) ([]byte, error) {
	vm := v.Goja()
	if stream := responseStream(vm, response); stream != nil {
		if getReader, ok := goja.AssertFunction(stream.Get("getReader")); ok {
			var buf bytes.Buffer
			if err := readResponseStream(v, response, stream, getReader, maxRespBytes, &buf); err != nil {
				return nil, err
			}
			return buf.Bytes(), nil
		}
	}
	readBody, ok := goja.AssertFunction(response.Get("_readBytes"))
	if !ok {
		readBody, ok = goja.AssertFunction(response.Get("arrayBuffer"))
		if !ok {
			return nil, errors.New("pbssr: response has no _readBytes or arrayBuffer method")
		}
	}
	bodyVal, err := readBody(response)
	if err == nil {
		bodyVal, err = v.Await(bodyVal)
	}
	if err != nil {
		return nil, fmt.Errorf("pbssr: read response body: %w", err)
	}
	rawBytes, err := runtime.ExtractBytes(vm, bodyVal)
	if err != nil {
		return nil, fmt.Errorf("pbssr: decode response body: %w", err)
	}
	if maxRespBytes >= 0 && int64(len(rawBytes)) > maxRespBytes {
		return nil, ErrResponseBodyTooLarge
	}
	return bytes.Clone(rawBytes), nil
}

func (r *Renderer) fetchFromVM(v *runtime.VM, location *url.URL, req *http.Request, options FetchOptions, input *preparedFetchInput, reqBody []byte) (*http.Response, error) {
	response, code, header, err := r.invokeFetchEntry(v, location, req, options, input, reqBody)
	if err != nil {
		return nil, err
	}
	out := &http.Response{
		StatusCode: code,
		Status:     fmt.Sprintf("%d %s", code, http.StatusText(code)),
		Header:     header,
		Body:       http.NoBody,
		Request:    req,
	}
	if !statusAllowsBody(code) {
		return out, nil
	}
	if req.Method == http.MethodHead {
		out.ContentLength = headContentLength(v, response)
		return out, nil
	}

	bodyBytes, err := readResponseBytes(v, response, r.cfg.MaxResponseBodyBytes)
	if err != nil {
		return nil, err
	}
	out.Body = io.NopCloser(bytes.NewReader(bodyBytes))
	out.ContentLength = int64(len(bodyBytes))
	return out, nil
}

func (r *Renderer) serveFetchFromVM(v *runtime.VM, location *url.URL, w http.ResponseWriter, req *http.Request, options FetchOptions, input *preparedFetchInput, reqBody []byte) error {
	response, code, header, err := r.invokeFetchEntry(v, location, req, options, input, reqBody)
	if err != nil {
		return err
	}

	if !statusAllowsBody(code) || req.Method == http.MethodHead {
		length := int64(-1)
		if statusAllowsBody(code) {
			length = headContentLength(v, response)
		}
		writePageHeader(w, code, header, length)
		return flushPage(w)
	}

	if stream := responseStream(v.Goja(), response); stream != nil {
		if getReader, ok := goja.AssertFunction(stream.Get("getReader")); ok {
			writePageHeader(w, code, header, -1)
			dst := &streamPageWriter{w: w}
			if err := readResponseStream(v, response, stream, getReader, r.cfg.MaxResponseBodyBytes, dst); err != nil {
				return err
			}
			if !dst.wroteChunk {
				return flushPage(w)
			}
			return nil
		}
	}

	bodyBytes, err := readResponseBytes(v, response, r.cfg.MaxResponseBodyBytes)
	if err != nil {
		return err
	}
	if err := WritePageResponse(w, req, &http.Response{
		StatusCode: code, Header: header, ContentLength: int64(len(bodyBytes)),
		Body: io.NopCloser(bytes.NewReader(bodyBytes)),
	}); err != nil {
		return fmt.Errorf("pbssr: write response body: %w", err)
	}
	return flushPage(w)
}

func presentJSValue(value goja.Value) bool {
	return value != nil && !goja.IsUndefined(value) && !goja.IsNull(value)
}

// HEAD may have an unknown representation length. Inspect fixed bytes without
// pulling a stream or relying on the frontend Content-Length header.
func headContentLength(v *runtime.VM, response *goja.Object) int64 {
	if presentJSValue(response.Get("_stream")) {
		return -1
	}
	if body, err := runtime.ExtractBytes(v.Goja(), response.Get("_bytes")); err == nil {
		return int64(len(body))
	}
	return -1
}

func flushPage(w http.ResponseWriter) error {
	if err := http.NewResponseController(w).Flush(); err != nil && !errors.Is(err, http.ErrNotSupported) {
		return fmt.Errorf("pbssr: flush response: %w", err)
	}
	return nil
}
