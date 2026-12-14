package runtime

import (
	"errors"
	"reflect"

	"github.com/dop251/goja"
)

// JSError describes a JavaScript exception or Promise rejection. Fields may
// contain private application data. Stack is excluded from Error().
type JSError struct {
	Code    string
	Name    string
	Message string
	Stack   string
	Cause   error
}

func (e *JSError) Error() string {
	switch {
	case e.Name != "" && e.Message != "":
		return e.Name + ": " + e.Message
	case e.Message != "":
		return e.Message
	case e.Name != "":
		return e.Name
	default:
		return "JavaScript error"
	}
}

func (e *JSError) Unwrap() error { return e.Cause }

// Keep the original exception reachable, including Goja's own unwrapping of GoError.
func jsException(vm *goja.Runtime, err error) error {
	ex, ok := err.(*goja.Exception)
	if !ok {
		return err
	}
	e := jsError(vm, ex.Value(), true)
	if e.Cause == nil || e.Name == "GoError" {
		e.Cause = ex
	} else {
		e.Cause = errors.Join(ex, e.Cause)
	}
	return e
}

// Only export host errors. Exporting a JS object can walk an arbitrary graph.
func goCause(value goja.Value) error {
	if obj, ok := value.(*goja.Object); ok && obj.ExportType().Implements(reflect.TypeFor[error]()) {
		err, _ := obj.Export().(error)
		return err
	}
	return nil
}

func jsError(vm *goja.Runtime, value goja.Value, readCause bool) *JSError {
	obj, ok := value.(*goja.Object)
	if !ok {
		return &JSError{Message: FormatJSValue(value)}
	}

	if err := goCause(obj); err != nil {
		return &JSError{Message: err.Error(), Cause: err}
	}

	// A throwing getter must not replace the original failure. Avoid coercing
	// arbitrary objects or recursively exporting their properties.
	get := func(key string) (v goja.Value) {
		vm.Try(func() { v = obj.Get(key) })
		return v
	}
	field := func(key string) string {
		if v := get(key); goja.IsString(v) {
			return v.String()
		}
		return ""
	}
	e := &JSError{
		Code:    field("code"),
		Name:    field("name"),
		Message: field("message"),
		Stack:   field("stack"),
	}
	// Promise rejections have no *goja.Exception to unwrap. NewGoError
	// stores the original Go error in value.
	if e.Name == "GoError" {
		e.Cause = goCause(get("value"))
	}
	// Read only the immediate JS cause. Error graphs can be cyclic.
	if readCause && e.Cause == nil {
		if cause := get("cause"); cause != nil && !goja.IsUndefined(cause) && cause != obj {
			e.Cause = jsError(vm, cause, false)
		}
	}
	return e
}
