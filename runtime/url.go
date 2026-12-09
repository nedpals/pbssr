package runtime

import (
	"fmt"
	"net/url"
	"sort"
	"strings"

	"github.com/dop251/goja"
)

type searchParam struct {
	key   string
	value string
}

type urlSearchParamsImpl struct {
	vm       *goja.Runtime
	params   []searchParam
	onChange func(rawQuery string)
}

func parseSearchParams(raw string) []searchParam {
	raw = strings.TrimPrefix(raw, "?")
	if raw == "" {
		return nil
	}
	parts := strings.Split(raw, "&")
	out := make([]searchParam, 0, len(parts))
	for _, part := range parts {
		if part == "" {
			continue
		}
		k, v, hasEq := strings.Cut(part, "=")
		dk, err := url.QueryUnescape(k)
		if err != nil {
			dk = k
		}
		var dv string
		if hasEq {
			dv, err = url.QueryUnescape(v)
			if err != nil {
				dv = v
			}
		}
		out = append(out, searchParam{key: dk, value: dv})
	}
	return out
}

func encodeSearchParams(params []searchParam) string {
	if len(params) == 0 {
		return ""
	}
	var b strings.Builder
	for i, p := range params {
		if i > 0 {
			b.WriteByte('&')
		}
		b.WriteString(url.QueryEscape(p.key))
		b.WriteByte('=')
		b.WriteString(url.QueryEscape(p.value))
	}
	return b.String()
}

func newURLSearchParamsObject(vm *goja.Runtime, proto *goja.Object, params []searchParam, onChange func(string)) *goja.Object {
	obj := vm.NewObject()
	if proto != nil {
		_ = obj.SetPrototype(proto)
	}
	impl := &urlSearchParamsImpl{
		vm:       vm,
		params:   params,
		onChange: onChange,
	}
	return impl.attachTo(obj)
}

func (p *urlSearchParamsImpl) notify() {
	if p.onChange != nil {
		p.onChange(encodeSearchParams(p.params))
	}
}

