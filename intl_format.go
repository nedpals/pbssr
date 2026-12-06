package pbssr

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"unicode"

	"github.com/dop251/goja"
	"golang.org/x/text/collate"
	"golang.org/x/text/currency"
	"golang.org/x/text/feature/plural"
	"golang.org/x/text/message"
	"golang.org/x/text/number"
)

// --- Intl.NumberFormat ---

var currencySymbols = map[string]string{
	"USD": "$",
	"EUR": "€",
	"GBP": "£",
	"JPY": "¥",
	"CNY": "¥",
	"PHP": "₱",
	"KRW": "₩",
	"INR": "₹",
	"CAD": "CA$",
	"AUD": "A$",
	"CHF": "CHF",
	"SGD": "S$",
	"HKD": "HK$",
}

var narrowCurrencySymbols = map[string]string{
	"USD": "$",
	"EUR": "€",
	"GBP": "£",
	"JPY": "¥",
	"CNY": "¥",
	"PHP": "₱",
	"KRW": "₩",
	"INR": "₹",
	"CAD": "$",
	"AUD": "$",
}

func currencyFractionDigits(code string) int {
	switch code {
	case "JPY", "KRW", "VND", "CLP", "ISK":
		return 0
	case "BHD", "IQD", "JOD", "KWD", "LYD", "OMR", "TND":
		return 3
	default:
		return 2
	}
}

