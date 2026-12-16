package fetch

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/dop251/goja"
	"github.com/nedpals/playground/pbssr/runtime"
)

// The wrapper owns a slot while collecting the body. After DispatchAsync
// accepts the work, only the worker can release it, even on abort or panic.
type operation struct {
	body       requestBuffer
	streaming  bool
	dispatched bool
}

func (m *Module) newOperation(v *runtime.VM, state *vmState) goja.Value {
	vm := v.Goja()
	op := &operation{body: requestBuffer{limit: m.cfg.MaxRequestBodyBytes, budget: state.budget}}
	ctx := v.SubContext()
	var cancelUpload goja.Callable
	obj := vm.NewObject()
	_ = obj.Set("startUpload", func(fn goja.Callable) {
		op.streaming = true
		cancelUpload = fn
		state.cleanups = append(state.cleanups, func() {
			if cancelUpload != nil {
				_, _ = cancelUpload(goja.Undefined())
			}
		})
	})
	_ = obj.Set("release", func() {
		cancelUpload = nil
		if !op.dispatched {
			op.body.budget.release()
		}
	})
	_ = obj.Set("write", func(call goja.FunctionCall) goja.Value {
		if ctx.Err() != nil {
			panic(vm.NewTypeError("fetch: expired request"))
		}
		chunk := call.Argument(0)
		raw, err := runtime.ExtractBytes(vm, chunk)
		if err == nil {
			err = op.body.writeBytes(raw)
		} else {
			err = op.body.writeString(chunk.String())
		}
		if err != nil {
			m.emitBodyError(v.Context(), "", err)
			panic(vm.NewTypeError("fetch: invalid request body: %s", err))
		}
		return goja.Undefined()
	})
	_ = obj.Set("dispatch", func(call goja.FunctionCall) goja.Value {
		if ctx.Err() != nil {
			panic(vm.NewTypeError("fetch: expired request"))
		}
		return m.handleFetchCall(v, state, op, call)
	})
	return obj
}

func (m *Module) handleFetchCall(v *runtime.VM, state *vmState, op *operation, call goja.FunctionCall) goja.Value {
	vm := v.Goja()
	promise, resolve, reject := vm.NewPromise()

	rejectTypeErr := func(msg string) goja.Value {
		if err := reject(vm.NewTypeError(msg)); err != nil {
			panic(err)
		}
		return vm.ToValue(promise)
	}

	if len(call.Arguments) == 0 || goja.IsUndefined(call.Argument(0)) {
		runtime.EmitDecision(v.Context(), m.cfg.Observer, runtime.DecisionEvent{
			Event:   runtime.EventFetchDecision,
			Outcome: "denied",
			Reason:  "missing_url",
		})
		return rejectTypeErr("fetch: URL argument is required")
	}

	req := parseFetchInput(vm, call)

	var bodyErr error
	if op.streaming {
		req.hasBody = true // already collected by the stream reader
	} else if body := call.Argument(2); !goja.IsUndefined(body) && !goja.IsNull(body) {
		req.hasBody, bodyErr = op.body.serializeBody(vm, body, req.headers, false)
	} else if req.reqObj != nil {
		req.hasBody, bodyErr = op.body.extractRequestBody(vm, req.reqObj, req.headers)
	}
	if bodyErr != nil {
		m.emitBodyError(v.Context(), req.method, bodyErr)
		return rejectTypeErr("fetch: invalid request body: " + bodyErr.Error())
	}

	switch req.redirectMode {
	case "follow", "manual", "error":
	default:
		runtime.EmitDecision(v.Context(), m.cfg.Observer, runtime.DecisionEvent{
			Event:   runtime.EventFetchDecision,
			Outcome: "denied",
			Reason:  "invalid_redirect_mode",
			Method:  req.method,
		})
		return rejectTypeErr("fetch: invalid redirect mode: " + req.redirectMode)
	}

	sigObj := extractSignalObject(vm, req.signal)
	if sigObj != nil {
		if aborted := sigObj.Get("aborted"); aborted != nil && aborted.ToBoolean() {
			runtime.EmitDecision(v.Context(), m.cfg.Observer, runtime.DecisionEvent{
				Event:   runtime.EventFetchDecision,
				Outcome: "error",
				Reason:  "aborted",
				Method:  req.method,
			})
			if err := reject(signalAbortReason(vm, sigObj)); err != nil {
				panic(err)
			}
			return vm.ToValue(promise)
		}
	}

	scope := scopeFromContext(v.Context())
	base := scope.Location
	if base == nil {
		base = defaultLocationURL
	}
	canonicalBase := *base
	if err := normalizeAuthority(&canonicalBase); err != nil {
		runtime.EmitDecision(v.Context(), m.cfg.Observer, runtime.DecisionEvent{
			Event:   runtime.EventFetchDecision,
			Outcome: "denied",
			Reason:  "invalid_origin",
			Method:  req.method,
		})
		return rejectTypeErr("fetch: invalid request origin: " + err.Error())
	}
	ref, err := url.Parse(req.rawURL)
	if err != nil {
		runtime.EmitDecision(v.Context(), m.cfg.Observer, runtime.DecisionEvent{
			Event:   runtime.EventFetchDecision,
			Outcome: "denied",
			Reason:  "invalid_url",
			Method:  req.method,
		})
		return rejectTypeErr("fetch: invalid URL: " + req.rawURL)
	}
	resolved := canonicalBase.ResolveReference(ref)
	if err := normalizeFetchURL(resolved); err != nil {
		runtime.EmitDecision(v.Context(), m.cfg.Observer, runtime.DecisionEvent{
			Event:   runtime.EventFetchDecision,
			Outcome: "denied",
			Reason:  "invalid_url",
			Method:  req.method,
		})
		return rejectTypeErr("fetch: unsupported or invalid URL: " + err.Error())
	}

	if errMsg := m.dispatchFetchSubrequest(v, state, op, scope, req, sigObj, &canonicalBase, resolved, resolve, reject); errMsg != "" {
		return rejectTypeErr(errMsg)
	}

	return vm.ToValue(promise)
}