func (p *urlSearchParamsImpl) attachTo(obj *goja.Object) *goja.Object {
	_ = obj.Set("_pbssrParams", p)

	_ = obj.DefineAccessorProperty("size", p.vm.ToValue(func(goja.FunctionCall) goja.Value {
		return p.vm.ToValue(len(p.params))
	}), nil, goja.FLAG_FALSE, goja.FLAG_TRUE)

	_ = obj.Set("append", func(call goja.FunctionCall) goja.Value {
		k := call.Argument(0).String()
		v := call.Argument(1).String()
		p.params = append(p.params, searchParam{key: k, value: v})
		p.notify()
		return goja.Undefined()
	})
	_ = obj.Set("set", func(call goja.FunctionCall) goja.Value {
		k := call.Argument(0).String()
		v := call.Argument(1).String()
		replaced := false
		filtered := p.params[:0]
		for _, item := range p.params {
			if item.key == k {
				if !replaced {
					filtered = append(filtered, searchParam{key: k, value: v})
					replaced = true
				}
				continue
			}
			filtered = append(filtered, item)
		}
		if !replaced {
			filtered = append(filtered, searchParam{key: k, value: v})
		}
		p.params = filtered
		p.notify()
		return goja.Undefined()
	})
	_ = obj.Set("delete", func(call goja.FunctionCall) goja.Value {
		k := call.Argument(0).String()
		hasVal := len(call.Arguments) > 1 && !goja.IsUndefined(call.Argument(1))
		val := call.Argument(1).String()
		filtered := p.params[:0]
		for _, item := range p.params {
			if item.key == k && (!hasVal || item.value == val) {
				continue
			}
			filtered = append(filtered, item)
		}
		p.params = filtered
		p.notify()
		return goja.Undefined()
	})
	_ = obj.Set("get", func(call goja.FunctionCall) goja.Value {
		k := call.Argument(0).String()
		for _, item := range p.params {
			if item.key == k {
				return p.vm.ToValue(item.value)
			}
		}
		return goja.Null()
	})
	_ = obj.Set("getAll", func(call goja.FunctionCall) goja.Value {
		k := call.Argument(0).String()
		out := make([]string, 0)
		for _, item := range p.params {
			if item.key == k {
				out = append(out, item.value)
			}
		}
		return p.vm.ToValue(out)
	})
	_ = obj.Set("has", func(call goja.FunctionCall) goja.Value {
		k := call.Argument(0).String()
		hasVal := len(call.Arguments) > 1 && !goja.IsUndefined(call.Argument(1))
		val := call.Argument(1).String()
		for _, item := range p.params {
			if item.key == k && (!hasVal || item.value == val) {
				return p.vm.ToValue(true)
			}
		}
		return p.vm.ToValue(false)
	})
	_ = obj.Set("sort", func(goja.FunctionCall) goja.Value {
		sort.SliceStable(p.params, func(i, j int) bool {
			return p.params[i].key < p.params[j].key
		})
		p.notify()
		return goja.Undefined()
	})
	_ = obj.Set("toString", func(goja.FunctionCall) goja.Value {
		return p.vm.ToValue(encodeSearchParams(p.params))
	})
	_ = obj.Set("forEach", func(call goja.FunctionCall) goja.Value {
		cb, ok := goja.AssertFunction(call.Argument(0))
		if !ok {
			panic(p.vm.NewTypeError("URLSearchParams.forEach callback must be a function"))
		}
		thisArg := call.Argument(1)
		if goja.IsUndefined(thisArg) {
			thisArg = goja.Undefined()
		}
		snapshot := append([]searchParam(nil), p.params...)
		for _, item := range snapshot {
			if _, err := cb(thisArg, p.vm.ToValue(item.value), p.vm.ToValue(item.key), obj); err != nil {
				panic(err)
			}
		}
		return goja.Undefined()
	})

	makeIter := func(kind string) func(goja.FunctionCall) goja.Value {
		return func(goja.FunctionCall) goja.Value {
			idx := 0
			iter := p.vm.NewObject()
			_ = iter.Set("next", func(goja.FunctionCall) goja.Value {
				res := p.vm.NewObject()
				if idx >= len(p.params) {
					_ = res.Set("done", true)
					_ = res.Set("value", goja.Undefined())
					return res
				}
				item := p.params[idx]
				idx++
				_ = res.Set("done", false)
				switch kind {
				case "keys":
					_ = res.Set("value", item.key)
				case "values":
					_ = res.Set("value", item.value)
				default:
					_ = res.Set("value", []string{item.key, item.value})
				}
				return res
			})
			_ = iter.SetSymbol(goja.SymIterator, func(goja.FunctionCall) goja.Value {
				return iter
			})
			return iter
		}
	}

	entriesFn := makeIter("entries")
	_ = obj.Set("entries", entriesFn)
	_ = obj.Set("keys", makeIter("keys"))
	_ = obj.Set("values", makeIter("values"))
	_ = obj.SetSymbol(goja.SymIterator, entriesFn)

	return obj
}