func installIntlNumberFormat(vm *goja.Runtime, intlObj *goja.Object) {
	var nfProto *goja.Object

	ctor := vm.ToValue(func(call goja.ConstructorCall) *goja.Object {
		tag, localeStr := resolveLocale(vm, call.Argument(0))
		opts := getOptionsObj(vm, call.Argument(1))

		style, _ := getStringOpt(opts, "style", "decimal")
		switch style {
		case "decimal", "percent", "currency":
		default:
			throwRangeError(vm, fmt.Sprintf("Value %s out of range for style", style))
		}

		curCode, hasCur := getStringOpt(opts, "currency", "")
		var curUnit currency.Unit
		if style == "currency" {
			if !hasCur || curCode == "" {
				panic(vm.NewTypeError("Currency code is required with currency style"))
			}
			curCode = strings.ToUpper(curCode)
			u, err := currency.ParseISO(curCode)
			if err != nil {
				throwRangeError(vm, fmt.Sprintf("Invalid currency code: %s", curCode))
			}
			curUnit = u
		}

		currencyDisplay, _ := getStringOpt(opts, "currencyDisplay", "symbol")
		useGrouping, _ := getBoolOpt(opts, "useGrouping", true)
		notation, _ := getStringOpt(opts, "notation", "standard")
		minInt, hasMinInt := getIntOpt(opts, "minimumIntegerDigits", 1)
		minFrac, hasMinFrac := getIntOpt(opts, "minimumFractionDigits", 0)
		maxFrac, hasMaxFrac := getIntOpt(opts, "maximumFractionDigits", 3)

		if style == "currency" {
			defFrac := currencyFractionDigits(curCode)
			if !hasMinFrac {
				minFrac = defFrac
			}
			if !hasMaxFrac {
				maxFrac = defFrac
			}
		} else if style == "percent" {
			if !hasMinFrac {
				minFrac = 0
			}
			if !hasMaxFrac {
				maxFrac = 0
			}
		}
		if hasMinFrac && !hasMaxFrac && minFrac > maxFrac {
			maxFrac = minFrac
		}
		if maxFrac < minFrac {
			maxFrac = minFrac
		}

		lang := baseLangCode(tag)
		printer := message.NewPrinter(tag)

		buildNumOpts := func(minF, maxF int) []number.Option {
			var nopts []number.Option
			if !useGrouping {
				nopts = append(nopts, number.NoSeparator())
			}
			if hasMinInt && minInt > 0 {
				nopts = append(nopts, number.MinIntegerDigits(minInt))
			}
			nopts = append(nopts, number.MinFractionDigits(minF), number.MaxFractionDigits(maxF))
			return nopts
		}

		resolveCurrencyStr := func() string {
			switch currencyDisplay {
			case "code":
				return curUnit.String()
			case "narrowSymbol":
				if s, ok := narrowCurrencySymbols[curCode]; ok {
					return s
				}
				if s, ok := currencySymbols[curCode]; ok {
					return s
				}
				return curUnit.String()
			default:
				if s, ok := currencySymbols[curCode]; ok {
					return s
				}
				return curUnit.String()
			}
		}

		formatNumberParts := func(v float64) []intlPart {
			if math.IsNaN(v) {
				return []intlPart{{Type: "nan", Value: "NaN"}}
			}
			if math.IsInf(v, 1) {
				return []intlPart{{Type: "infinity", Value: "∞"}}
			}
			if math.IsInf(v, -1) {
				return []intlPart{{Type: "minusSign", Value: "-"}, {Type: "infinity", Value: "∞"}}
			}

			var parts []intlPart
			isNeg := math.Signbit(v)
			absVal := math.Abs(v)

			if style == "percent" {
				absVal *= 100
			}

			compactSuffix := ""
			effMinFrac := minFrac
			effMaxFrac := maxFrac
			if notation == "compact" && absVal >= 1000 {
				switch {
				case absVal >= 1e12:
					absVal /= 1e12
					compactSuffix = "T"
				case absVal >= 1e9:
					absVal /= 1e9
					compactSuffix = "B"
				case absVal >= 1e6:
					absVal /= 1e6
					compactSuffix = "M"
				case absVal >= 1e3:
					absVal /= 1e3
					compactSuffix = "K"
				}
				if !hasMinFrac {
					effMinFrac = 0
				}
				if !hasMaxFrac {
					effMaxFrac = 1
				}
			}

			formatted := printer.Sprintf("%v", number.Decimal(absVal, buildNumOpts(effMinFrac, effMaxFrac)...))

			if isNeg {
				parts = append(parts, intlPart{Type: "minusSign", Value: "-"})
			}

			curStr := ""
			curPrefix := true
			if style == "currency" {
				curStr = resolveCurrencyStr()
				if lang == "de" || lang == "fr" || lang == "es" || lang == "it" || lang == "pt" {
					curPrefix = false
				}
				if curPrefix {
					parts = append(parts, intlPart{Type: "currency", Value: curStr})
					if currencyDisplay == "code" {
						parts = append(parts, intlPart{Type: "literal", Value: " "})
					}
				}
			}

			// Split formatted numeric string into integer, group, decimal, fraction parts
			parts = append(parts, splitFormattedNumberParts(formatted, lang)...)

			if compactSuffix != "" {
				parts = append(parts, intlPart{Type: "compact", Value: compactSuffix})
			}

			if style == "percent" {
				parts = append(parts, intlPart{Type: "percentSign", Value: "%"})
			} else if style == "currency" && !curPrefix {
				parts = append(parts, intlPart{Type: "literal", Value: " "}, intlPart{Type: "currency", Value: curStr})
			}

			return parts
		}

		obj := call.This
		if obj == nil || obj == vm.GlobalObject() {
			obj = vm.NewObject()
			if nfProto != nil {
				_ = obj.SetPrototype(nfProto)
			}
		}

		_ = obj.Set("format", func(call goja.FunctionCall) goja.Value {
			v := call.Argument(0).ToFloat()
			parts := formatNumberParts(v)
			var sb strings.Builder
			for _, p := range parts {
				sb.WriteString(p.Value)
			}
			return vm.ToValue(sb.String())
		})

		_ = obj.Set("formatToParts", func(call goja.FunctionCall) goja.Value {
			v := call.Argument(0).ToFloat()
			parts := formatNumberParts(v)
			out := make([]map[string]string, len(parts))
			for i, p := range parts {
				out[i] = map[string]string{"type": p.Type, "value": p.Value}
			}
			return vm.ToValue(out)
		})

		_ = obj.Set("resolvedOptions", func(goja.FunctionCall) goja.Value {
			res := vm.NewObject()
			_ = res.Set("locale", localeStr)
			_ = res.Set("numberingSystem", "latn")
			_ = res.Set("style", style)
			_ = res.Set("useGrouping", useGrouping)
			_ = res.Set("notation", notation)
			_ = res.Set("minimumIntegerDigits", minInt)
			_ = res.Set("minimumFractionDigits", minFrac)
			_ = res.Set("maximumFractionDigits", maxFrac)
			if style == "currency" {
				_ = res.Set("currency", curCode)
				_ = res.Set("currencyDisplay", currencyDisplay)
			}
			return res
		})

		if obj != call.This {
			return obj
		}
		return nil
	})

	ctorObj := ctor.ToObject(vm)
	nfProto = ctorObj.Get("prototype").ToObject(vm)
	_ = ctorObj.Set("supportedLocalesOf", makeSupportedLocalesOf(vm))
	_ = intlObj.Set("NumberFormat", ctor)
}