type parsedFetchRequest struct {
	rawURL  string
	method  string
	headers http.Header
	signal  goja.Value
	reqObj  *goja.Object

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
			extractHeadersInto(vm, obj.Get("headers"), req.headers)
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
			extractHeadersInto(vm, h, req.headers)
		}
		if red := initObj.Get("redirect"); red != nil && !goja.IsUndefined(red) && !goja.IsNull(red) {
			req.redirectMode = red.String()
		}
	}

	return req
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

func (m *Module) emitBodyError(ctx context.Context, method string, err error) {
	outcome, reason := "error", "invalid_request_body"
	switch {
	case errors.Is(err, ErrRequestBodyTooLarge):
		outcome, reason = "budget_exceeded", "request_body_too_large"
	case errors.Is(err, ErrFetchBytesExceeded):
		outcome, reason = "budget_exceeded", "max_total_fetch_bytes"
	}
	runtime.EmitDecision(ctx, m.cfg.Observer, runtime.DecisionEvent{
		Event:   runtime.EventFetchDecision,
		Outcome: outcome,
		Reason:  reason,
		Method:  method,
	})
}

func (m *Module) dispatchFetchSubrequest(
	v *runtime.VM,
	state *vmState,
	op *operation,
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
			runtime.EmitDecision(v.Context(), m.cfg.Observer, runtime.DecisionEvent{
				Event:   runtime.EventFetchDecision,
				Outcome: "denied",
				Reason:  "invalid_signal",
				Method:  req.method,
			})
			return "fetch: signal must be an AbortSignal"
		}
	}

	handler := m.cfg.Handler
	if scope.Handler != nil {
		handler = scope.Handler
	}

	params := subrequestParams{
		handler:              handler,
		budget:               op.body.budget,
		observer:             m.cfg.Observer,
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
		bodyBytes:            op.body.buf.Bytes(),
		hasBody:              req.hasBody,
		redirectMode:         req.redirectMode,
	}
	if scope.SubrequestHeaders != nil {
		params.reqHeaders = scope.SubrequestHeaders.Clone()
	}

	// Abort listeners and promise settlement only touch Goja on the VM goroutine.
	settled := false
	detach := func() {}
	cancel, err := v.DispatchAsync(func(subCtx context.Context) func() {
		defer params.budget.release()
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
		outcome, reason := "budget_exceeded", "async_budget"
		switch {
		case errors.Is(err, context.DeadlineExceeded):
			outcome, reason = "error", "timeout"
		case errors.Is(err, context.Canceled):
			outcome, reason = "error", "canceled"
		case errors.Is(err, runtime.ErrClosed):
			outcome, reason = "error", "closed"
		}
		runtime.EmitDecision(v.Context(), m.cfg.Observer, runtime.DecisionEvent{
			Event:      runtime.EventFetchDecision,
			Outcome:    outcome,
			Reason:     reason,
			TargetKind: fetchTargetKind(*resolved, *base),
			Method:     req.method,
		})
		return "fetch: " + err.Error()
	}
	op.dispatched = true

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