func installURLAPIs(vm *goja.Runtime) {
	searchParamsCtor := vm.ToValue(func(call goja.ConstructorCall) *goja.Object {
		var params []searchParam
		arg := call.Argument(0)
		if !goja.IsUndefined(arg) && !goja.IsNull(arg) {
			if argObj, ok := arg.(*goja.Object); ok {
				if existing := argObj.Get("_pbssrParams"); existing != nil && !goja.IsUndefined(existing) {
					if impl, ok := existing.Export().(*urlSearchParamsImpl); ok {
						params = append([]searchParam(nil), impl.params...)
					}
				} else if symIter := argObj.GetSymbol(goja.SymIterator); symIter != nil && !goja.IsUndefined(symIter) {
					if iterFn, ok := goja.AssertFunction(symIter); ok {
						iterVal, err := iterFn(argObj)
						if err == nil {
							if iterObj, ok := iterVal.(*goja.Object); ok {
								nextFn, _ := goja.AssertFunction(iterObj.Get("next"))
								for nextFn != nil {
									stepVal, err := nextFn(iterObj)
									if err != nil {
										break
									}
									stepObj := stepVal.ToObject(vm)
									if stepObj.Get("done").ToBoolean() {
										break
									}
									pairObj := stepObj.Get("value").ToObject(vm)
									params = append(params, searchParam{
										key:   pairObj.Get("0").String(),
										value: pairObj.Get("1").String(),
									})
								}
							}
						}
					}
				} else {
					for _, k := range argObj.Keys() {
						params = append(params, searchParam{
							key:   k,
							value: argObj.Get(k).String(),
						})
					}
				}
			} else {
				params = parseSearchParams(arg.String())
			}
		}
		impl := &urlSearchParamsImpl{
			vm:     vm,
			params: params,
		}
		impl.attachTo(call.This)
		return nil
	})
	_ = vm.Set("URLSearchParams", searchParamsCtor)
	searchParamsProto := searchParamsCtor.ToObject(vm).Get("prototype").ToObject(vm)

	normalizeURL := func(u *url.URL) *url.URL {
		if (u.Scheme == "http" || u.Scheme == "https") && u.Path == "" {
			u.Path = "/"
		}
		return u
	}

	parseURL := func(raw string, baseVal goja.Value) (*url.URL, error) {
		if !goja.IsUndefined(baseVal) && !goja.IsNull(baseVal) {
			base, err := url.Parse(baseVal.String())
			if err != nil || base.Scheme == "" {
				return nil, fmt.Errorf("invalid base URL: %s", baseVal.String())
			}
			ref, err := url.Parse(raw)
			if err != nil {
				return nil, err
			}
			resolved := base.ResolveReference(ref)
			if resolved.Scheme == "" {
				return nil, fmt.Errorf("invalid URL: %s", raw)
			}
			if (resolved.Scheme == "http" || resolved.Scheme == "https") && resolved.Host == "" {
				return nil, fmt.Errorf("invalid URL: %s", raw)
			}
			return normalizeURL(resolved), nil
		}
		u, err := url.Parse(raw)
		if err != nil || u.Scheme == "" {
			return nil, fmt.Errorf("invalid URL: %s", raw)
		}
		if (u.Scheme == "http" || u.Scheme == "https") && u.Host == "" {
			return nil, fmt.Errorf("invalid URL: %s", raw)
		}
		return normalizeURL(u), nil
	}

	buildURLObj := func(u *url.URL, obj *goja.Object) *goja.Object {
		var spImpl *urlSearchParamsImpl
		spObj := newURLSearchParamsObject(vm, searchParamsProto, parseSearchParams(u.RawQuery), func(rawQuery string) {
			u.RawQuery = rawQuery
		})
		if v := spObj.Get("_pbssrParams"); v != nil {
			spImpl, _ = v.Export().(*urlSearchParamsImpl)
		}

		syncSP := func() {
			if spImpl != nil {
				spImpl.params = parseSearchParams(u.RawQuery)
			}
		}

		defProp := func(name string, get func() string, set func(string)) {
			getter := vm.ToValue(func(goja.FunctionCall) goja.Value {
				return vm.ToValue(get())
			})
			var setter goja.Value
			if set != nil {
				setter = vm.ToValue(func(call goja.FunctionCall) goja.Value {
					set(call.Argument(0).String())
					return goja.Undefined()
				})
			}
			_ = obj.DefineAccessorProperty(name, getter, setter, goja.FLAG_FALSE, goja.FLAG_TRUE)
		}

		defProp("href", func() string {
			return u.String()
		}, func(v string) {
			if parsed, err := url.Parse(v); err == nil && parsed.Scheme != "" {
				*u = *normalizeURL(parsed)
				syncSP()
			}
		})
		defProp("origin", func() string {
			if u.Scheme == "" || u.Host == "" {
				return "null"
			}
			return u.Scheme + "://" + u.Host
		}, nil)
		defProp("protocol", func() string {
			if u.Scheme == "" {
				return ""
			}
			return u.Scheme + ":"
		}, func(v string) {
			u.Scheme = strings.TrimSuffix(v, ":")
		})
		defProp("username", func() string {
			if u.User == nil {
				return ""
			}
			return u.User.Username()
		}, func(v string) {
			if u.User != nil {
				if p, ok := u.User.Password(); ok {
					u.User = url.UserPassword(v, p)
					return
				}
			}
			u.User = url.User(v)
		})
		defProp("password", func() string {
			if u.User == nil {
				return ""
			}
			p, _ := u.User.Password()
			return p
		}, func(v string) {
			user := ""
			if u.User != nil {
				user = u.User.Username()
			}
			u.User = url.UserPassword(user, v)
		})
		defProp("host", func() string { return u.Host }, func(v string) { u.Host = v })
		defProp("hostname", func() string { return u.Hostname() }, func(v string) {
			if port := u.Port(); port != "" {
				u.Host = v + ":" + port
			} else {
				u.Host = v
			}
		})
		defProp("port", func() string { return u.Port() }, func(v string) {
			host := u.Hostname()
			v = strings.TrimPrefix(v, ":")
			if v == "" {
				u.Host = host
			} else {
				u.Host = host + ":" + v
			}
		})
		defProp("pathname", func() string {
			if u.Path == "" && u.Host != "" {
				return "/"
			}
			return u.EscapedPath()
		}, func(v string) {
			if !strings.HasPrefix(v, "/") {
				v = "/" + v
			}
			u.Path, u.RawPath = v, ""
			if decoded, err := url.PathUnescape(v); err == nil {
				u.Path, u.RawPath = decoded, v
			}
		})
		defProp("search", func() string {
			if u.RawQuery == "" {
				return ""
			}
			return "?" + u.RawQuery
		}, func(v string) {
			u.RawQuery = strings.TrimPrefix(v, "?")
			syncSP()
		})
		defProp("hash", func() string {
			if u.Fragment == "" {
				return ""
			}
			return "#" + u.Fragment
		}, func(v string) {
			u.Fragment = strings.TrimPrefix(v, "#")
		})
		_ = obj.Set("searchParams", spObj)
		_ = obj.Set("toString", func(goja.FunctionCall) goja.Value {
			return vm.ToValue(u.String())
		})
		_ = obj.Set("toJSON", func(goja.FunctionCall) goja.Value {
			return vm.ToValue(u.String())
		})
		return obj
	}

	urlCtor := vm.ToValue(func(call goja.ConstructorCall) *goja.Object {
		raw := call.Argument(0).String()
		u, err := parseURL(raw, call.Argument(1))
		if err != nil {
			panic(vm.NewTypeError("Invalid URL: %s", raw))
		}
		buildURLObj(u, call.This)
		return nil
	})
	urlObj := urlCtor.ToObject(vm)
	urlProto := urlObj.Get("prototype").ToObject(vm)
	_ = urlObj.Set("canParse", func(call goja.FunctionCall) goja.Value {
		_, err := parseURL(call.Argument(0).String(), call.Argument(1))
		return vm.ToValue(err == nil)
	})
	_ = urlObj.Set("parse", func(call goja.FunctionCall) goja.Value {
		u, err := parseURL(call.Argument(0).String(), call.Argument(1))
		if err != nil {
			return goja.Null()
		}
		obj := vm.NewObject()
		_ = obj.SetPrototype(urlProto)
		return buildURLObj(u, obj)
	})
	_ = vm.Set("URL", urlCtor)
}
