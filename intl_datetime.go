package pbssr

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/dop251/goja"
	"golang.org/x/text/language"
)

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
