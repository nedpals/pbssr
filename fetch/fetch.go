package fetch

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/dop251/goja"
	"github.com/nedpals/playground/pbssr/runtime"
)

func (m *Module) handleFetchCall(v *runtime.VM, state *vmState, call goja.FunctionCall) goja.Value {
	vm := v.Goja()
	promise, resolve, reject := vm.NewPromise()

	rejectTypeErr := func(msg string) goja.Value {
		if err := reject(vm.NewTypeError(msg)); err != nil {
			panic(err)
		}
		return vm.ToValue(promise)
	}

	if len(call.Arguments) == 0 || goja.IsUndefined(call.Argument(0)) {
		return rejectTypeErr("fetch: URL argument is required")
	}

	req := parseFetchInput(vm, call)

	if m.cfg.MaxFetchCount > 0 {
		state.fetchCount++
		if state.fetchCount > m.cfg.MaxFetchCount {
			return rejectTypeErr(fmt.Sprintf("fetch: %s %s: %s", req.method, req.rawURL, ErrFetchLimitExceeded.Error()))
		}
	}

	if errMsg := populateFetchBody(vm, v, m.cfg.MaxRequestBodyBytes, call, req); errMsg != "" {
		return rejectTypeErr(errMsg)
	}

	switch req.redirectMode {
	case "follow", "manual", "error":
	default:
		return rejectTypeErr("fetch: invalid redirect mode: " + req.redirectMode)
	}

	sigObj := extractSignalObject(vm, req.signal)
	if sigObj != nil {
		if aborted := sigObj.Get("aborted"); aborted != nil && aborted.ToBoolean() {
			if err := reject(signalAbortReason(vm, sigObj)); err != nil {
				panic(err)
			}
			return vm.ToValue(promise)
		}
	}

	if !v.InRun() {
		return rejectTypeErr("fetch: no active request context")
	}

	scope := scopeFromContext(v.Context())
	base := scope.Location
	if base == nil {
		base = defaultLocationURL
	}
	canonicalBase := *base
	if err := normalizeAuthority(&canonicalBase); err != nil {
		return rejectTypeErr("fetch: invalid request origin: " + err.Error())
	}
	ref, err := url.Parse(req.rawURL)
	if err != nil {
		return rejectTypeErr("fetch: invalid URL: " + req.rawURL)
	}
	resolved := canonicalBase.ResolveReference(ref)
	if err := normalizeFetchURL(resolved); err != nil {
		return rejectTypeErr("fetch: unsupported or invalid URL: " + err.Error())
	}

	if errMsg := m.dispatchFetchSubrequest(v, state, scope, req, sigObj, &canonicalBase, resolved, resolve, reject); errMsg != "" {
		return rejectTypeErr(errMsg)
	}

	return vm.ToValue(promise)
}

type parsedFetchRequest struct {
	rawURL       string
	method       string
	headers      http.Header
	signal       goja.Value
	reqObj       *goja.Object
	bodyBytes    []byte
	hasBody      bool
	redirectMode string
}

func parseFetchInput(vm *goja.Runtime, call goja.FunctionCall) *parsedFetchRequest {
	req := &parsedFetchRequest{
		method:       http.MethodGet,
		headers:      make(http.Header),
		redirectMode: "follow",
	}

	arg0 := call.Argument(0)
	if obj, ok := arg0.(*goja.Object); ok && arg0.ExportType() != nil {
		if urlProp := obj.Get("url"); urlProp != nil && !goja.IsUndefined(urlProp) {
			req.reqObj = obj
			req.rawURL = urlProp.String()
			if m := obj.Get("method"); m != nil && !goja.IsUndefined(m) {
				req.method = strings.ToUpper(m.String())
			}
			ExtractHeadersInto(vm, obj.Get("headers"), req.headers)
			req.signal = obj.Get("signal")
			if red := obj.Get("redirect"); red != nil && !goja.IsUndefined(red) && !goja.IsNull(red) {
				req.redirectMode = red.String()
			}
		} else if hrefProp := obj.Get("href"); hrefProp != nil && !goja.IsUndefined(hrefProp) {
			req.rawURL = hrefProp.String()
		} else {
			req.rawURL = arg0.String()
		}
	} else {
		req.rawURL = arg0.String()
	}

	if len(call.Arguments) > 1 && !goja.IsUndefined(call.Argument(1)) && !goja.IsNull(call.Argument(1)) {
		initObj := call.Argument(1).ToObject(vm)
		if sig := initObj.Get("signal"); sig != nil && !goja.IsUndefined(sig) {
			req.signal = sig
		}
		if m := initObj.Get("method"); m != nil && !goja.IsUndefined(m) {
			req.method = strings.ToUpper(m.String())
		}
		if h := initObj.Get("headers"); h != nil && !goja.IsUndefined(h) && !goja.IsNull(h) {
			clear(req.headers)
			ExtractHeadersInto(vm, h, req.headers)
		}
		if red := initObj.Get("redirect"); red != nil && !goja.IsUndefined(red) && !goja.IsNull(red) {
			req.redirectMode = red.String()
		}
	}

	return req
}

