package pocketbase

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/dop251/goja"
	"github.com/nedpals/playground/pbssr"
	"github.com/pocketbase/pocketbase/core"
)

const defaultSSRGlobalName = "$ssr"

// RegisterJSVM binds the SSR helper object (default "$ssr") onto a PocketBase
// Goja JSVM runtime (e.g. inside jsvm.Config.OnInit).
func RegisterJSVM(vm *goja.Runtime, renderer *pbssr.Renderer, name ...string) error {
	if vm == nil {
		return errors.New("pbssr/pocketbase: nil goja runtime")
	}
	if renderer == nil {
		return errors.New("pbssr/pocketbase: nil renderer")
	}

	globalName := defaultSSRGlobalName
	if len(name) > 0 && name[0] != "" {
		globalName = name[0]
	}

	obj := vm.NewObject()

	if err := obj.Set("fetch", func(call goja.FunctionCall) goja.Value {
		re, ok := extractRequestEvent(call.Argument(0))
		if !ok {
			panic(vm.NewTypeError("fetch: first argument must be a PocketBase RequestEvent"))
		}

		var fetchOpts pbssr.FetchOptions
		var stream bool
		if len(call.Arguments) > 1 && !isNullish(call.Argument(1)) {
			optsObj := call.Argument(1).ToObject(vm)
			if v := optsObj.Get("origin"); !isNullish(v) {
				fetchOpts.Origin = v.String()
			}
			if v := optsObj.Get("context"); !isNullish(v) {
				fetchOpts.Context = v.Export()
			}
			if v := optsObj.Get("requestHeaders"); !isNullish(v) {
				fetchOpts.RequestHeaders = extractHeaderMap(vm, v)
			}
			if v := optsObj.Get("subrequestHeaders"); !isNullish(v) {
				fetchOpts.SubrequestHeaders = extractHeaderMap(vm, v)
			}
			if v := optsObj.Get("freshVM"); !isNullish(v) {
				fetchOpts.FreshVM = v.ToBoolean()
			}
			if v := optsObj.Get("stream"); !isNullish(v) {
				stream = v.ToBoolean()
			}
		}

		if stream {
			if err := renderer.ServeFetch(re.Response, re.Request, fetchOpts); err != nil {
				panic(vm.NewGoError(err))
			}
			return goja.Undefined()
		}

		res, err := renderer.Fetch(re.Request, fetchOpts)
		if err != nil {
			panic(vm.NewGoError(err))
		}
		defer res.Body.Close()

		if err := writeSSRResponse(re, res); err != nil {
			panic(vm.NewGoError(err))
		}
		return goja.Undefined()
	}); err != nil {
		return fmt.Errorf("pbssr/pocketbase: bind %s.fetch: %w", globalName, err)
	}

	if err := obj.Set("render", func(call goja.FunctionCall) goja.Value {
		req := pbssr.RenderRequest{URL: "/"}
		if len(call.Arguments) > 0 && !isNullish(call.Argument(0)) {
			optsObj := call.Argument(0).ToObject(vm)
			if v := optsObj.Get("url"); !isNullish(v) {
				req.URL = v.String()
			}
			if v := optsObj.Get("canonicalOrigin"); !isNullish(v) {
				req.CanonicalOrigin = v.String()
			}
			if v := optsObj.Get("auth"); !isNullish(v) {
				req.Auth = v.Export()
			}
			if v := optsObj.Get("now"); !isNullish(v) {
				req.Now = v.ToInteger()
			}
			if v := optsObj.Get("headers"); !isNullish(v) {
				req.Headers = extractHeaderMap(vm, v)
			}
			if v := optsObj.Get("freshVM"); !isNullish(v) {
				req.FreshVM = v.ToBoolean()
			}
		}

		res, err := renderer.Render(req)
		if err != nil {
			panic(vm.NewGoError(err))
		}

		var dehydrated any
		if len(res.DehydratedState) > 0 {
			if err := json.Unmarshal(res.DehydratedState, &dehydrated); err != nil {
				panic(vm.NewGoError(fmt.Errorf("pbssr/pocketbase: decode dehydratedState: %w", err)))
			}
		}

		return vm.ToValue(map[string]any{
			"status":             res.Status,
			"headHtml":           res.HeadHTML,
			"html":               res.HTML,
			"dehydratedState":    dehydrated,
			"safeDehydratedJson": res.SafeDehydratedJSON(),
		})
	}); err != nil {
		return fmt.Errorf("pbssr/pocketbase: bind %s.render: %w", globalName, err)
	}

	if err := obj.Set("isSubrequest", func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) == 0 || isNullish(call.Argument(0)) {
			return vm.ToValue(false)
		}
		arg := call.Argument(0)
		if re, ok := extractRequestEvent(arg); ok {
			return vm.ToValue(pbssr.IsSubrequest(re.Request))
		}
		if req, ok := arg.Export().(*http.Request); ok {
			return vm.ToValue(pbssr.IsSubrequest(req))
		}
		return vm.ToValue(false)
	}); err != nil {
		return fmt.Errorf("pbssr/pocketbase: bind %s.isSubrequest: %w", globalName, err)
	}

	if err := obj.Set("stats", func() map[string]any {
		st := renderer.Stats()
		return map[string]any{
			"activeRenders": st.ActiveRenders,
			"idleVMs":       st.IdleVMs,
			"totalRenders":  st.TotalRenders,
			"vmCreations":   st.VMCreations,
			"vmRecycles":    st.VMRecycles,
			"vmEvictions":   st.VMEvictions,
			"bundleReloads": st.BundleReloads,
		}
	}); err != nil {
		return fmt.Errorf("pbssr/pocketbase: bind %s.stats: %w", globalName, err)
	}

	if err := vm.Set(globalName, obj); err != nil {
		return fmt.Errorf("pbssr/pocketbase: set %s: %w", globalName, err)
	}
	return nil
}

func isNullish(v goja.Value) bool {
	return v == nil || goja.IsUndefined(v) || goja.IsNull(v)
}

func extractRequestEvent(v goja.Value) (*core.RequestEvent, bool) {
	if isNullish(v) {
		return nil, false
	}
	re, ok := v.Export().(*core.RequestEvent)
	return re, ok && re != nil
}

func extractHeaderMap(vm *goja.Runtime, v goja.Value) http.Header {
	if isNullish(v) {
		return nil
	}
	if h, ok := v.Export().(http.Header); ok {
		return h.Clone()
	}
	obj := v.ToObject(vm)
	keys := obj.Keys()
	if len(keys) == 0 {
		return nil
	}
	out := make(http.Header, len(keys))
	for _, k := range keys {
		val := obj.Get(k)
		if isNullish(val) {
			continue
		}
		switch raw := val.Export().(type) {
		case []string:
			for _, s := range raw {
				out.Add(k, s)
			}
		case []any:
			for _, item := range raw {
				if item != nil {
					out.Add(k, fmt.Sprint(item))
				}
			}
		default:
			out.Set(k, val.String())
		}
	}
	return out
}
