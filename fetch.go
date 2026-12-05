package pbssr

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"net/url"
	"reflect"
	"strings"

	"github.com/dop251/goja"
)

const maxFetchRedirects = 5

type subrequestContextKey struct{}

// IsSubrequest reports whether r originated from an in-memory fetch() call during SSR.
func IsSubrequest(r *http.Request) bool {
	if r == nil {
		return false
	}
	v, _ := r.Context().Value(subrequestContextKey{}).(bool)
	return v
}

func installFetchAPI(vm *goja.Runtime, ctx *vmContext) {
	_ = vm.Set("fetch", func(call goja.FunctionCall) goja.Value {
		promise, resolve, reject := vm.NewPromise()

		rejectTypeErr := func(msg string) goja.Value {
			if err := reject(vm.NewTypeError(msg)); err != nil {
				panic(err)
			}
			return vm.ToValue(promise)
		}

		if ctx.maxFetchCount > 0 {
			ctx.fetchCount++
			if ctx.fetchCount > ctx.maxFetchCount {
				return rejectTypeErr("fetch: " + ErrFetchLimitExceeded.Error())
			}
		}

		if len(call.Arguments) == 0 || goja.IsUndefined(call.Argument(0)) {
			return rejectTypeErr("fetch: URL argument is required")
		}

		var rawURL string
		method := http.MethodGet
		headers := make(http.Header)
		var signal goja.Value
		var reqObj *goja.Object
		var bodyBytes []byte
		hasBody := false
		redirectMode := "follow"

		arg0 := call.Argument(0)
		if obj, ok := arg0.(*goja.Object); ok && arg0.ExportType() != nil {
			if urlProp := obj.Get("url"); urlProp != nil && !goja.IsUndefined(urlProp) {
				reqObj = obj
				rawURL = urlProp.String()
				if m := obj.Get("method"); m != nil && !goja.IsUndefined(m) {
					method = strings.ToUpper(m.String())
				}
				extractHeadersInto(vm, obj.Get("headers"), headers)
				signal = obj.Get("signal")
				if red := obj.Get("redirect"); red != nil && !goja.IsUndefined(red) && !goja.IsNull(red) {
					redirectMode = red.String()
				}
			} else if hrefProp := obj.Get("href"); hrefProp != nil && !goja.IsUndefined(hrefProp) {
				rawURL = hrefProp.String()
			} else {
				rawURL = arg0.String()
			}
		} else {
			rawURL = arg0.String()
		}

		initHasBody := false
		if len(call.Arguments) > 1 && !goja.IsUndefined(call.Argument(1)) && !goja.IsNull(call.Argument(1)) {
			initObj := call.Argument(1).ToObject(vm)
			if sig := initObj.Get("signal"); sig != nil && !goja.IsUndefined(sig) {
				signal = sig
			}
			if m := initObj.Get("method"); m != nil && !goja.IsUndefined(m) {
				method = strings.ToUpper(m.String())
			}
			if h := initObj.Get("headers"); h != nil && !goja.IsUndefined(h) && !goja.IsNull(h) {
				clear(headers)
				extractHeadersInto(vm, h, headers)
			}
			if red := initObj.Get("redirect"); red != nil && !goja.IsUndefined(red) && !goja.IsNull(red) {
				redirectMode = red.String()
			}
			if b := initObj.Get("body"); b != nil && !goja.IsUndefined(b) && !goja.IsNull(b) {
				initHasBody = true
				var err error
				bodyBytes, hasBody, err = serializeBody(vm, b, headers, false)
				if err != nil {
					return rejectTypeErr("fetch: invalid request body: " + err.Error())
				}
			}
		}

		if !initHasBody && reqObj != nil {
			var err error
			bodyBytes, hasBody, err = extractRequestBody(vm, ctx, reqObj, headers)
			if err != nil {
				return rejectTypeErr("fetch: invalid request body: " + err.Error())
			}
		}

		switch redirectMode {
		case "follow", "manual", "error":
		default:
			return rejectTypeErr("fetch: invalid redirect mode: " + redirectMode)
		}

		if signal != nil && !goja.IsUndefined(signal) && !goja.IsNull(signal) {
			sig := signal.ToObject(vm)
			if aborted := sig.Get("aborted"); aborted != nil && aborted.ToBoolean() {
				reason := sig.Get("reason")
				if reason == nil || goja.IsUndefined(reason) {
					reason = vm.NewGoError(contextAbortedErr{})
				}
				if err := reject(reason); err != nil {
					panic(err)
				}
				return vm.ToValue(promise)
			}
		}

		var sigObj *goja.Object
		if signal != nil && !goja.IsUndefined(signal) && !goja.IsNull(signal) {
			sigObj = signal.ToObject(vm)
		}

		if ctx.handler == nil {
			return rejectTypeErr("fetch: no HTTP handler configured for SSR")
		}
		if ctx.hostCredentialsOnly && (headers["Cookie"] != nil || headers["Authorization"] != nil) {
			return rejectTypeErr("fetch: SSR credentials must come from the host request")
		}

		base := ctx.location
		if base == nil {
			base, _ = url.Parse("http://127.0.0.1/")
		}
		ref, err := url.Parse(rawURL)
		if err != nil {
			return rejectTypeErr("fetch: invalid URL: " + rawURL)
		}
		resolved := base.ResolveReference(ref)

		doneCh := ctx.asyncDone
		if doneCh == nil {
			return rejectTypeErr("fetch: no active request context")
		}
		subCtx := ctx.subCtx
		if subCtx == nil {
			subCtx = ctx.request
		}
		if subCtx == nil {
			subCtx = context.Background()
		}

		params := subrequestParams{
			handler:      ctx.handler,
			allowFetch:   ctx.allowFetch,
			maxRespBytes: ctx.maxFetchResponseBytes,
			fetchHeaders: headers.Clone(),
			baseURL:      *base,
			resolvedURL:  *resolved,
			method:       method,
			bodyBytes:    bytes.Clone(bodyBytes),
			hasBody:      hasBody,
			redirectMode: redirectMode,
		}
		if ctx.reqHeaders != nil {
			params.reqHeaders = ctx.reqHeaders.Clone()
		}

		// Abort listeners and promise settlement only touch Goja on the VM goroutine.
		renderCtx := subCtx
		subCtx, cancelSubrequest := context.WithCancel(renderCtx)
		settled := false
		detach := func() {}
		finish := func() bool {
			if settled {
				return false
			}
			settled = true
			ctx.pendingAsync--
			cancelSubrequest()
			detach()
			return true
		}
		ctx.pendingAsync++
		ctx.asyncCleanups = append(ctx.asyncCleanups, func() { finish() })
		if sigObj != nil {
			add, ok := goja.AssertFunction(sigObj.Get("addEventListener"))
			if !ok {
				finish()
				return rejectTypeErr("fetch: signal must be an AbortSignal")
			}
			listener := vm.ToValue(func(goja.FunctionCall) goja.Value {
				if finish() {
					reason := sigObj.Get("reason")
					if reason == nil || goja.IsUndefined(reason) {
						reason = vm.NewGoError(contextAbortedErr{})
					}
					if err := reject(reason); err != nil {
						panic(err)
					}
				}
				return goja.Undefined()
			})
			detach = func() {
				if remove, ok := goja.AssertFunction(sigObj.Get("removeEventListener")); ok {
					_, _ = remove(sigObj, vm.ToValue("abort"), listener)
				}
			}
			if _, err := add(sigObj, vm.ToValue("abort"), listener); err != nil {
				finish()
				panic(err)
			}
		}
		go func() {
			var complete func()
			defer func() {
				if rec := recover(); rec != nil {
					complete = func() {
						panic(rec)
					}
				}
				if complete == nil {
					return
				}
				select {
				case doneCh <- func() {
					if finish() {
						complete()
					}
				}:
				case <-renderCtx.Done():
				}
			}()

			res := executeSubrequest(subCtx, params)
			complete = func() {
				if sigObj != nil {
					if aborted := sigObj.Get("aborted"); aborted != nil && aborted.ToBoolean() {
						reason := sigObj.Get("reason")
						if reason == nil || goja.IsUndefined(reason) {
							reason = vm.NewGoError(contextAbortedErr{})
						}
						if err := reject(reason); err != nil {
							panic(err)
						}
						return
					}
				}
				if res.ctxErr != nil {
					if err := reject(vm.NewGoError(res.ctxErr)); err != nil {
						panic(err)
					}
					return
				}
				if res.typeErr != "" {
					if err := reject(vm.NewTypeError(res.typeErr)); err != nil {
						panic(err)
					}
					return
				}
				if res.goErr != nil {
					if err := reject(vm.NewGoError(res.goErr)); err != nil {
						panic(err)
					}
					return
				}
				respObj := buildResponseObject(vm, res.status, res.finalURL, res.headers, res.body, res.redirected)
				if err := resolve(respObj); err != nil {
					panic(err)
				}
			}
		}()

		return vm.ToValue(promise)
	})
}

