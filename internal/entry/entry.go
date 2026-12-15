// Package entry shares Goja export lookup between adapters and the runtime.
package entry

import (
	"errors"
	"fmt"
	"strings"

	"github.com/dop251/goja"
)

// Resolve looks up a callable and receiver in Call order without invoking it.
func Resolve(entry *goja.Object, methods ...string) (goja.Callable, goja.Value, error) {
	return resolve(entry, false, methods...)
}

// CheckOptional accepts an absent method but rejects a non-callable export.
func CheckOptional(entry *goja.Object, method string) error {
	_, _, err := resolve(entry, true, method)
	return err
}

func resolve(entry *goja.Object, optional bool, methods ...string) (goja.Callable, goja.Value, error) {
	if entry == nil {
		return nil, nil, errors.New("pbssr: entry object is nil")
	}
	def, _ := entry.Get("default").(*goja.Object)
	for _, method := range methods {
		if method == "" {
			if def != nil {
				if fn, ok := goja.AssertFunction(def); ok {
					return fn, entry, nil
				}
			}
			if fn, ok := goja.AssertFunction(entry); ok {
				return fn, goja.Undefined(), nil
			}
			continue
		}
		present := false
		if def != nil {
			value := def.Get(method)
			if value != nil {
				present = true
			}
			if fn, ok := goja.AssertFunction(value); ok {
				return fn, def, nil
			}
		}
		value := entry.Get(method)
		if optional && !present && value == nil {
			return nil, nil, nil
		}
		if fn, ok := goja.AssertFunction(value); ok {
			return fn, entry, nil
		}
	}
	if len(methods) == 0 {
		return nil, nil, errors.New("pbssr: empty entry requirement")
	}
	if len(methods) > 1 {
		names := make([]string, len(methods))
		for i, name := range methods {
			if name == "" {
				names[i] = "a default function"
			} else {
				names[i] = fmt.Sprintf("a %q method", name)
			}
		}
		return nil, nil, fmt.Errorf("pbssr: expected %s", strings.Join(names, " or "))
	}
	if methods[0] == "" {
		return nil, nil, errors.New("pbssr: entry is not a function")
	}
	return nil, nil, fmt.Errorf("pbssr: entry %q is not a function", methods[0])
}