func splitFormattedNumberParts(s string, lang string) []intlPart {
	// Determine decimal separator by scanning from the right:
	// If there is a non-digit rune in the string, the last separator whose
	// following digit count != 3 OR which is ',' in comma-decimal locales is decimal.
	// Better: find the decimal separator used by x/text/number for this locale.
	decSep := "."
	switch lang {
	case "de", "es", "fr", "it", "pt", "nl", "pl", "ru", "tr", "vi", "id":
		decSep = ","
	}

	intPart := s
	fracPart := ""
	hasDec := false
	if idx := strings.LastIndex(s, decSep); idx >= 0 {
		// Verify everything after idx is digits
		after := s[idx+len(decSep):]
		allDigits := len(after) > 0
		for _, r := range after {
			if !unicode.IsDigit(r) {
				allDigits = false
				break
			}
		}
		if allDigits {
			intPart = s[:idx]
			fracPart = after
			hasDec = true
		}
	}

	var parts []intlPart
	var curDigits strings.Builder
	flushDigits := func() {
		if curDigits.Len() > 0 {
			parts = append(parts, intlPart{Type: "integer", Value: curDigits.String()})
			curDigits.Reset()
		}
	}
	for _, r := range intPart {
		if unicode.IsDigit(r) {
			curDigits.WriteRune(r)
		} else {
			flushDigits()
			parts = append(parts, intlPart{Type: "group", Value: string(r)})
		}
	}
	flushDigits()

	if hasDec {
		parts = append(parts, intlPart{Type: "decimal", Value: decSep})
		parts = append(parts, intlPart{Type: "fraction", Value: fracPart})
	}
	return parts
}

// --- Intl.Collator ---

func installIntlCollator(vm *goja.Runtime, intlObj *goja.Object) {
	var colProto *goja.Object

	ctor := vm.ToValue(func(call goja.ConstructorCall) *goja.Object {
		tag, localeStr := resolveLocale(vm, call.Argument(0))
		opts := getOptionsObj(vm, call.Argument(1))

		usage, _ := getStringOpt(opts, "usage", "sort")
		sensitivity, _ := getStringOpt(opts, "sensitivity", "variant")
		ignorePunctuation, _ := getBoolOpt(opts, "ignorePunctuation", false)
		numeric, _ := getBoolOpt(opts, "numeric", false)
		caseFirst, _ := getStringOpt(opts, "caseFirst", "false")

		var colOpts []collate.Option
		switch sensitivity {
		case "base":
			colOpts = append(colOpts, collate.IgnoreDiacritics, collate.IgnoreCase)
		case "accent":
			colOpts = append(colOpts, collate.IgnoreCase)
		case "case":
			colOpts = append(colOpts, collate.IgnoreDiacritics)
		case "variant":
		default:
			throwRangeError(vm, fmt.Sprintf("Value %s out of range for sensitivity", sensitivity))
		}
		if numeric {
			colOpts = append(colOpts, collate.Numeric)
		}
		if ignorePunctuation {
			colOpts = append(colOpts, collate.Loose)
		}

		collator := collate.New(tag, colOpts...)

		obj := call.This
		if obj == nil || obj == vm.GlobalObject() {
			obj = vm.NewObject()
			if colProto != nil {
				_ = obj.SetPrototype(colProto)
			}
		}

		_ = obj.Set("compare", func(call goja.FunctionCall) goja.Value {
			a := call.Argument(0).String()
			b := call.Argument(1).String()
			cmp := collator.CompareString(a, b)
			if cmp < 0 {
				return vm.ToValue(-1)
			}
			if cmp > 0 {
				return vm.ToValue(1)
			}
			return vm.ToValue(0)
		})

		_ = obj.Set("resolvedOptions", func(goja.FunctionCall) goja.Value {
			res := vm.NewObject()
			_ = res.Set("locale", localeStr)
			_ = res.Set("usage", usage)
			_ = res.Set("sensitivity", sensitivity)
			_ = res.Set("ignorePunctuation", ignorePunctuation)
			_ = res.Set("numeric", numeric)
			_ = res.Set("caseFirst", caseFirst)
			_ = res.Set("collation", "default")
			return res
		})

		if obj != call.This {
			return obj
		}
		return nil
	})

	ctorObj := ctor.ToObject(vm)
	colProto = ctorObj.Get("prototype").ToObject(vm)
	_ = ctorObj.Set("supportedLocalesOf", makeSupportedLocalesOf(vm))
	_ = intlObj.Set("Collator", ctor)
}

