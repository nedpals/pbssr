package runtime

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/dop251/goja"
	"golang.org/x/text/language"
)

func installIntlAPI(vm *goja.Runtime) {
	intlObj := vm.NewObject()

	installIntlDateTimeFormat(vm, intlObj)
	installIntlNumberFormat(vm, intlObj)
	installIntlCollator(vm, intlObj)
	installIntlPluralRules(vm, intlObj)
	installIntlListFormat(vm, intlObj)
	installIntlLocale(vm, intlObj)

	_ = intlObj.Set("getCanonicalLocales", func(call goja.FunctionCall) goja.Value {
		tags := parseLocalesList(vm, call.Argument(0))
		out := make([]string, len(tags))
		for i, t := range tags {
			out[i] = t.String()
		}
		return vm.ToValue(out)
	})

	_ = vm.Set("Intl", intlObj)
}

func throwRangeError(vm *goja.Runtime, msg string) {
	errVal, err := vm.New(vm.Get("RangeError"), vm.ToValue(msg))
	if err != nil {
		panic(vm.NewTypeError(msg))
	}
	panic(errVal)
}

func getOptionsObj(vm *goja.Runtime, val goja.Value) *goja.Object {
	if val == nil || goja.IsUndefined(val) || goja.IsNull(val) {
		return nil
	}
	return val.ToObject(vm)
}

func getStringOpt(opts *goja.Object, key, def string) (string, bool) {
	if opts == nil {
		return def, false
	}
	v := opts.Get(key)
	if v == nil || goja.IsUndefined(v) {
		return def, false
	}
	return v.String(), true
}

func getBoolOpt(opts *goja.Object, key string, def bool) (bool, bool) {
	if opts == nil {
		return def, false
	}
	v := opts.Get(key)
	if v == nil || goja.IsUndefined(v) {
		return def, false
	}
	return v.ToBoolean(), true
}

func getIntOpt(opts *goja.Object, key string, def int) (int, bool) {
	if opts == nil {
		return def, false
	}
	v := opts.Get(key)
	if v == nil || goja.IsUndefined(v) {
		return def, false
	}
	return int(v.ToInteger()), true
}

func parseLocalesList(vm *goja.Runtime, val goja.Value) []language.Tag {
	if val == nil || goja.IsUndefined(val) {
		return nil
	}
	var raw []string
	if obj, ok := val.(*goja.Object); ok && val.ExportType() != nil {
		lenVal := obj.Get("length")
		if lenVal != nil && !goja.IsUndefined(lenVal) {
			n := int(lenVal.ToInteger())
			raw = make([]string, 0, n)
			for i := 0; i < n; i++ {
				item := obj.Get(strconv.Itoa(i))
				if item == nil || goja.IsUndefined(item) || goja.IsNull(item) {
					throwRangeError(vm, "Invalid language tag")
				}
				raw = append(raw, item.String())
			}
		} else {
			raw = []string{val.String()}
		}
	} else {
		raw = []string{val.String()}
	}

	seen := make(map[string]struct{}, len(raw))
	out := make([]language.Tag, 0, len(raw))
	for _, s := range raw {
		tag, err := language.Parse(s)
		if err != nil || tag == language.Und {
			throwRangeError(vm, fmt.Sprintf("Invalid language tag: %s", s))
		}
		canon := tag.String()
		if _, exists := seen[canon]; !exists {
			seen[canon] = struct{}{}
			out = append(out, tag)
		}
	}
	return out
}

func resolveLocale(vm *goja.Runtime, val goja.Value) (language.Tag, string) {
	tags := parseLocalesList(vm, val)
	if len(tags) == 0 {
		return language.AmericanEnglish, "en-US"
	}
	return tags[0], tags[0].String()
}

func makeSupportedLocalesOf(vm *goja.Runtime) func(goja.FunctionCall) goja.Value {
	return func(call goja.FunctionCall) goja.Value {
		tags := parseLocalesList(vm, call.Argument(0))
		out := make([]string, len(tags))
		for i, t := range tags {
			out[i] = t.String()
		}
		return vm.ToValue(out)
	}
}

func baseLangCode(tag language.Tag) string {
	b, _ := tag.Base()
	code := b.String()
	if code == "tl" {
		return "fil"
	}
	return code
}

type intlPart struct {
	Type  string
	Value string
}

// --- Intl.Locale ---

var rtlLanguages = map[string]bool{
	"ar":  true,
	"he":  true,
	"iw":  true,
	"fa":  true,
	"ur":  true,
	"yi":  true,
	"ps":  true,
	"sd":  true,
	"ug":  true,
	"dv":  true,
	"ckb": true,
}

