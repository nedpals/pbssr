package runtime

import (
	"net/url"
	"slices"
	"strings"

	"github.com/dop251/goja"
	whatwg "github.com/nationallibraryofnorway/whatwg-url/url"
)

type urlSearchParamsImpl struct {
	vm       *goja.Runtime
	backing  *whatwg.Url
	params   *whatwg.SearchParams
	pairs    []whatwg.NameValuePair
	onChange func(rawQuery string)
}

func newURLSearchParams(vm *goja.Runtime, raw string) *urlSearchParamsImpl {
	backing, err := whatwg.Parse("about:blank")
	if err != nil {
		panic(err)
	}
	p := &urlSearchParamsImpl{vm: vm, backing: backing, params: backing.SearchParams()}
	p.reset(raw)
	return p
}

func (p *urlSearchParamsImpl) reset(raw string) {
	// Feed the form decoder directly so URL parsing cannot strip tabs or
	// newlines from a standalone URLSearchParams constructor argument.
	p.backing.RewriteQueryString(func(*whatwg.Url, string, bool) (string, bool) {
		return raw, raw != ""
	})
	p.pairs = nil
}

func (p *urlSearchParamsImpl) changed() {
	p.pairs = nil
	if p.onChange != nil {
		p.onChange(p.params.String())
	}
}

func (p *urlSearchParamsImpl) entries() []whatwg.NameValuePair {
	if p.pairs == nil {
		p.pairs = []whatwg.NameValuePair{}
		// Iterate can rewrite its backing URL. The detached backing keeps
		// reads from changing the original spelling of the caller's URL.
		p.params.Iterate(func(pair *whatwg.NameValuePair) {
			p.pairs = append(p.pairs, *pair)
		})
	}
	return p.pairs
}

