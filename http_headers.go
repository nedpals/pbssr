package pbssr

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/dop251/goja"
)

func readResponseHeaders(vm *goja.Runtime, headers *goja.Object, maxBytes int64) (http.Header, error) {
	out := make(http.Header)
	left := byteLimit(maxBytes)
	err := visitResponseHeaders(vm, headers, &left, func(name, value goja.Value) error {
		if !left.take(headerFieldOverhead) {
			return ErrResponseHeadersTooLarge
		}
		key, ok := left.takeString(name)
		if !ok {
			return ErrResponseHeadersTooLarge
		}
		field, ok := left.takeString(value)
		if !ok {
			return ErrResponseHeadersTooLarge
		}
		out.Add(key, field)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// visitResponseHeaders accepts the Headers shim as well as custom Headers, header tuples,
// and plain objects. A visitor error stops traversal without exporting a
// complete JS array or object.
func visitResponseHeaders(vm *goja.Runtime, obj *goja.Object, left *byteLimit, visit func(name, value goja.Value) error) error {
	if obj.ClassName() == "Array" {
		return visitHeaderArray(obj, left, func(item goja.Value) error {
			pair, ok := item.(*goja.Object)
			if !ok || pair.ClassName() != "Array" || pair.Get("length").ToInteger() < 2 {
				return nil
			}
			return visit(headerStringValue(vm, pair.Get("0")), headerStringValue(vm, pair.Get("1")))
		})
	}
	if each, ok := goja.AssertFunction(obj.Get("_forEachRaw")); ok {
		return visitEachHeader(vm, obj, each, visit)
	}
	if each, ok := goja.AssertFunction(obj.Get("forEach")); ok {
		getCookies, hasCookies := goja.AssertFunction(obj.Get("getSetCookie"))
		err := visitEachHeader(vm, obj, each, func(name, value goja.Value) error {
			if name, ok := name.(goja.String); hasCookies && ok && name.Length() == len("set-cookie") && strings.EqualFold(name.String(), "set-cookie") {
				return nil
			}
			return visit(name, value)
		})
		if err != nil || !hasCookies {
			return err
		}
		cookies, err := getCookies(obj)
		if err != nil || !presentJSValue(cookies) {
			return err
		}
		name := vm.ToValue("Set-Cookie")
		return visitHeaderArray(cookies.ToObject(vm), left, func(value goja.Value) error {
			return visit(name, headerStringValue(vm, value))
		})
	}
	value, err := vm.RunProgram(visitHeaderObject)
	if err != nil {
		return err
	}
	each, _ := goja.AssertFunction(value)
	return visitEachHeader(vm, obj, each, visit)
}

var visitHeaderObject = goja.MustCompile("pbssr: response header object", `(function(cb) {
  for (const name in this) {
    if (Object.prototype.hasOwnProperty.call(this, name)) cb(this[name], name);
  }
})`, true)

func visitEachHeader(vm *goja.Runtime, obj *goja.Object, each goja.Callable, visit func(name, value goja.Value) error) error {
	var visitErr error
	_, err := each(obj, vm.ToValue(func(call goja.FunctionCall) goja.Value {
		if visitErr == nil {
			visitErr = visit(call.Argument(1), call.Argument(0))
		}
		if visitErr != nil {
			panic(vm.NewGoError(visitErr))
		}
		return goja.Undefined()
	}))
	if visitErr != nil {
		return visitErr
	}
	return err
}

func visitHeaderArray(obj *goja.Object, left *byteLimit, visit func(goja.Value) error) error {
	length := obj.Get("length")
	if !presentJSValue(length) {
		return nil
	}
	n := length.ToInteger()
	// Reject oversized tuple lists before walking them, including sparse or
	// malformed entries that otherwise would not consume field bytes.
	if *left >= 0 && n > int64(*left)/headerFieldOverhead {
		return ErrResponseHeadersTooLarge
	}
	for i := int64(0); i < n; i++ {
		if err := visit(obj.Get(strconv.FormatInt(i, 10))); err != nil {
			return err
		}
	}
	return nil
}

func headerStringValue(vm *goja.Runtime, val goja.Value) goja.Value {
	if !presentJSValue(val) {
		return vm.ToValue("")
	}
	return val
}