type subrequestParams struct {
	handler      http.Handler
	allowFetch   func(*http.Request) bool
	maxRespBytes int
	reqHeaders   http.Header
	fetchHeaders http.Header
	baseURL      url.URL
	resolvedURL  url.URL
	method       string
	bodyBytes    []byte
	hasBody      bool
	redirectMode string
}

type subrequestResult struct {
	status     int
	finalURL   string
	headers    http.Header
	body       []byte
	redirected bool
	typeErr    string
	goErr      error
	ctxErr     error
}

func executeSubrequest(subCtx context.Context, p subrequestParams) subrequestResult {
	redirects := 0
	resolved := p.resolvedURL
	method := p.method
	bodyBytes := p.bodyBytes
	hasBody := p.hasBody
	headers := p.fetchHeaders

	for {
		if err := subCtx.Err(); err != nil {
			return subrequestResult{ctxErr: err}
		}

		sameOrigin := resolved.Scheme == p.baseURL.Scheme && strings.EqualFold(resolved.Host, p.baseURL.Host)
		// Modules initialized before a request can retain the Goja location's in-memory origin.
		inMemoryOrigin := resolved.Scheme == "http" && resolved.Host == "127.0.0.1"
		if (!sameOrigin && !inMemoryOrigin) || resolved.User != nil || resolved.Opaque != "" {
			return subrequestResult{typeErr: "fetch: external network requests are disabled during SSR: " + resolved.String()}
		}

		target := resolved.RequestURI()
		if target == "" {
			target = "/"
		}
		var bodyReader io.Reader
		if hasBody {
			bodyReader = bytes.NewReader(bodyBytes)
		}
		req, err := newSubrequest(method, target, bodyReader)
		if err != nil {
			return subrequestResult{typeErr: "fetch: invalid subrequest"}
		}
		req = req.WithContext(context.WithValue(subCtx, subrequestContextKey{}, true))
		req.Host = resolved.Host
		req.URL.Scheme = resolved.Scheme
		req.URL.Host = resolved.Host
		for k, vals := range p.reqHeaders {
			for _, v := range vals {
				req.Header.Add(k, v)
			}
		}
		for k, vals := range headers {
			req.Header.Del(k)
			for _, v := range vals {
				req.Header.Add(k, v)
			}
		}
		if p.allowFetch != nil && !p.allowFetch(req) {
			return subrequestResult{typeErr: "fetch: subrequest is not allowed during SSR"}
		}

		rec := httptest.NewRecorder()
		if p.maxRespBytes > 0 {
			limited := &limitedRecorder{ResponseRecorder: rec, remaining: p.maxRespBytes}
			p.handler.ServeHTTP(limited, req)
			if limited.exceeded {
				return subrequestResult{typeErr: "fetch: SSR subresponse exceeded the buffer limit"}
			}
		} else {
			p.handler.ServeHTTP(rec, req)
		}

		if err := subCtx.Err(); err != nil {
			return subrequestResult{ctxErr: err}
		}

		res := rec.Result()
		respBody, err := io.ReadAll(res.Body)
		_ = res.Body.Close()
		if err != nil {
			return subrequestResult{goErr: err}
		}

		loc := res.Header.Get("Location")
		if isRedirectStatus(res.StatusCode) && loc != "" {
			switch p.redirectMode {
			case "error":
				return subrequestResult{typeErr: "fetch: unexpected redirect response"}
			case "manual":
				res.Header.Del("Set-Cookie")
				return subrequestResult{
					status:     res.StatusCode,
					finalURL:   resolved.String(),
					headers:    res.Header,
					body:       respBody,
					redirected: redirects > 0,
				}
			case "follow":
				if redirects >= maxFetchRedirects {
					return subrequestResult{typeErr: "fetch: too many redirects"}
				}
				nextRef, err := url.Parse(loc)
				if err != nil {
					return subrequestResult{typeErr: "fetch: invalid redirect URL: " + loc}
				}
				redirects++
				resolved = *resolved.ResolveReference(nextRef)
				if res.StatusCode == http.StatusSeeOther ||
					((res.StatusCode == http.StatusMovedPermanently || res.StatusCode == http.StatusFound) && method == http.MethodPost) {
					method = http.MethodGet
					bodyBytes = nil
					hasBody = false
					headers.Del("Content-Type")
					headers.Del("Content-Length")
					headers.Del("Content-Encoding")
					headers.Del("Content-Language")
					headers.Del("Content-Location")
				}
				continue
			}
		}

		res.Header.Del("Set-Cookie")
		return subrequestResult{
			status:     res.StatusCode,
			finalURL:   resolved.String(),
			headers:    res.Header,
			body:       respBody,
			redirected: redirects > 0,
		}
	}
}