// --- Intl.PluralRules ---

func installIntlPluralRules(vm *goja.Runtime, intlObj *goja.Object) {
	var prProto *goja.Object

	ctor := vm.ToValue(func(call goja.ConstructorCall) *goja.Object {
		tag, localeStr := resolveLocale(vm, call.Argument(0))
		opts := getOptionsObj(vm, call.Argument(1))

		pluralType, _ := getStringOpt(opts, "type", "cardinal")
		rules := plural.Cardinal
		switch pluralType {
		case "cardinal":
			rules = plural.Cardinal
		case "ordinal":
			rules = plural.Ordinal
		default:
			throwRangeError(vm, fmt.Sprintf("Value %s out of range for type", pluralType))
		}

		obj := call.This
		if obj == nil || obj == vm.GlobalObject() {
			obj = vm.NewObject()
			if prProto != nil {
				_ = obj.SetPrototype(prProto)
			}
		}

		_ = obj.Set("select", func(call goja.FunctionCall) goja.Value {
			n := call.Argument(0).ToFloat()
			if math.IsNaN(n) || math.IsInf(n, 0) {
				return vm.ToValue("other")
			}
			i, v, w, f, t := splitPluralOperands(n)
			form := rules.MatchPlural(tag, i, v, w, f, t)
			return vm.ToValue(pluralFormString(form))
		})

		_ = obj.Set("resolvedOptions", func(goja.FunctionCall) goja.Value {
			res := vm.NewObject()
			_ = res.Set("locale", localeStr)
			_ = res.Set("type", pluralType)
			_ = res.Set("pluralCategories", []string{"zero", "one", "two", "few", "many", "other"})
			return res
		})

		if obj != call.This {
			return obj
		}
		return nil
	})

	ctorObj := ctor.ToObject(vm)
	prProto = ctorObj.Get("prototype").ToObject(vm)
	_ = ctorObj.Set("supportedLocalesOf", makeSupportedLocalesOf(vm))
	_ = intlObj.Set("PluralRules", ctor)
}

func splitPluralOperands(n float64) (i, v, w, f, t int) {
	s := strconv.FormatFloat(math.Abs(n), 'f', -1, 64)
	dot := strings.IndexByte(s, '.')
	if dot < 0 {
		iv, _ := strconv.Atoi(s)
		return iv, 0, 0, 0, 0
	}
	iv, _ := strconv.Atoi(s[:dot])
	frac := s[dot+1:]
	v = len(frac)
	fv, _ := strconv.Atoi(frac)
	trimmed := strings.TrimRight(frac, "0")
	w = len(trimmed)
	tv, _ := strconv.Atoi(trimmed)
	return iv, v, w, fv, tv
}

func pluralFormString(f plural.Form) string {
	switch f {
	case plural.Zero:
		return "zero"
	case plural.One:
		return "one"
	case plural.Two:
		return "two"
	case plural.Few:
		return "few"
	case plural.Many:
		return "many"
	default:
		return "other"
	}
}

// --- Intl.ListFormat ---

type listConn struct {
	pair string
	mid  string
	end  string
}

func getListConnectors(lang, listType, style string) listConn {
	if listType == "unit" {
		if style == "narrow" {
			return listConn{pair: " ", mid: " ", end: " "}
		}
		return listConn{pair: ", ", mid: ", ", end: ", "}
	}
	if style == "narrow" && listType == "conjunction" {
		return listConn{pair: ", ", mid: ", ", end: ", "}
	}
	if listType == "disjunction" {
		switch lang {
		case "es":
			return listConn{pair: " o ", mid: ", ", end: " o "}
		case "fr":
			return listConn{pair: " ou ", mid: ", ", end: " ou "}
		case "de":
			return listConn{pair: " oder ", mid: ", ", end: " oder "}
		case "pt", "it":
			return listConn{pair: " o ", mid: ", ", end: " o "}
		case "ja":
			return listConn{pair: "または", mid: "、", end: "、または"}
		case "zh":
			return listConn{pair: "或", mid: "、", end: "或"}
		default:
			return listConn{pair: " or ", mid: ", ", end: ", or "}
		}
	}
	// conjunction
	if style == "short" {
		switch lang {
		case "en":
			return listConn{pair: " & ", mid: ", ", end: ", & "}
		}
	}
	switch lang {
	case "es":
		return listConn{pair: " y ", mid: ", ", end: " y "}
	case "fr":
		return listConn{pair: " et ", mid: ", ", end: " et "}
	case "de":
		return listConn{pair: " und ", mid: ", ", end: " und "}
	case "pt":
		return listConn{pair: " e ", mid: ", ", end: " e "}
	case "it":
		return listConn{pair: " e ", mid: ", ", end: " e "}
	case "ja":
		return listConn{pair: "、", mid: "、", end: "、"}
	case "zh":
		return listConn{pair: "和", mid: "、", end: "和"}
	case "fil":
		return listConn{pair: " at ", mid: ", ", end: ", at "}
	default:
		return listConn{pair: " and ", mid: ", ", end: ", and "}
	}
}