func populateFetchBody(vm *goja.Runtime, v *runtime.VM, maxBodyBytes int64, call goja.FunctionCall, req *parsedFetchRequest) string {
	initHasBody := false
	if len(call.Arguments) > 1 && !goja.IsUndefined(call.Argument(1)) && !goja.IsNull(call.Argument(1)) {
		initObj := call.Argument(1).ToObject(vm)
		if b := initObj.Get("body"); b != nil && !goja.IsUndefined(b) && !goja.IsNull(b) {
			initHasBody = true
			var err error
			req.bodyBytes, req.hasBody, err = serializeBody(vm, v, maxBodyBytes, b, req.headers, false)
			if err != nil {
				return "fetch: invalid request body: " + err.Error()
			}
		}
	}
	if !initHasBody && req.reqObj != nil {
		var err error
		req.bodyBytes, req.hasBody, err = extractRequestBody(vm, v, maxBodyBytes, req.reqObj, req.headers)
		if err != nil {
			return "fetch: invalid request body: " + err.Error()
		}
	}
	return ""
}

func extractSignalObject(vm *goja.Runtime, signal goja.Value) *goja.Object {
	if signal == nil || goja.IsUndefined(signal) || goja.IsNull(signal) {
		return nil
	}
	return signal.ToObject(vm)
}

func signalAbortReason(vm *goja.Runtime, sigObj *goja.Object) goja.Value {
	reason := sigObj.Get("reason")
	if reason == nil || goja.IsUndefined(reason) {
		return vm.NewGoError(contextAbortedErr{})
	}
	return reason
}

func (m *Module) dispatchFetchSubrequest(
	v *runtime.VM,
	state *vmState,
	scope RequestScope,
	req *parsedFetchRequest,
	sigObj *goja.Object,
	base, resolved *url.URL,
	resolve, reject func(any) error,
) string {
	vm := v.Goja()
	var addListener goja.Callable
	if sigObj != nil {
		var ok bool
		addListener, ok = goja.AssertFunction(sigObj.Get("addEventListener"))
		if !ok {
			return "fetch: signal must be an AbortSignal"
		}
	}

	handler := m.cfg.Handler
	if scope.Handler != nil {
		handler = scope.Handler
	}

	params := subrequestParams{
		handler:              handler,
		allowFetch:           m.cfg.AllowFetch,
		allowJSCredentials:   m.cfg.AllowJSCredentials,
		transport:            m.cfg.Transport,
		disableOutboundFetch: m.cfg.DisableOutboundFetch,
		allowOutboundFetch:   m.cfg.AllowOutboundFetch,
		maxRespBytes:         m.cfg.MaxFetchResponseBytes,
		fetchHeaders:         req.headers.Clone(),
		baseURL:              *base,
		resolvedURL:          *resolved,
		method:               req.method,
		bodyBytes:            bytes.Clone(req.bodyBytes),
		hasBody:              req.hasBody,
		redirectMode:         req.redirectMode,
	}
	if scope.SubrequestHeaders != nil {
		params.reqHeaders = scope.SubrequestHeaders.Clone()
	}

	// Abort listeners and promise settlement only touch Goja on the VM goroutine.
	settled := false
	detach := func() {}
	cancel, err := v.TryDispatchAsync(func(subCtx context.Context) func() {
		res := executeSubrequest(subCtx, params)
		return func() {
			if settled {
				return
			}
			settled = true
			detach()
			settleFetchPromise(vm, sigObj, res, resolve, reject)
		}
	})
	if err != nil {
		return "fetch: " + err.Error()
	}

	if sigObj != nil {
		// A custom signal may retain its listener across pooled runs.
		runDone := v.SubContext().Done()
		detached := false
		listener := vm.ToValue(func(goja.FunctionCall) goja.Value {
			if settled {
				return goja.Undefined()
			}
			select {
			case <-runDone:
				return goja.Undefined()
			default:
			}
			settled = true
			cancel()
			detach()
			if err := reject(signalAbortReason(vm, sigObj)); err != nil {
				panic(err)
			}
			return goja.Undefined()
		})
		detach = func() {
			if detached {
				return
			}
			detached = true
			if remove, ok := goja.AssertFunction(sigObj.Get("removeEventListener")); ok {
				_, _ = remove(sigObj, vm.ToValue("abort"), listener)
			}
		}
		state.cleanups = append(state.cleanups, detach)
		if _, err := addListener(sigObj, vm.ToValue("abort"), listener); err != nil {
			settled = true
			cancel()
			detach()
			panic(err)
		}
	}

	return ""
}

func settleFetchPromise(vm *goja.Runtime, sigObj *goja.Object, res subrequestResult, resolve, reject func(any) error) {
	if sigObj != nil {
		if aborted := sigObj.Get("aborted"); aborted != nil && aborted.ToBoolean() {
			if err := reject(signalAbortReason(vm, sigObj)); err != nil {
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