func isRedirectStatus(code int) bool {
	return code == http.StatusMovedPermanently ||
		code == http.StatusFound ||
		code == http.StatusSeeOther ||
		code == http.StatusTemporaryRedirect ||
		code == http.StatusPermanentRedirect
}

func extractRequestBody(vm *goja.Runtime, ctx *vmContext, reqObj *goja.Object, headers http.Header) ([]byte, bool, error) {
	if fd := reqObj.Get("_formData"); fd != nil && !goja.IsUndefined(fd) && !goja.IsNull(fd) {
		return serializeBody(vm, fd, headers, true)
	}
	if b := reqObj.Get("_bytes"); b != nil && !goja.IsUndefined(b) && !goja.IsNull(b) {
		raw, err := extractBytes(vm, b)
		if err != nil {
			return nil, false, err
		}
		return bytes.Clone(raw), true, nil
	}
	if txt := reqObj.Get("_bodyText"); txt != nil && !goja.IsUndefined(txt) && !goja.IsNull(txt) {
		return []byte(txt.String()), true, nil
	}
	if stream := reqObj.Get("_stream"); stream != nil && !goja.IsUndefined(stream) && !goja.IsNull(stream) {
		if readFn, ok := goja.AssertFunction(reqObj.Get("_readBytes")); ok {
			val, err := readFn(reqObj)
			if err != nil {
				return nil, false, err
			}
			if val != nil && val.ExportType() == reflect.TypeFor[*goja.Promise]() {
				p := val.Export().(*goja.Promise)
				if p.State() == goja.PromiseStatePending && ctx != nil && len(ctx.zeroTimers) > 0 {
					if err := ctx.drainZeroTimers(func() bool {
						return p.State() != goja.PromiseStatePending
					}); err != nil {
						return nil, false, err
					}
				}
				switch p.State() {
				case goja.PromiseStateFulfilled:
					raw, err := extractBytes(vm, p.Result())
					if err != nil {
						return nil, false, err
					}
					return bytes.Clone(raw), true, nil
				case goja.PromiseStateRejected:
					return nil, false, errors.New(formatJSValue(p.Result()))
				default:
					return nil, false, errors.New("request body stream did not settle synchronously")
				}
			}
		}
	}
	return nil, false, nil
}

