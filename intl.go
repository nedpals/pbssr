package pbssr

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/dop251/goja"
	"golang.org/x/text/collate"
	"golang.org/x/text/currency"
	"golang.org/x/text/feature/plural"
	"golang.org/x/text/language"
	"golang.org/x/text/message"
	"golang.org/x/text/number"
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

// --- Intl.DateTimeFormat ---

type dtfLocaleData struct {
	monthsLong    [12]string
	monthsShort   [12]string
	weekdaysLong  [7]string
	weekdaysShort [7]string
	am            string
	pm            string
}

var dtfTables = map[string]dtfLocaleData{
	"en": {
		monthsLong:    [12]string{"January", "February", "March", "April", "May", "June", "July", "August", "September", "October", "November", "December"},
		monthsShort:   [12]string{"Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"},
		weekdaysLong:  [7]string{"Sunday", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday"},
		weekdaysShort: [7]string{"Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat"},
		am:            "AM",
		pm:            "PM",
	},
	"es": {
		monthsLong:    [12]string{"enero", "febrero", "marzo", "abril", "mayo", "junio", "julio", "agosto", "septiembre", "octubre", "noviembre", "diciembre"},
		monthsShort:   [12]string{"ene", "feb", "mar", "abr", "may", "jun", "jul", "ago", "sep", "oct", "nov", "dic"},
		weekdaysLong:  [7]string{"domingo", "lunes", "martes", "miércoles", "jueves", "viernes", "sábado"},
		weekdaysShort: [7]string{"dom", "lun", "mar", "mié", "jue", "vie", "sáb"},
		am:            "a. m.",
		pm:            "p. m.",
	},
	"fr": {
		monthsLong:    [12]string{"janvier", "février", "mars", "avril", "mai", "juin", "juillet", "août", "septembre", "octobre", "novembre", "décembre"},
		monthsShort:   [12]string{"janv.", "févr.", "mars", "avr.", "mai", "juin", "juil.", "août", "sept.", "oct.", "nov.", "déc."},
		weekdaysLong:  [7]string{"dimanche", "lundi", "mardi", "mercredi", "jeudi", "vendredi", "samedi"},
		weekdaysShort: [7]string{"dim.", "lun.", "mar.", "mer.", "jeu.", "ven.", "sam."},
		am:            "AM",
		pm:            "PM",
	},
	"de": {
		monthsLong:    [12]string{"Januar", "Februar", "März", "April", "Mai", "Juni", "Juli", "August", "September", "Oktober", "November", "Dezember"},
		monthsShort:   [12]string{"Jan", "Feb", "Mär", "Apr", "Mai", "Jun", "Jul", "Aug", "Sep", "Okt", "Nov", "Dez"},
		weekdaysLong:  [7]string{"Sonntag", "Montag", "Dienstag", "Mittwoch", "Donnerstag", "Freitag", "Samstag"},
		weekdaysShort: [7]string{"So", "Mo", "Di", "Mi", "Do", "Fr", "Sa"},
		am:            "AM",
		pm:            "PM",
	},
	"ja": {
		monthsLong:    [12]string{"1月", "2月", "3月", "4月", "5月", "6月", "7月", "8月", "9月", "10月", "11月", "12月"},
		monthsShort:   [12]string{"1月", "2月", "3月", "4月", "5月", "6月", "7月", "8月", "9月", "10月", "11月", "12月"},
		weekdaysLong:  [7]string{"日曜日", "月曜日", "火曜日", "水曜日", "木曜日", "金曜日", "土曜日"},
		weekdaysShort: [7]string{"日", "月", "火", "水", "木", "金", "土"},
		am:            "午前",
		pm:            "午後",
	},
	"zh": {
		monthsLong:    [12]string{"一月", "二月", "三月", "四月", "五月", "六月", "七月", "八月", "九月", "十月", "十一月", "十二月"},
		monthsShort:   [12]string{"1月", "2月", "3月", "4月", "5月", "6月", "7月", "8月", "9月", "10月", "11月", "12月"},
		weekdaysLong:  [7]string{"星期日", "星期一", "星期二", "星期三", "星期四", "星期五", "星期六"},
		weekdaysShort: [7]string{"周日", "周一", "周二", "周三", "周四", "周五", "周六"},
		am:            "上午",
		pm:            "下午",
	},
	"ko": {
		monthsLong:    [12]string{"1월", "2월", "3월", "4월", "5월", "6월", "7월", "8월", "9월", "10월", "11월", "12월"},
		monthsShort:   [12]string{"1월", "2월", "3월", "4월", "5월", "6월", "7월", "8월", "9월", "10월", "11월", "12월"},
		weekdaysLong:  [7]string{"일요일", "월요일", "화요일", "수요일", "목요일", "금요일", "토요일"},
		weekdaysShort: [7]string{"일", "월", "화", "수", "목", "금", "토"},
		am:            "오전",
		pm:            "오후",
	},
	"pt": {
		monthsLong:    [12]string{"janeiro", "fevereiro", "março", "abril", "maio", "junho", "julho", "agosto", "setembro", "outubro", "novembro", "dezembro"},
		monthsShort:   [12]string{"jan.", "fev.", "mar.", "abr.", "mai.", "jun.", "jul.", "ago.", "set.", "out.", "nov.", "dez."},
		weekdaysLong:  [7]string{"domingo", "segunda-feira", "terça-feira", "quarta-feira", "quinta-feira", "sexta-feira", "sábado"},
		weekdaysShort: [7]string{"dom.", "seg.", "ter.", "qua.", "qui.", "sex.", "sáb."},
		am:            "AM",
		pm:            "PM",
	},
	"it": {
		monthsLong:    [12]string{"gennaio", "febbraio", "marzo", "aprile", "maggio", "giugno", "luglio", "agosto", "settembre", "ottobre", "novembre", "dicembre"},
		monthsShort:   [12]string{"gen", "feb", "mar", "apr", "mag", "giu", "lug", "ago", "set", "ott", "nov", "dic"},
		weekdaysLong:  [7]string{"domenica", "lunedì", "martedì", "mercoledì", "giovedì", "venerdì", "sabato"},
		weekdaysShort: [7]string{"dom", "lun", "mar", "mer", "gio", "ven", "sab"},
		am:            "AM",
		pm:            "PM",
	},
	"fil": {
		monthsLong:    [12]string{"Enero", "Pebrero", "Marso", "Abril", "Mayo", "Hunyo", "Hulyo", "Agosto", "Setyembre", "Oktubre", "Nobyembre", "Disyembre"},
		monthsShort:   [12]string{"Ene", "Peb", "Mar", "Abr", "May", "Hun", "Hul", "Ago", "Set", "Okt", "Nob", "Dis"},
		weekdaysLong:  [7]string{"Linggo", "Lunes", "Martes", "Miyerkules", "Huwebes", "Biyernes", "Sabado"},
		weekdaysShort: [7]string{"Lin", "Lun", "Mar", "Miy", "Huw", "Biy", "Sab"},
		am:            "AM",
		pm:            "PM",
	},
}

type intlPart struct {
	Type  string
	Value string
}

// numericDateLayout covers common Gregorian, Latin-digit layouts. It is not
// a substitute for a complete CLDR date formatter (see ARCHITECTURE.md).
func numericDateLayout(tag language.Tag) (order []string, separator, suffix string, pad bool) {
	lang := baseLangCode(tag)
	region, _ := tag.Region()
	mdy, dmy, ymd := []string{"month", "day", "year"}, []string{"day", "month", "year"}, []string{"year", "month", "day"}
	switch lang {
	case "en":
		switch region.String() {
		case "CA":
			return ymd, "-", "", true
		case "GB", "AU", "IE", "NZ":
			return dmy, "/", "", true
		case "US", "PH":
			return mdy, "/", "", false
		default:
			return dmy, "/", "", false
		}
	case "fil":
		return mdy, "/", "", false
	case "ja", "zh":
		return ymd, "/", "", false
	case "ko":
		return ymd, ". ", ".", false
	case "de":
		return dmy, ".", "", false
	case "fr":
		return dmy, "/", "", true
	default:
		return dmy, "/", "", false
	}
}

func installIntlDateTimeFormat(vm *goja.Runtime, intlObj *goja.Object) {
	var dtfProto *goja.Object

	ctor := vm.ToValue(func(call goja.ConstructorCall) *goja.Object {
		tag, localeStr := resolveLocale(vm, call.Argument(0))
		opts := getOptionsObj(vm, call.Argument(1))

		tzName, _ := getStringOpt(opts, "timeZone", "UTC")
		if tzName == "" {
			tzName = "UTC"
		}
		loc, err := time.LoadLocation(tzName)
		if err != nil {
			throwRangeError(vm, fmt.Sprintf("Invalid time zone specified: %s", tzName))
		}

		dateStyle, _ := getStringOpt(opts, "dateStyle", "")
		timeStyle, _ := getStringOpt(opts, "timeStyle", "")
		weekdayOpt, _ := getStringOpt(opts, "weekday", "")
		eraOpt, _ := getStringOpt(opts, "era", "")
		yearOpt, _ := getStringOpt(opts, "year", "")
		monthOpt, _ := getStringOpt(opts, "month", "")
		dayOpt, _ := getStringOpt(opts, "day", "")
		hourOpt, _ := getStringOpt(opts, "hour", "")
		minuteOpt, _ := getStringOpt(opts, "minute", "")
		secondOpt, _ := getStringOpt(opts, "second", "")
		tzNameOpt, _ := getStringOpt(opts, "timeZoneName", "")
		hourCycleOpt, hasHourCycle := getStringOpt(opts, "hourCycle", "")
		hour12Opt, hasHour12 := getBoolOpt(opts, "hour12", false)

		if dateStyle != "" {
			switch dateStyle {
			case "full":
				weekdayOpt, yearOpt, monthOpt, dayOpt = "long", "numeric", "long", "numeric"
			case "long":
				yearOpt, monthOpt, dayOpt = "numeric", "long", "numeric"
			case "medium":
				yearOpt, monthOpt, dayOpt = "numeric", "short", "numeric"
			case "short":
				yearOpt, monthOpt, dayOpt = "2-digit", "numeric", "numeric"
			default:
				throwRangeError(vm, fmt.Sprintf("Value %s out of range for dateStyle", dateStyle))
			}
		}
		if timeStyle != "" {
			switch timeStyle {
			case "full":
				hourOpt, minuteOpt, secondOpt, tzNameOpt = "numeric", "2-digit", "2-digit", "long"
			case "long":
				hourOpt, minuteOpt, secondOpt, tzNameOpt = "numeric", "2-digit", "2-digit", "short"
			case "medium":
				hourOpt, minuteOpt, secondOpt = "numeric", "2-digit", "2-digit"
			case "short":
				hourOpt, minuteOpt = "numeric", "2-digit"
			default:
				throwRangeError(vm, fmt.Sprintf("Value %s out of range for timeStyle", timeStyle))
			}
		}

		if dateStyle == "" && timeStyle == "" && weekdayOpt == "" && eraOpt == "" &&
			yearOpt == "" && monthOpt == "" && dayOpt == "" &&
			hourOpt == "" && minuteOpt == "" && secondOpt == "" && tzNameOpt == "" {
			yearOpt = "numeric"
			monthOpt = "numeric"
			dayOpt = "numeric"
		}

		lang := baseLangCode(tag)
		table, ok := dtfTables[lang]
		if !ok {
			table = dtfTables["en"]
		}

		use12Hour := true
		if hasHour12 {
			use12Hour = hour12Opt
		} else if hasHourCycle {
			use12Hour = hourCycleOpt == "h11" || hourCycleOpt == "h12"
		} else if lang == "de" || lang == "fr" || lang == "it" || lang == "ja" {
			use12Hour = false
		}

		extractTime := func(arg goja.Value) time.Time {
			var ms float64
			if arg == nil || goja.IsUndefined(arg) {
				ms = float64(time.Now().UnixMilli())
			} else if obj, ok := arg.(*goja.Object); ok {
				if fn, isFn := goja.AssertFunction(obj.Get("getTime")); isFn {
					res, err := fn(obj)
					if err != nil {
						panic(err)
					}
					ms = res.ToFloat()
				} else {
					ms = arg.ToFloat()
				}
			} else {
				ms = arg.ToFloat()
			}
			if math.IsNaN(ms) || math.IsInf(ms, 0) {
				throwRangeError(vm, "Invalid time value")
			}
			sec := int64(ms) / 1000
			nsec := (int64(ms) % 1000) * 1e6
			return time.Unix(sec, nsec).In(loc)
		}

		buildParts := func(t time.Time) []intlPart {
			var parts []intlPart
			hasDate := weekdayOpt != "" || eraOpt != "" || yearOpt != "" || monthOpt != "" || dayOpt != ""
			hasTime := hourOpt != "" || minuteOpt != "" || secondOpt != "" || tzNameOpt != ""

			if weekdayOpt != "" {
				wd := int(t.Weekday())
				var val string
				switch weekdayOpt {
				case "short":
					val = table.weekdaysShort[wd]
				case "narrow":
					r := []rune(table.weekdaysShort[wd])
					if len(r) > 0 {
						val = string(r[0])
					}
				default:
					val = table.weekdaysLong[wd]
				}
				parts = append(parts, intlPart{Type: "weekday", Value: val})
				if yearOpt != "" || monthOpt != "" || dayOpt != "" {
					parts = append(parts, intlPart{Type: "literal", Value: ", "})
				}
			}

			if monthOpt != "" && dayOpt != "" && yearOpt != "" && (monthOpt == "numeric" || monthOpt == "2-digit") {
				// Use region-aware field order for the supported numeric date layouts.
				order, sep, suffix, pad := numericDateLayout(tag)
				mStr := strconv.Itoa(int(t.Month()))
				if (monthOpt == "2-digit" || pad) && t.Month() < 10 {
					mStr = "0" + mStr
				}
				dStr := strconv.Itoa(t.Day())
				if (dayOpt == "2-digit" || pad) && t.Day() < 10 {
					dStr = "0" + dStr
				}
				yStr := strconv.Itoa(t.Year())
				if yearOpt == "2-digit" {
					yStr = fmt.Sprintf("%02d", t.Year()%100)
				}
				values := map[string]string{"year": yStr, "month": mStr, "day": dStr}
				for i, field := range order {
					if i > 0 {
						parts = append(parts, intlPart{Type: "literal", Value: sep})
					}
					parts = append(parts, intlPart{Type: field, Value: values[field]})
				}
				if suffix != "" {
					parts = append(parts, intlPart{Type: "literal", Value: suffix})
				}
			} else {
				if monthOpt != "" {
					mIdx := int(t.Month()) - 1
					var mVal string
					switch monthOpt {
					case "long":
						mVal = table.monthsLong[mIdx]
					case "short":
						mVal = table.monthsShort[mIdx]
					case "narrow":
						r := []rune(table.monthsShort[mIdx])
						if len(r) > 0 {
							mVal = string(r[0])
						}
					case "2-digit":
						mVal = fmt.Sprintf("%02d", int(t.Month()))
					default:
						mVal = strconv.Itoa(int(t.Month()))
					}
					parts = append(parts, intlPart{Type: "month", Value: mVal})
					if dayOpt != "" {
						parts = append(parts, intlPart{Type: "literal", Value: " "})
					} else if yearOpt != "" {
						parts = append(parts, intlPart{Type: "literal", Value: " "})
					}
				}
				if dayOpt != "" {
					dVal := strconv.Itoa(t.Day())
					if dayOpt == "2-digit" && t.Day() < 10 {
						dVal = "0" + dVal
					}
					parts = append(parts, intlPart{Type: "day", Value: dVal})
					if yearOpt != "" {
						parts = append(parts, intlPart{Type: "literal", Value: ", "})
					}
				}
				if yearOpt != "" {
					yVal := strconv.Itoa(t.Year())
					if yearOpt == "2-digit" {
						yVal = fmt.Sprintf("%02d", t.Year()%100)
					}
					parts = append(parts, intlPart{Type: "year", Value: yVal})
				}
			}

			if eraOpt != "" {
				eraVal := "AD"
				if t.Year() <= 0 {
					eraVal = "BC"
				}
				if hasDate {
					parts = append(parts, intlPart{Type: "literal", Value: " "})
				}
				parts = append(parts, intlPart{Type: "era", Value: eraVal})
			}

			if hasDate && hasTime {
				parts = append(parts, intlPart{Type: "literal", Value: ", "})
			}

			if hourOpt != "" {
				h := t.Hour()
				isPM := h >= 12
				if use12Hour {
					if hourCycleOpt == "h11" {
						h = h % 12
					} else {
						h = h % 12
						if h == 0 {
							h = 12
						}
					}
				} else if hourCycleOpt == "h24" && h == 0 {
					h = 24
				}
				hStr := strconv.Itoa(h)
				if hourOpt == "2-digit" && h < 10 {
					hStr = "0" + hStr
				}
				parts = append(parts, intlPart{Type: "hour", Value: hStr})
				if minuteOpt != "" {
					parts = append(parts, intlPart{Type: "literal", Value: ":"})
				}
				_ = isPM
			}

			if minuteOpt != "" {
				mStr := fmt.Sprintf("%02d", t.Minute())
				if minuteOpt == "numeric" && hourOpt == "" {
					mStr = strconv.Itoa(t.Minute())
				}
				parts = append(parts, intlPart{Type: "minute", Value: mStr})
				if secondOpt != "" {
					parts = append(parts, intlPart{Type: "literal", Value: ":"})
				}
			}

			if secondOpt != "" {
				sStr := fmt.Sprintf("%02d", t.Second())
				if secondOpt == "numeric" && minuteOpt == "" {
					sStr = strconv.Itoa(t.Second())
				}
				parts = append(parts, intlPart{Type: "second", Value: sStr})
			}

			if hourOpt != "" && use12Hour {
				dp := table.am
				if t.Hour() >= 12 {
					dp = table.pm
				}
				parts = append(parts, intlPart{Type: "literal", Value: " "})
				parts = append(parts, intlPart{Type: "dayPeriod", Value: dp})
			}

			if tzNameOpt != "" {
				zone, offset := t.Zone()
				if tzNameOpt == "long" {
					sign := "+"
					if offset < 0 {
						sign = "-"
						offset = -offset
					}
					oh := offset / 3600
					om := (offset % 3600) / 60
					zone = fmt.Sprintf("GMT%s%02d:%02d", sign, oh, om)
				}
				if hourOpt != "" || minuteOpt != "" || secondOpt != "" {
					parts = append(parts, intlPart{Type: "literal", Value: " "})
				}
				parts = append(parts, intlPart{Type: "timeZoneName", Value: zone})
			}

			return parts
		}

		obj := call.This
		if obj == nil || obj == vm.GlobalObject() {
			obj = vm.NewObject()
			if dtfProto != nil {
				_ = obj.SetPrototype(dtfProto)
			}
		}

		_ = obj.Set("format", func(call goja.FunctionCall) goja.Value {
			t := extractTime(call.Argument(0))
			parts := buildParts(t)
			var sb strings.Builder
			for _, p := range parts {
				sb.WriteString(p.Value)
			}
			return vm.ToValue(sb.String())
		})

		_ = obj.Set("formatToParts", func(call goja.FunctionCall) goja.Value {
			t := extractTime(call.Argument(0))
			parts := buildParts(t)
			out := make([]map[string]string, len(parts))
			for i, p := range parts {
				out[i] = map[string]string{"type": p.Type, "value": p.Value}
			}
			return vm.ToValue(out)
		})

		_ = obj.Set("resolvedOptions", func(goja.FunctionCall) goja.Value {
			res := vm.NewObject()
			_ = res.Set("locale", localeStr)
			_ = res.Set("calendar", "gregory")
			_ = res.Set("numberingSystem", "latn")
			_ = res.Set("timeZone", tzName)
			if dateStyle != "" {
				_ = res.Set("dateStyle", dateStyle)
			}
			if timeStyle != "" {
				_ = res.Set("timeStyle", timeStyle)
			}
			if weekdayOpt != "" {
				_ = res.Set("weekday", weekdayOpt)
			}
			if eraOpt != "" {
				_ = res.Set("era", eraOpt)
			}
			if yearOpt != "" {
				_ = res.Set("year", yearOpt)
			}
			if monthOpt != "" {
				_ = res.Set("month", monthOpt)
			}
			if dayOpt != "" {
				_ = res.Set("day", dayOpt)
			}
			if hourOpt != "" {
				_ = res.Set("hour", hourOpt)
				_ = res.Set("hour12", use12Hour)
			}
			if minuteOpt != "" {
				_ = res.Set("minute", minuteOpt)
			}
			if secondOpt != "" {
				_ = res.Set("second", secondOpt)
			}
			if tzNameOpt != "" {
				_ = res.Set("timeZoneName", tzNameOpt)
			}
			return res
		})

		if obj != call.This {
			return obj
		}
		return nil
	})

	ctorObj := ctor.ToObject(vm)
	dtfProto = ctorObj.Get("prototype").ToObject(vm)
	_ = ctorObj.Set("supportedLocalesOf", makeSupportedLocalesOf(vm))
	_ = intlObj.Set("DateTimeFormat", ctor)
}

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
