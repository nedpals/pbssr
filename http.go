package pbssr

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"

	"github.com/dop251/goja"
	"github.com/nedpals/playground/pbssr/fetch"
	"github.com/nedpals/playground/pbssr/runtime"
)

// FetchOptions controls what the bundle can see and fetch for one document request.
type FetchOptions struct {
	// Visibility defaults to Auto. Public asserts the render is public, including
	// its URL, body, and any data the bundle loads.
	Visibility Visibility
	// Sensitive lets host policy mark a request private, including custom auth
	// and sensitive URLs. It takes precedence over Public.
	Sensitive bool
	// AllowPooledVM opts an audited, stateless Public render into VM reuse.
	AllowPooledVM bool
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
	// FreshVM bypasses the VM pool for this request, running in a new VM that is
	// discarded on completion instead of being returned to the pool. It also
	// bypasses the shared response cache so the render runs.
	FreshVM bool
	// BypassCache skips ResponseCache lookup, storage, and request coalescing,
	// even when the cache uses a custom KeyFunc.
	BypassCache bool
	// CachePartition names the cache variant for a public render. Public renders
	// with application Context need a partition for shared cache eligibility.
	CachePartition string
}

func isSupportedDocumentMethod(method string) bool {
	switch method {
	case http.MethodGet,
		http.MethodHead,
		http.MethodPost,
		http.MethodPut,
		http.MethodPatch,
		http.MethodDelete,
		http.MethodOptions:
		return true
	default:
		return false
	}
}

func reqMethod(req *http.Request) string {
	if req == nil {
		return ""
	}
	return req.Method
}

func (r *Renderer) emitIsolationDenied(req *http.Request, reason string, statusCode int) {
	r.emit(DecisionEvent{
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
	r.emit(DecisionEvent{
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
	return r.fetch(req, options, EvaluateRequestPrivacy(req, options))
}

func (r *Renderer) fetch(req *http.Request, options FetchOptions, decision RequestPrivacyDecision) (*http.Response, error) {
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
		resp, err := r.fetchFromVM(v, location, req, options, reqBody)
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
	if w == nil {
		return errors.New("pbssr: ServeFetch requires a non-nil ResponseWriter")
	}
	return r.serveFetch(w, req, options, evaluateRequestPrivacy(req, options, w.Header()))
}

func (r *Renderer) serveFetch(w http.ResponseWriter, req *http.Request, options FetchOptions, decision RequestPrivacyDecision) error {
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
	decision.ApplyResponseHeaders(w.Header())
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
		return r.serveFetchFromVM(v, location, w, req, options, reqBody)
	})
}

func (r *Renderer) invokeFetchEntry(v *runtime.VM, location *url.URL, req *http.Request, options FetchOptions, reqBody []byte) (*goja.Object, int, http.Header, error) {
	vm := v.Goja()
	data, err := runtime.ParseJSON(vm, options.Context)
	if err != nil {
		return nil, 0, nil, fmt.Errorf("pbssr: encode request context: %w", err)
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
					tryStreamMethod(vm, stream, "cancel", vm.ToValue("invalid response metadata"))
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

func (r *Renderer) fetchFromVM(v *runtime.VM, location *url.URL, req *http.Request, options FetchOptions, reqBody []byte) (*http.Response, error) {
	response, code, header, err := r.invokeFetchEntry(v, location, req, options, reqBody)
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

func (r *Renderer) serveFetchFromVM(v *runtime.VM, location *url.URL, w http.ResponseWriter, req *http.Request, options FetchOptions, reqBody []byte) error {
	response, code, header, err := r.invokeFetchEntry(v, location, req, options, reqBody)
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