func serializeBody(vm *goja.Runtime, body goja.Value, headers http.Header, fromRequest bool) ([]byte, bool, error) {
	if body == nil || goja.IsUndefined(body) || goja.IsNull(body) {
		return nil, false, nil
	}
	if raw, err := extractBytes(vm, body); err == nil {
		return bytes.Clone(raw), true, nil
	}
	if obj, ok := body.(*goja.Object); ok {
		if b := obj.Get("_bytes"); b != nil && !goja.IsUndefined(b) && !goja.IsNull(b) {
			if raw, err := extractBytes(vm, b); err == nil {
				if headers.Get("Content-Type") == "" {
					if t := obj.Get("type"); t != nil && !goja.IsUndefined(t) && !goja.IsNull(t) && t.String() != "" {
						headers.Set("Content-Type", t.String())
					}
				}
				return bytes.Clone(raw), true, nil
			}
		}
		if isURLSearchParams(vm, obj) {
			if headers.Get("Content-Type") == "" {
				headers.Set("Content-Type", "application/x-www-form-urlencoded;charset=UTF-8")
			}
			return []byte(body.String()), true, nil
		}
		if entriesVal := obj.Get("_entries"); entriesVal != nil && !goja.IsUndefined(entriesVal) && !goja.IsNull(entriesVal) {
			data, contentType, err := serializeFormData(vm, entriesVal)
			if err != nil {
				return nil, false, err
			}
			if headers.Get("Content-Type") == "" || (fromRequest && headers.Get("Content-Type") == "application/x-www-form-urlencoded;charset=UTF-8") {
				headers.Set("Content-Type", contentType)
			}
			return data, true, nil
		}
	}
	if headers.Get("Content-Type") == "" {
		headers.Set("Content-Type", "text/plain;charset=UTF-8")
	}
	return []byte(body.String()), true, nil
}

