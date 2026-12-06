package pbssr

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"

	"github.com/dop251/goja"
)

// FetchOptions controls what the bundle can see and fetch for one document request.
type FetchOptions struct {
	// Origin is the configured public origin. Empty uses the in-memory http://127.0.0.1 origin.
	Origin string
	// Context is JSON data passed as the second argument to fetch.
	Context any
	// RequestHeaders are exposed on the JavaScript Request. Incoming headers are opt-in.
	RequestHeaders http.Header
	// SubrequestHeaders are forwarded to the in-process handler.
	SubrequestHeaders http.Header
	// Handler optionally overrides Config.Handler for this fetch call.
	Handler http.Handler
	// FreshVM bypasses the VM pool for this request, running in a new VM that is
	// discarded on completion instead of being returned to the pool.
	FreshVM bool
	// BypassCache skips ResponseCache lookup, storage, and request coalescing,
	// even when the cache uses a custom KeyFunc.
	BypassCache bool
	// CachePartition explicitly permits caching Context-bearing requests under
	// a caller-defined partition. All requests in a partition must share public
	// render inputs; include tenant, locale, or build identifiers when relevant.
	// It never overrides credential, header, Handler, FreshVM, or BypassCache checks.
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

func (r *Renderer) prepareFetch(req *http.Request, options FetchOptions) (*url.URL, []byte, error) {
	if req == nil || req.URL == nil {
		return nil, nil, errors.New("pbssr: fetch requires an HTTP request with a URL")
	}
	if !isSupportedDocumentMethod(req.Method) {
		return nil, nil, fmt.Errorf("pbssr: unsupported document request method %q", req.Method)
	}
	location, err := parseRenderOrigin(options.Origin)
	if err != nil {
		return nil, nil, err
	}
	if req.URL.Path != "" {
		location.Path, location.RawPath = req.URL.Path, req.URL.RawPath
	}
	location.RawQuery, location.ForceQuery = req.URL.RawQuery, req.URL.ForceQuery

	reqBody, err := readBoundedRequestBody(req, r.cfg.MaxRequestBodyBytes)
	if err != nil {
		return nil, nil, err
	}
	return location, reqBody, nil
}

// Fetch calls the bundle's fetch(Request, context) entry and returns a buffered
// HTTP response. The caller owns its response body.
func (r *Renderer) Fetch(req *http.Request, options FetchOptions) (*http.Response, error) {
	location, reqBody, err := r.prepareFetch(req, options)
	if err != nil {
		return nil, err
	}

	return runWithOptions(r, req.Context(), options.FreshVM, func(ctx context.Context, pvm *pooledVM) (*http.Response, error) {
		handler := options.Handler
		if handler == nil {
			handler = r.cfg.Handler
		}
		pvm.ctx.setRequest(ctx, location, options.SubrequestHeaders, handler)
		return pvm.fetch(req, options, reqBody, r.cfg.MaxResponseBodyBytes)
	})
}

// ServeFetch calls the bundle's fetch(Request, context) entry and streams the
// response incrementally to w, flushing each ReadableStream chunk as it arrives.
func (r *Renderer) ServeFetch(w http.ResponseWriter, req *http.Request, options FetchOptions) error {
	if w == nil {
		return errors.New("pbssr: ServeFetch requires a non-nil ResponseWriter")
	}
	location, reqBody, err := r.prepareFetch(req, options)
	if err != nil {
		return err
	}

	_, err = runWithOptions(r, req.Context(), options.FreshVM, func(ctx context.Context, pvm *pooledVM) (*struct{}, error) {
		handler := options.Handler
		if handler == nil {
			handler = r.cfg.Handler
		}
		pvm.ctx.setRequest(ctx, location, options.SubrequestHeaders, handler)
		if err := pvm.serveFetch(w, req, options, reqBody, r.cfg.MaxResponseBodyBytes); err != nil {
			return nil, err
		}
		return &struct{}{}, nil
	})
	return err
}

func (pvm *pooledVM) invokeFetchEntry(req *http.Request, options FetchOptions, reqBody []byte) (*goja.Object, int, http.Header, error) {
	vm := pvm.vm
	data, err := parseJSON(vm, options.Context)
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
	request, err := vm.New(vm.Get("Request"), vm.ToValue(pvm.ctx.location.String()), init)
	if err != nil {
		return nil, 0, nil, fmt.Errorf("pbssr: create request: %w", err)
	}
	entry := pvm.entry
	exported := entry.Get("default")
	var value goja.Value
	if fn, ok := goja.AssertFunction(exported); ok {
		value, err = fn(goja.Undefined(), request, data)
		if err == nil {
			value, err = pvm.await(value)
		}
	} else if fn, ok := goja.AssertFunction(entry); ok {
		value, err = fn(goja.Undefined(), request, data)
		if err == nil {
			value, err = pvm.await(value)
		}
	} else {
		if object, ok := exported.(*goja.Object); ok {
			if _, callable := goja.AssertFunction(object.Get("fetch")); callable {
				entry = object
			}
		}
		value, err = pvm.call(entry, "fetch", request, data)
	}
	if err != nil {
		return nil, 0, nil, err
	}
	if !vm.InstanceOf(value, vm.Get("Response").ToObject(vm)) {
		return nil, 0, nil, fmt.Errorf("pbssr: fetch entry must return a Response (got %s)", summarizeJSValue(value))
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
	extractHeadersInto(vm, jsHeaders, header)
	return response, code, header, nil
}

func summarizeJSValue(v goja.Value) string {
	if v == nil || goja.IsUndefined(v) {
		return "undefined"
	}
	if goja.IsNull(v) {
		return "null"
	}
	if obj, ok := v.(*goja.Object); ok {
		return obj.ClassName()
	}
	t := v.ExportType()
	typeName := "value"
	if t != nil {
		typeName = t.String()
	}
	s := v.String()
	if len(s) > 48 {
		s = s[:45] + "..."
	}
	return fmt.Sprintf("%s (%s)", typeName, s)
}

func (pvm *pooledVM) readResponseBytes(response *goja.Object, maxRespBytes int64) ([]byte, error) {
	vm := pvm.vm
	readBody, ok := goja.AssertFunction(response.Get("_readBytes"))
	if !ok {
		readBody, ok = goja.AssertFunction(response.Get("arrayBuffer"))
		if !ok {
			return nil, errors.New("pbssr: response has no _readBytes or arrayBuffer method")
		}
	}
	bodyVal, err := readBody(response)
	if err == nil {
		bodyVal, err = pvm.await(bodyVal)
	}
	if err != nil {
		return nil, fmt.Errorf("pbssr: read response body: %w", err)
	}
	rawBytes, err := extractBytes(vm, bodyVal)
	if err != nil {
		return nil, fmt.Errorf("pbssr: decode response body: %w", err)
	}
	bodyBytes := bytes.Clone(rawBytes)
	if maxRespBytes > 0 && int64(len(bodyBytes)) > maxRespBytes {
		return nil, ErrResponseBodyTooLarge
	}
	return bodyBytes, nil
}

func (pvm *pooledVM) fetch(req *http.Request, options FetchOptions, reqBody []byte, maxRespBytes int64) (*http.Response, error) {
	response, code, header, err := pvm.invokeFetchEntry(req, options, reqBody)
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
	if req.Method == http.MethodHead {
		if n, err := strconv.ParseInt(header.Get("Content-Length"), 10, 64); err == nil && n >= 0 {
			out.ContentLength = n
		}
		return out, nil
	}
	if code == 204 || code == 205 || code == 304 {
		return out, nil
	}

	bodyBytes, err := pvm.readResponseBytes(response, maxRespBytes)
	if err != nil {
		return nil, err
	}
	out.Body = io.NopCloser(bytes.NewReader(bodyBytes))
	out.ContentLength = int64(len(bodyBytes))
	return out, nil
}

func (pvm *pooledVM) serveFetch(w http.ResponseWriter, req *http.Request, options FetchOptions, reqBody []byte, maxRespBytes int64) error {
	response, code, header, err := pvm.invokeFetchEntry(req, options, reqBody)
	if err != nil {
		return err
	}

	copyResponseHeaders(w.Header(), header)
	w.WriteHeader(code)
	flusher, hasFlusher := w.(http.Flusher)

	if req.Method == http.MethodHead || code == 204 || code == 205 || code == 304 {
		if hasFlusher {
			flusher.Flush()
		}
		return nil
	}

	vm := pvm.vm
	streamVal := response.Get("_stream")
	if streamVal != nil && !goja.IsUndefined(streamVal) && !goja.IsNull(streamVal) {
		streamObj := streamVal.ToObject(vm)
		if getReader, ok := goja.AssertFunction(streamObj.Get("getReader")); ok {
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
				stepVal, err := pvm.await(readPromise)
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
				if raw, err := extractBytes(vm, chunkVal); err == nil {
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
				if _, err := w.Write(chunk); err != nil {
					if hasCancel {
						_, _ = cancelFn(readerObj, vm.ToValue(err.Error()))
					}
					return fmt.Errorf("pbssr: write stream chunk: %w", err)
				}
				if hasFlusher {
					flusher.Flush()
				}
			}
			_ = response.Set("bodyUsed", true)
			if written == 0 && hasFlusher {
				flusher.Flush()
			}
			return nil
		}
	}

	bodyBytes, err := pvm.readResponseBytes(response, maxRespBytes)
	if err != nil {
		return err
	}
	if len(bodyBytes) > 0 {
		if _, err := w.Write(bodyBytes); err != nil {
			return fmt.Errorf("pbssr: write response body: %w", err)
		}
	}
	if hasFlusher {
		flusher.Flush()
	}
	return nil
}