func installIntlListFormat(vm *goja.Runtime, intlObj *goja.Object) {
	var lfProto *goja.Object

	ctor := vm.ToValue(func(call goja.ConstructorCall) *goja.Object {
		tag, localeStr := resolveLocale(vm, call.Argument(0))
		opts := getOptionsObj(vm, call.Argument(1))

		listType, _ := getStringOpt(opts, "type", "conjunction")
		switch listType {
		case "conjunction", "disjunction", "unit":
		default:
			throwRangeError(vm, fmt.Sprintf("Value %s out of range for type", listType))
		}

		style, _ := getStringOpt(opts, "style", "long")
		switch style {
		case "long", "short", "narrow":
		default:
			throwRangeError(vm, fmt.Sprintf("Value %s out of range for style", style))
		}

		conn := getListConnectors(baseLangCode(tag), listType, style)

		extractList := func(arg goja.Value) []string {
			if arg == nil || goja.IsUndefined(arg) {
				return nil
			}
			obj := arg.ToObject(vm)
			lenVal := obj.Get("length")
			if lenVal == nil || goja.IsUndefined(lenVal) {
				return nil
			}
			n := int(lenVal.ToInteger())
			items := make([]string, n)
			for i := 0; i < n; i++ {
				items[i] = obj.Get(strconv.Itoa(i)).String()
			}
			return items
		}

		buildParts := func(items []string) []intlPart {
			if len(items) == 0 {
				return nil
			}
			if len(items) == 1 {
				return []intlPart{{Type: "element", Value: items[0]}}
			}
			if len(items) == 2 {
				return []intlPart{
					{Type: "element", Value: items[0]},
					{Type: "literal", Value: conn.pair},
					{Type: "element", Value: items[1]},
				}
			}
			parts := make([]intlPart, 0, len(items)*2-1)
			for i, item := range items {
				if i > 0 {
					lit := conn.mid
					if i == len(items)-1 {
						lit = conn.end
					}
					parts = append(parts, intlPart{Type: "literal", Value: lit})
				}
				parts = append(parts, intlPart{Type: "element", Value: item})
			}
			return parts
		}

		obj := call.This
		if obj == nil || obj == vm.GlobalObject() {
			obj = vm.NewObject()
			if lfProto != nil {
				_ = obj.SetPrototype(lfProto)
			}
		}

		_ = obj.Set("format", func(call goja.FunctionCall) goja.Value {
			parts := buildParts(extractList(call.Argument(0)))
			var sb strings.Builder
			for _, p := range parts {
				sb.WriteString(p.Value)
			}
			return vm.ToValue(sb.String())
		})

		_ = obj.Set("formatToParts", func(call goja.FunctionCall) goja.Value {
			parts := buildParts(extractList(call.Argument(0)))
			out := make([]map[string]string, len(parts))
			for i, p := range parts {
				out[i] = map[string]string{"type": p.Type, "value": p.Value}
			}
			return vm.ToValue(out)
		})

		_ = obj.Set("resolvedOptions", func(goja.FunctionCall) goja.Value {
			res := vm.NewObject()
			_ = res.Set("locale", localeStr)
			_ = res.Set("type", listType)
			_ = res.Set("style", style)
			return res
		})

		if obj != call.This {
			return obj
		}
		return nil
	})

	ctorObj := ctor.ToObject(vm)
	lfProto = ctorObj.Get("prototype").ToObject(vm)
	_ = ctorObj.Set("supportedLocalesOf", makeSupportedLocalesOf(vm))
	_ = intlObj.Set("ListFormat", ctor)
}