func isURLSearchParams(vm *goja.Runtime, obj *goja.Object) bool {
	if p := obj.Get("_pbssrParams"); p != nil && !goja.IsUndefined(p) && !goja.IsNull(p) {
		return true
	}
	ctorVal := vm.Get("URLSearchParams")
	if ctorVal == nil || goja.IsUndefined(ctorVal) || goja.IsNull(ctorVal) {
		return false
	}
	ctorObj, ok := ctorVal.(*goja.Object)
	if !ok {
		return false
	}
	protoVal := ctorObj.Get("prototype")
	if protoVal == nil || goja.IsUndefined(protoVal) || goja.IsNull(protoVal) {
		return false
	}
	targetProto, ok := protoVal.(*goja.Object)
	if !ok {
		return false
	}
	for proto := obj.Prototype(); proto != nil; proto = proto.Prototype() {
		if proto == targetProto {
			return true
		}
	}
	return false
}

var multipartQuoteEscaper = strings.NewReplacer("\\", "\\\\", `"`, `\"`)

func serializeFormData(vm *goja.Runtime, entriesVal goja.Value) ([]byte, string, error) {
	entriesObj := entriesVal.ToObject(vm)
	lengthVal := entriesObj.Get("length")
	var length int64
	if lengthVal != nil && !goja.IsUndefined(lengthVal) && !goja.IsNull(lengthVal) {
		length = lengthVal.ToInteger()
	}

	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for i := int64(0); i < length; i++ {
		pairVal := entriesObj.Get(fmt.Sprintf("%d", i))
		if pairVal == nil || goja.IsUndefined(pairVal) || goja.IsNull(pairVal) {
			continue
		}
		pairObj := pairVal.ToObject(vm)
		keyVal := pairObj.Get("0")
		valVal := pairObj.Get("1")
		if keyVal == nil || valVal == nil {
			continue
		}
		key := keyVal.String()

		if vObj, ok := valVal.(*goja.Object); ok {
			if b := vObj.Get("_bytes"); b != nil && !goja.IsUndefined(b) && !goja.IsNull(b) {
				if raw, err := extractBytes(vm, b); err == nil {
					filename := "blob"
					if nameVal := vObj.Get("name"); nameVal != nil && !goja.IsUndefined(nameVal) && !goja.IsNull(nameVal) && nameVal.String() != "" {
						filename = nameVal.String()
					}
					contentType := "application/octet-stream"
					if typeVal := vObj.Get("type"); typeVal != nil && !goja.IsUndefined(typeVal) && !goja.IsNull(typeVal) && typeVal.String() != "" {
						contentType = typeVal.String()
					}
					h := make(textproto.MIMEHeader)
					h.Set("Content-Disposition", fmt.Sprintf(`form-data; name="%s"; filename="%s"`,
						multipartQuoteEscaper.Replace(key), multipartQuoteEscaper.Replace(filename)))
					h.Set("Content-Type", contentType)
					part, err := mw.CreatePart(h)
					if err != nil {
						return nil, "", err
					}
					if _, err := part.Write(raw); err != nil {
						return nil, "", err
					}
					continue
				}
			}
		}
		if err := mw.WriteField(key, valVal.String()); err != nil {
			return nil, "", err
		}
	}
	if err := mw.Close(); err != nil {
		return nil, "", err
	}
	return buf.Bytes(), mw.FormDataContentType(), nil
}

// Isolate request-line parser panics while retaining server request semantics.
func newSubrequest(method, target string, body io.Reader) (req *http.Request, err error) {
	defer func() {
		if recover() != nil {
			err = errors.New("pbssr: invalid subrequest")
		}
	}()
	return httptest.NewRequest(method, target, body), nil
}

var errFetchResponseTooLarge = errors.New("pbssr: fetch response too large")

type limitedRecorder struct {
	*httptest.ResponseRecorder
	remaining int
	exceeded  bool
}

func (r *limitedRecorder) reserve(size int) bool {
	if r.exceeded || size > r.remaining {
		r.exceeded = true
		return false
	}
	r.remaining -= size
	return true
}

