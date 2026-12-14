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

func readBoundedRequestBody(req *http.Request, maxBytes int64) ([]byte, error) {
	if req.Method == http.MethodGet || req.Method == http.MethodHead || req.Body == nil || req.Body == http.NoBody {
		return nil, nil
	}
	if maxBytes == 0 {
		maxBytes = defaultMaxRequestBodyBytes
	}
	if maxBytes < 0 {
		body, err := io.ReadAll(req.Body)
		if err != nil {
			return nil, fmt.Errorf("pbssr: read request body: %w", err)
		}
		return body, nil
	}
	body, err := io.ReadAll(io.LimitReader(req.Body, maxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("pbssr: read request body: %w", err)
	}
	if int64(len(body)) > maxBytes {
		return nil, ErrRequestBodyTooLarge
	}
	return body, nil
}

func (r *Renderer) prepareFetch(req *http.Request, location url.URL) (*url.URL, []byte, error) {
	if req == nil || req.URL == nil {
		return nil, nil, errors.New("pbssr: fetch requires an HTTP request with a URL")
	}
	if !isSupportedDocumentMethod(req.Method) {
		return nil, nil, fmt.Errorf("pbssr: unsupported document request method %q", req.Method)
	}
	if req.URL.Path != "" {
		location.Path, location.RawPath = req.URL.Path, req.URL.RawPath
	}
	location.RawQuery, location.ForceQuery = req.URL.RawQuery, req.URL.ForceQuery

	reqBody, err := readBoundedRequestBody(req, r.cfg.MaxRequestBodyBytes)
	if err != nil {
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
	resolved, err := resolveFetchOptions(req, options, r.cfg.TrustedProxy)
	if err != nil {
		return nil, err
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
		handler = r.cfg.Handler
	}
	runCtx := fetch.WithRequest(req.Context(), fetch.RequestScope{
		Location:          location,
		SubrequestHeaders: options.SubrequestHeaders,
		Handler:           handler,
	})

	var out *http.Response
	err = r.rt.Run(runCtx, runtime.RunOptions{FreshVM: decision.FreshVM}, func(_ context.Context, v *runtime.VM) error {
		resp, err := fetchFromVM(v, location, req, options, reqBody, r.cfg.MaxResponseBodyBytes)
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
	resolved, err := resolveFetchOptions(req, options, r.cfg.TrustedProxy)
	if err != nil {
		decision.ApplyResponseHeaders(w.Header())
		return err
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
		handler = r.cfg.Handler
	}
	runCtx := fetch.WithRequest(req.Context(), fetch.RequestScope{
		Location:          location,
		SubrequestHeaders: options.SubrequestHeaders,
		Handler:           handler,
	})

	return r.rt.Run(runCtx, runtime.RunOptions{FreshVM: decision.FreshVM}, func(_ context.Context, v *runtime.VM) error {
		return serveFetchFromVM(v, location, w, req, options, reqBody, r.cfg.MaxResponseBodyBytes)
	})
}

func invokeFetchEntry(v *runtime.VM, location *url.URL, req *http.Request, options FetchOptions, reqBody []byte) (*goja.Object, int, http.Header, error) {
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
			return nil, 0, nil, fmt.Errorf("pbssr: entry %q is not a function (expected `export default (req, ctx) => Response` or `export default { fetch(req, ctx) {} }`)", "fetch")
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
	code := int(response.Get("status").ToInteger())
	if code < 200 || code > 599 {
		return nil, 0, nil, fmt.Errorf("pbssr: invalid response status %d", code)
	}
	jsHeaders, ok := response.Get("headers").(*goja.Object)
	if !ok {
		return nil, 0, nil, errors.New("pbssr: response has no Headers object")
	}
	header := make(http.Header)
	fetch.ExtractHeadersInto(vm, jsHeaders, header)
	return response, code, header, nil
}

func readResponseBytes(v *runtime.VM, response *goja.Object, maxRespBytes int64) ([]byte, error) {
	vm := v.Goja()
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
	bodyBytes := bytes.Clone(rawBytes)
	if maxRespBytes > 0 && int64(len(bodyBytes)) > maxRespBytes {
		return nil, ErrResponseBodyTooLarge
	}
	return bodyBytes, nil
}

func fetchFromVM(v *runtime.VM, location *url.URL, req *http.Request, options FetchOptions, reqBody []byte, maxRespBytes int64) (*http.Response, error) {
	response, code, header, err := invokeFetchEntry(v, location, req, options, reqBody)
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

	bodyBytes, err := readResponseBytes(v, response, maxRespBytes)
	if err != nil {
		return nil, err
	}
	out.Body = io.NopCloser(bytes.NewReader(bodyBytes))
	out.ContentLength = int64(len(bodyBytes))
	return out, nil
}

func serveFetchFromVM(v *runtime.VM, location *url.URL, w http.ResponseWriter, req *http.Request, options FetchOptions, reqBody []byte, maxRespBytes int64) error {
	response, code, header, err := invokeFetchEntry(v, location, req, options, reqBody)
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

	vm := v.Goja()
	streamVal := response.Get("_stream")
	if presentJSValue(streamVal) {
		streamObj := streamVal.ToObject(vm)
		if getReader, ok := goja.AssertFunction(streamObj.Get("getReader")); ok {
			writePageHeader(w, code, header, -1)
			if bu := response.Get("bodyUsed"); bu != nil && bu.ToBoolean() {
				return errors.New("pbssr: response body has already been read")
			}
			readerVal, err := getReader(streamObj)
			if err != nil {
				return fmt.Errorf("pbssr: get stream reader: %w", err)
			}
			readerObj := readerVal.ToObject(vm)
			readFn, ok := goja.AssertFunction(readerObj.Get("read"))
			if !ok {
				return errors.New("pbssr: stream reader has no read method")
			}
			cancelFn, hasCancel := goja.AssertFunction(readerObj.Get("cancel"))

			var written int64
			for {
				readPromise, err := readFn(readerObj)
				if err != nil {
					return fmt.Errorf("pbssr: read stream chunk: %w", err)
				}
				stepVal, err := v.Await(readPromise)
				if err != nil {
					return fmt.Errorf("pbssr: await stream chunk: %w", err)
				}
				stepObj := stepVal.ToObject(vm)
				if doneVal := stepObj.Get("done"); doneVal != nil && doneVal.ToBoolean() {
					break
				}
				chunkVal := stepObj.Get("value")
				if chunkVal == nil || goja.IsUndefined(chunkVal) || goja.IsNull(chunkVal) {
					continue
				}
				var chunk []byte
				if raw, err := runtime.ExtractBytes(vm, chunkVal); err == nil {
					chunk = raw
				} else {
					chunk = []byte(chunkVal.String())
				}
				if len(chunk) == 0 {
					continue
				}
				if maxRespBytes > 0 && written+int64(len(chunk)) > maxRespBytes {
					if hasCancel {
						_, _ = cancelFn(readerObj, vm.ToValue("response body too large"))
					}
					return ErrResponseBodyTooLarge
				}
				written += int64(len(chunk))
				n, err := w.Write(chunk)
				if err == nil && n != len(chunk) {
					err = io.ErrShortWrite
				}
				if err == nil {
					err = flushPage(w)
				}
				if err != nil {
					if hasCancel {
						_, _ = cancelFn(readerObj, vm.ToValue(err.Error()))
					}
					return fmt.Errorf("pbssr: send stream chunk: %w", err)
				}
			}
			_ = response.Set("bodyUsed", true)
			if written == 0 {
				return flushPage(w)
			}
			return nil
		}
	}

	bodyBytes, err := readResponseBytes(v, response, maxRespBytes)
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