func installIntlLocale(vm *goja.Runtime, intlObj *goja.Object) {
	var localeProto *goja.Object

	var buildLocaleObj func(tag language.Tag, obj *goja.Object) *goja.Object
	buildLocaleObj = func(tag language.Tag, obj *goja.Object) *goja.Object {
		b, s, r := tag.Raw()
		var langVal any = goja.Undefined()
		if b != (language.Base{}) {
			langVal = b.String()
		}
		var scriptVal any = goja.Undefined()
		if s != (language.Script{}) {
			scriptVal = s.String()
		}
		var regionVal any = goja.Undefined()
		if r != (language.Region{}) {
			regionVal = r.String()
		}

		// baseName strips -u- / -t- extensions
		baseTag := tag
		if b != (language.Base{}) {
			var parts []string
			parts = append(parts, b.String())
			if s != (language.Script{}) {
				parts = append(parts, s.String())
			}
			if r != (language.Region{}) {
				parts = append(parts, r.String())
			}
			baseName := strings.Join(parts, "-")
			_ = obj.Set("baseName", baseName)
		} else {
			_ = obj.Set("baseName", tag.String())
		}
		_ = baseTag

		_ = obj.Set("language", langVal)
		_ = obj.Set("script", scriptVal)
		_ = obj.Set("region", regionVal)
		_ = obj.Set("toString", func(goja.FunctionCall) goja.Value {
			return vm.ToValue(tag.String())
		})
		_ = obj.Set("getTextInfo", func(goja.FunctionCall) goja.Value {
			bLik, _ := tag.Base()
			dir := "ltr"
			if rtlLanguages[bLik.String()] {
				dir = "rtl"
			}
			res := vm.NewObject()
			_ = res.Set("direction", dir)
			return res
		})
		_ = obj.Set("maximize", func(goja.FunctionCall) goja.Value {
			mb, _ := tag.Base()
			ms, _ := tag.Script()
			mr, _ := tag.Region()
			maxTag := language.Make(fmt.Sprintf("%s-%s-%s", mb.String(), ms.String(), mr.String()))
			newObj := vm.NewObject()
			_ = newObj.SetPrototype(localeProto)
			return buildLocaleObj(maxTag, newObj)
		})
		_ = obj.Set("minimize", func(goja.FunctionCall) goja.Value {
			mb, _ := tag.Base()
			ms, _ := tag.Script()
			mr, _ := tag.Region()
			candidates := []string{
				mb.String(),
				fmt.Sprintf("%s-%s", mb.String(), mr.String()),
				fmt.Sprintf("%s-%s", mb.String(), ms.String()),
				fmt.Sprintf("%s-%s-%s", mb.String(), ms.String(), mr.String()),
			}
			minTag := tag
			for _, cand := range candidates {
				ct, err := language.Parse(cand)
				if err != nil {
					continue
				}
				cb, _ := ct.Base()
				cs, _ := ct.Script()
				cr, _ := ct.Region()
				if cb == mb && cs == ms && cr == mr {
					minTag = ct
					break
				}
			}
			newObj := vm.NewObject()
			_ = newObj.SetPrototype(localeProto)
			return buildLocaleObj(minTag, newObj)
		})
		return obj
	}

	ctor := vm.ToValue(func(call goja.ConstructorCall) *goja.Object {
		arg0 := call.Argument(0)
		if goja.IsUndefined(arg0) || goja.IsNull(arg0) {
			panic(vm.NewTypeError("Intl.Locale requires a tag argument"))
		}
		tagStr := arg0.String()
		tag, err := language.Parse(tagStr)
		if err != nil || tag == language.Und {
			throwRangeError(vm, fmt.Sprintf("Invalid language tag: %s", tagStr))
		}

		opts := getOptionsObj(vm, call.Argument(1))
		if opts != nil {
			b, s, r := tag.Raw()
			langStr := b.String()
			scriptStr := ""
			if s != (language.Script{}) {
				scriptStr = s.String()
			}
			regionStr := ""
			if r != (language.Region{}) {
				regionStr = r.String()
			}
			if v, ok := getStringOpt(opts, "language", ""); ok {
				langStr = v
			}
			if v, ok := getStringOpt(opts, "script", ""); ok {
				scriptStr = v
			}
			if v, ok := getStringOpt(opts, "region", ""); ok {
				regionStr = v
			}
			var parts []string
			parts = append(parts, langStr)
			if scriptStr != "" {
				parts = append(parts, scriptStr)
			}
			if regionStr != "" {
				parts = append(parts, regionStr)
			}
			rebuilt, err := language.Parse(strings.Join(parts, "-"))
			if err != nil {
				throwRangeError(vm, fmt.Sprintf("Invalid locale options: %v", err))
			}
			tag = rebuilt
		}

		buildLocaleObj(tag, call.This)
		return nil
	})

	ctorObj := ctor.ToObject(vm)
	localeProto = ctorObj.Get("prototype").ToObject(vm)
	_ = intlObj.Set("Locale", ctor)
}