func (r *limitedRecorder) Write(body []byte) (int, error) {
	if !r.reserve(len(body)) {
		return 0, errFetchResponseTooLarge
	}
	return r.ResponseRecorder.Write(body)
}

func (r *limitedRecorder) WriteString(body string) (int, error) {
	if !r.reserve(len(body)) {
		return 0, errFetchResponseTooLarge
	}
	return r.ResponseRecorder.WriteString(body)
}

type contextAbortedErr struct{}

func (contextAbortedErr) Error() string { return "AbortError: The operation was aborted." }

func extractHeadersInto(vm *goja.Runtime, val goja.Value, dst http.Header) {
	if val == nil || goja.IsUndefined(val) || goja.IsNull(val) {
		return
	}
	obj := val.ToObject(vm)
	if obj.ClassName() == "Array" {
		if arr, ok := val.Export().([]any); ok {
			for _, item := range arr {
				if pair, ok := item.([]any); ok && len(pair) >= 2 {
					dst.Add(stringVal(pair[0]), stringVal(pair[1]))
				}
			}
		}
		return
	}
	getSetCookie, hasGetSetCookie := goja.AssertFunction(obj.Get("getSetCookie"))
	if forEachVal := obj.Get("forEach"); forEachVal != nil && !goja.IsUndefined(forEachVal) {
		if forEachFn, ok := goja.AssertFunction(forEachVal); ok {
			_, _ = forEachFn(obj, vm.ToValue(func(call goja.FunctionCall) goja.Value {
				v := call.Argument(0).String()
				k := call.Argument(1).String()
				if hasGetSetCookie && strings.EqualFold(k, "set-cookie") {
					return goja.Undefined()
				}
				dst.Add(k, v)
				return goja.Undefined()
			}))
			if hasGetSetCookie {
				if cookies, err := getSetCookie(obj); err == nil {
					var values []string
					if err := vm.ExportTo(cookies, &values); err == nil {
						for _, cookie := range values {
							dst.Add("Set-Cookie", cookie)
						}
					}
				}
			}
			return
		}
	}
	for _, k := range obj.Keys() {
		dst.Set(k, obj.Get(k).String())
	}
}

func stringVal(v any) string {
	if v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return fmt.Sprint(v)
}

func buildResponseObject(vm *goja.Runtime, status int, resolvedURL string, respHeaders http.Header, body []byte, redirected bool) *goja.Object {
	var hObj *goja.Object
	if headersCtor, ok := goja.AssertConstructor(vm.Get("Headers")); ok {
		if constructed, err := headersCtor(nil); err == nil {
			hObj = constructed
			if appendFn, ok := goja.AssertFunction(hObj.Get("append")); ok {
				for k, vals := range respHeaders {
					for _, v := range vals {
						_, _ = appendFn(hObj, vm.ToValue(k), vm.ToValue(v))
					}
				}
			}
		}
	}

	bodyCopy := bytes.Clone(body)
	if respCtor, ok := goja.AssertConstructor(vm.Get("Response")); ok {
		initObj := vm.NewObject()
		_ = initObj.Set("status", status)
		_ = initObj.Set("statusText", http.StatusText(status))
		if hObj != nil {
			_ = initObj.Set("headers", hObj)
		}
		var bodyArg goja.Value = goja.Null()
		if status != http.StatusNoContent && status != http.StatusResetContent && status != http.StatusNotModified {
			ab := vm.NewArrayBuffer(bodyCopy)
			if u8, err := vm.New(vm.Get("Uint8Array"), vm.ToValue(ab)); err == nil {
				bodyArg = u8
			} else {
				bodyArg = vm.ToValue(string(bodyCopy))
			}
		}
		if resp, err := respCtor(nil, bodyArg, initObj); err == nil {
			_ = resp.Set("url", resolvedURL)
			_ = resp.Set("type", "basic")
			_ = resp.Set("redirected", redirected)
			return resp
		}
	}

	resp := vm.NewObject()
	_ = resp.Set("ok", status >= 200 && status < 300)
	_ = resp.Set("status", status)
	_ = resp.Set("statusText", http.StatusText(status))
	_ = resp.Set("url", resolvedURL)
	_ = resp.Set("type", "basic")
	_ = resp.Set("redirected", redirected)
	_ = resp.Set("bodyUsed", false)
	if hObj != nil {
		_ = resp.Set("headers", hObj)
	}
	return resp
}