func (p *urlSearchParamsImpl) attachTo(obj *goja.Object) {
	_ = obj.Set("_pbssrParams", p)

	_ = obj.DefineAccessorProperty("size", p.vm.ToValue(func(goja.FunctionCall) goja.Value {
		return p.vm.ToValue(len(p.entries()))
	}), nil, goja.FLAG_FALSE, goja.FLAG_TRUE)

	_ = obj.Set("append", func(call goja.FunctionCall) goja.Value {
		p.params.Append(call.Argument(0).String(), call.Argument(1).String())
		p.changed()
		return goja.Undefined()
	})
	_ = obj.Set("set", func(call goja.FunctionCall) goja.Value {
		p.params.Set(call.Argument(0).String(), call.Argument(1).String())
		p.changed()
		return goja.Undefined()
	})
	_ = obj.Set("delete", func(call goja.FunctionCall) goja.Value {
		name, argument := call.Argument(0).String(), call.Argument(1)
		if goja.IsUndefined(argument) {
			p.params.Delete(name)
		} else {
			value := argument.String()
			p.params.Filter(func(key, candidate string) bool {
				return key != name || candidate != value
			})
		}
		p.changed()
		return goja.Undefined()
	})
	_ = obj.Set("get", func(call goja.FunctionCall) goja.Value {
		name := call.Argument(0).String()
		if !p.params.Has(name) {
			return goja.Null()
		}
		return p.vm.ToValue(p.params.Get(name))
	})
	_ = obj.Set("getAll", func(call goja.FunctionCall) goja.Value {
		values := p.params.GetAll(call.Argument(0).String())
		if len(values) == 0 {
			return p.vm.NewArray()
		}
		return p.vm.ToValue(values)
	})
	_ = obj.Set("has", func(call goja.FunctionCall) goja.Value {
		name, argument := call.Argument(0).String(), call.Argument(1)
		if goja.IsUndefined(argument) {
			return p.vm.ToValue(p.params.Has(name))
		}
		return p.vm.ToValue(slices.Contains(p.params.GetAll(name), argument.String()))
	})
	_ = obj.Set("sort", func(goja.FunctionCall) goja.Value {
		p.params.Sort()
		p.changed()
		return goja.Undefined()
	})
	_ = obj.Set("toString", func(goja.FunctionCall) goja.Value {
		return p.vm.ToValue(p.params.String())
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
		for i := 0; i < len(p.entries()); i++ {
			item := p.entries()[i]
			if _, err := cb(thisArg, p.vm.ToValue(item.Value), p.vm.ToValue(item.Name), obj); err != nil {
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
				pairs := p.entries()
				if idx >= len(pairs) {
					_ = res.Set("done", true)
					_ = res.Set("value", goja.Undefined())
					return res
				}
				item := pairs[idx]
				idx++
				_ = res.Set("done", false)
				switch kind {
				case "keys":
					_ = res.Set("value", item.Name)
				case "values":
					_ = res.Set("value", item.Value)
				default:
					_ = res.Set("value", []string{item.Name, item.Value})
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
}

func installURLAPIs(vm *goja.Runtime) {
	searchParamsCtor := vm.ToValue(func(call goja.ConstructorCall) *goja.Object {
		arg := call.Argument(0)
		impl := newURLSearchParams(vm, "")
		switch obj := arg.(type) {
		case *goja.Object:
			// Initialize the backing query once. Each upstream Append would
			// serialize the entire list, making construction quadratic.
			var query whatwg.Query
			add := func(name, value string) {
				query = append(query, whatwg.QueryParameter{
					Name:      url.QueryEscape(name),
					Value:     url.QueryEscape(value),
					HasEquals: true,
				})
			}
			if symbol := obj.GetSymbol(goja.SymIterator); symbol != nil && !goja.IsUndefined(symbol) && !goja.IsNull(symbol) {
				vm.ForOf(obj, func(item goja.Value) bool {
					pair, ok := item.(*goja.Object)
					if !ok {
						panic(vm.NewTypeError("URLSearchParams: expected an iterable pair"))
					}
					var values [2]string
					count := 0
					vm.ForOf(pair, func(value goja.Value) bool {
						count++
						if count > len(values) {
							return false
						}
						values[count-1] = value.String()
						return true
					})
					if count != len(values) {
						panic(vm.NewTypeError("URLSearchParams: expected exactly two values per pair"))
					}
					add(values[0], values[1])
					return true
				})
			} else {
				for _, key := range obj.Keys() {
					add(key, obj.Get(key).String())
				}
			}
			impl.reset(query.String())
		default:
			if !goja.IsUndefined(arg) && !goja.IsNull(arg) {
				impl.reset(strings.TrimPrefix(arg.String(), "?"))
			}
		}
		impl.attachTo(call.This)
		return nil
	})
	_ = vm.Set("URLSearchParams", searchParamsCtor)
	searchParamsProto := searchParamsCtor.ToObject(vm).Get("prototype").ToObject(vm)

	parseURL := func(raw string, baseVal goja.Value) (*whatwg.Url, error) {
		if goja.IsUndefined(baseVal) {
			return whatwg.Parse(raw)
		}
		return whatwg.ParseRef(baseVal.String(), raw)
	}

	buildURLObj := func(u *whatwg.Url, obj *goja.Object) *goja.Object {
		spObj := vm.NewObject()
		_ = spObj.SetPrototype(searchParamsProto)
		spImpl := newURLSearchParams(vm, u.Query())
		spImpl.onChange = func(rawQuery string) { u.SetSearch(rawQuery) }
		spImpl.attachTo(spObj)
		syncSearchParams := func() { spImpl.reset(u.Query()) }

		defProp := func(name string, get func(*whatwg.Url) string, set func(*whatwg.Url, string)) {
			getter := vm.ToValue(func(goja.FunctionCall) goja.Value {
				return vm.ToValue(get(u))
			})
			var setter goja.Value
			if set != nil {
				setter = vm.ToValue(func(call goja.FunctionCall) goja.Value {
					set(u, call.Argument(0).String())
					return goja.Undefined()
				})
			}
			_ = obj.DefineAccessorProperty(name, getter, setter, goja.FLAG_FALSE, goja.FLAG_TRUE)
		}

		defProp("href", (*whatwg.Url).String, func(_ *whatwg.Url, value string) {
			parsed, err := whatwg.Parse(value)
			if err != nil {
				panic(vm.NewTypeError("Invalid URL: %s", value))
			}
			u = parsed
			syncSearchParams()
		})
		defProp("origin", urlOrigin, nil)
		defProp("protocol", (*whatwg.Url).Protocol, (*whatwg.Url).SetProtocol)
		defProp("username", (*whatwg.Url).Username, (*whatwg.Url).SetUsername)
		defProp("password", (*whatwg.Url).Password, (*whatwg.Url).SetPassword)
		defProp("host", (*whatwg.Url).Host, (*whatwg.Url).SetHost)
		defProp("hostname", (*whatwg.Url).Hostname, (*whatwg.Url).SetHostname)
		defProp("port", (*whatwg.Url).Port, (*whatwg.Url).SetPort)
		defProp("pathname", (*whatwg.Url).Pathname, (*whatwg.Url).SetPathname)
		defProp("search", (*whatwg.Url).Search, func(u *whatwg.Url, value string) {
			u.SetSearch(value)
			syncSearchParams()
		})
		defProp("hash", (*whatwg.Url).Hash, (*whatwg.Url).SetHash)
		_ = obj.DefineAccessorProperty("searchParams", vm.ToValue(func(goja.FunctionCall) goja.Value {
			return spObj
		}), nil, goja.FLAG_FALSE, goja.FLAG_TRUE)
		toString := func(goja.FunctionCall) goja.Value {
			return vm.ToValue(u.String())
		}
		_ = obj.Set("toString", toString)
		_ = obj.Set("toJSON", toString)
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

// urlOrigin serializes tuple origins and the HTTP(S) origins of Blob URLs.
func urlOrigin(u *whatwg.Url) string {
	switch u.Scheme() {
	case "http", "https", "ws", "wss", "ftp":
		return u.Scheme() + "://" + u.Host()
	case "blob":
		inner, err := whatwg.Parse(u.Pathname())
		if err == nil && (inner.Scheme() == "http" || inner.Scheme() == "https") {
			return urlOrigin(inner)
		}
	}
	return "null"
}
