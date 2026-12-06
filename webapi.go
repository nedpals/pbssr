package pbssr

import (
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/dop251/goja"
)

func installWebAPIs(vm *goja.Runtime, ctx *vmContext) error {
	installEnvironment(vm, ctx)
	installPerformanceAPI(vm, ctx)
	installLocation(vm, ctx)
	installTimers(vm, ctx)
	if err := installEncoding(vm); err != nil {
		return err
	}
	installCrypto(vm)
	installStorage(vm, ctx)
	installURLAPIs(vm)
	// Go-backed Intl must run before runWebAPIShims so shims/intl.js skips its JS fallback.
	installIntlAPI(vm)
	if err := runWebAPIShims(vm); err != nil {
		return fmt.Errorf("install JS web API shims: %w", err)
	}
	installFetchAPI(vm, ctx)
	installFormDataParser(vm)
	return nil
}

func installEnvironment(vm *goja.Runtime, ctx *vmContext) {
	global := vm.GlobalObject()
	_ = vm.Set("globalThis", global)
	_ = vm.Set("self", global)
	if ctx.exposeWindow {
		_ = vm.Set("window", global)
	}

	navObj := vm.NewObject()
	_ = navObj.Set("userAgent", "pbssr/goja")
	_ = navObj.Set("language", "en-US")
	_ = navObj.Set("languages", []string{"en-US"})
	_ = vm.Set("navigator", navObj)

	proc := vm.NewObject()
	env := vm.NewObject()
	_ = env.Set("NODE_ENV", "production")
	_ = proc.Set("env", env)
	_ = vm.Set("process", proc)

	consoleObj := vm.NewObject()
	for _, level := range []string{"log", "info", "warn", "error", "debug", "trace", "dir"} {
		lvl := level
		_ = consoleObj.Set(lvl, func(call goja.FunctionCall) goja.Value {
			if ctx.logger != nil {
				args := make([]any, len(call.Arguments))
				for i, a := range call.Arguments {
					args[i] = a.Export()
				}
				ctx.logger(lvl, args...)
			}
			return goja.Undefined()
		})
	}
	_ = vm.Set("console", consoleObj)
}

type perfEntry struct {
	Name      string
	EntryType string
	StartTime float64
	Duration  float64
}

func (e perfEntry) toMap() map[string]any {
	return map[string]any{
		"name":      e.Name,
		"entryType": e.EntryType,
		"startTime": e.StartTime,
		"duration":  e.Duration,
	}
}

func filterPerfEntries(entries []perfEntry, name string) []perfEntry {
	filtered := entries[:0]
	for _, e := range entries {
		if e.Name != name {
			filtered = append(filtered, e)
		}
	}
	return filtered
}

// installPerformanceAPI installs performance.now, timeOrigin, and User Timing
// (mark/measure/getEntries*/clear*). Marks and measures are capped at 256
// entries per VM to bound memory across long-lived isolates.
func installPerformanceAPI(vm *goja.Runtime, ctx *vmContext) {
	const maxPerfEntries = 256
	var perfMarks []perfEntry
	var perfMeasures []perfEntry

	perfNow := func() float64 {
		return float64(time.Since(ctx.start).Nanoseconds()) / 1e6
	}
	findMarkStart := func(name string) (float64, bool) {
		for i := len(perfMarks) - 1; i >= 0; i-- {
			if perfMarks[i].Name == name {
				return perfMarks[i].StartTime, true
			}
		}
		return 0, false
	}

	perfObj := vm.NewObject()
	_ = perfObj.Set("now", func(goja.FunctionCall) goja.Value {
		return vm.ToValue(perfNow())
	})
	_ = perfObj.Set("timeOrigin", float64(ctx.start.UnixNano())/1e6)
	_ = perfObj.Set("mark", func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) == 0 || goja.IsUndefined(call.Argument(0)) {
			panic(vm.NewTypeError("performance.mark: name is required"))
		}
		name := call.Argument(0).String()
		start := perfNow()
		if len(call.Arguments) > 1 && !goja.IsUndefined(call.Argument(1)) && !goja.IsNull(call.Argument(1)) {
			opts := call.Argument(1).ToObject(vm)
			if st := opts.Get("startTime"); st != nil && !goja.IsUndefined(st) {
				start = st.ToFloat()
			}
		}
		entry := perfEntry{Name: name, EntryType: "mark", StartTime: start, Duration: 0}
		perfMarks = append(perfMarks, entry)
		if len(perfMarks) > maxPerfEntries {
			perfMarks = perfMarks[len(perfMarks)-maxPerfEntries:]
		}
		return vm.ToValue(entry.toMap())
	})
	_ = perfObj.Set("measure", func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) == 0 || goja.IsUndefined(call.Argument(0)) {
			panic(vm.NewTypeError("performance.measure: name is required"))
		}
		name := call.Argument(0).String()
		startTime := 0.0
		endTime := perfNow()
		if len(call.Arguments) > 1 && !goja.IsUndefined(call.Argument(1)) && !goja.IsNull(call.Argument(1)) {
			markName := call.Argument(1).String()
			st, ok := findMarkStart(markName)
			if !ok {
				panic(vm.NewTypeError("performance.measure: mark %q does not exist", markName))
			}
			startTime = st
		}
		if len(call.Arguments) > 2 && !goja.IsUndefined(call.Argument(2)) && !goja.IsNull(call.Argument(2)) {
			markName := call.Argument(2).String()
			et, ok := findMarkStart(markName)
			if !ok {
				panic(vm.NewTypeError("performance.measure: mark %q does not exist", markName))
			}
			endTime = et
		}
		entry := perfEntry{Name: name, EntryType: "measure", StartTime: startTime, Duration: endTime - startTime}
		perfMeasures = append(perfMeasures, entry)
		if len(perfMeasures) > maxPerfEntries {
			perfMeasures = perfMeasures[len(perfMeasures)-maxPerfEntries:]
		}
		return vm.ToValue(entry.toMap())
	})
	_ = perfObj.Set("clearMarks", func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) == 0 || goja.IsUndefined(call.Argument(0)) {
			perfMarks = nil
			return goja.Undefined()
		}
		perfMarks = filterPerfEntries(perfMarks, call.Argument(0).String())
		return goja.Undefined()
	})
	_ = perfObj.Set("clearMeasures", func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) == 0 || goja.IsUndefined(call.Argument(0)) {
			perfMeasures = nil
			return goja.Undefined()
		}
		perfMeasures = filterPerfEntries(perfMeasures, call.Argument(0).String())
		return goja.Undefined()
	})
	_ = perfObj.Set("getEntriesByName", func(call goja.FunctionCall) goja.Value {
		name := call.Argument(0).String()
		filterType := ""
		if len(call.Arguments) > 1 && !goja.IsUndefined(call.Argument(1)) {
			filterType = call.Argument(1).String()
		}
		out := []map[string]any{}
		if filterType == "" || filterType == "mark" {
			for _, m := range perfMarks {
				if m.Name == name {
					out = append(out, m.toMap())
				}
			}
		}
		if filterType == "" || filterType == "measure" {
			for _, m := range perfMeasures {
				if m.Name == name {
					out = append(out, m.toMap())
				}
			}
		}
		return vm.ToValue(out)
	})
	_ = perfObj.Set("getEntriesByType", func(call goja.FunctionCall) goja.Value {
		entryType := call.Argument(0).String()
		out := []map[string]any{}
		switch entryType {
		case "mark":
			for _, m := range perfMarks {
				out = append(out, m.toMap())
			}
		case "measure":
			for _, m := range perfMeasures {
				out = append(out, m.toMap())
			}
		}
		return vm.ToValue(out)
	})
	_ = vm.Set("performance", perfObj)
}

func installLocation(vm *goja.Runtime, ctx *vmContext) {
	locObj := vm.NewObject()
	defLoc := func(name string, fn func(*url.URL) string) {
		_ = locObj.DefineAccessorProperty(name, vm.ToValue(func(goja.FunctionCall) goja.Value {
			return vm.ToValue(fn(ctx.location))
		}), nil, goja.FLAG_FALSE, goja.FLAG_TRUE)
	}
	defLoc("href", func(u *url.URL) string { return u.String() })
	defLoc("origin", func(u *url.URL) string { return u.Scheme + "://" + u.Host })
	defLoc("protocol", func(u *url.URL) string { return u.Scheme + ":" })
	defLoc("host", func(u *url.URL) string { return u.Host })
	defLoc("hostname", func(u *url.URL) string { return u.Hostname() })
	defLoc("port", func(u *url.URL) string { return u.Port() })
	defLoc("pathname", func(u *url.URL) string {
		if u.Path == "" {
			return "/"
		}
		return u.EscapedPath()
	})
	defLoc("search", func(u *url.URL) string {
		if u.RawQuery == "" {
			return ""
		}
		return "?" + u.RawQuery
	})
	defLoc("hash", func(u *url.URL) string {
		if u.Fragment == "" {
			return ""
		}
		return "#" + u.Fragment
	})
	_ = locObj.Set("toString", func(goja.FunctionCall) goja.Value {
		return vm.ToValue(ctx.location.String())
	})
	_ = vm.Set("location", locObj)
}

// installTimers registers non-blocking timer globals backed by per-render
// state on ctx (reset between renders). MessageChannel/MessagePort are
// installed by shims/events.js on top of setTimeout.
func installTimers(vm *goja.Runtime, ctx *vmContext) {
	setTimer := func(call goja.FunctionCall) goja.Value {
		fn, ok := goja.AssertFunction(call.Argument(0))
		if !ok {
			return vm.ToValue(0)
		}
		delay := int64(0)
		if len(call.Arguments) > 1 && !goja.IsUndefined(call.Argument(1)) {
			delay = call.Argument(1).ToInteger()
		}
		var args []goja.Value
		if len(call.Arguments) > 2 {
			args = append([]goja.Value(nil), call.Arguments[2:]...)
		}
		ctx.nextTimerID++
		id := ctx.nextTimerID
		ctx.timers[id] = timerEntry{fn: fn, args: args}
		if delay <= 0 {
			ctx.zeroTimers = append(ctx.zeroTimers, id)
		}
		return vm.ToValue(id)
	}
	clearTimer := func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) > 0 && !goja.IsUndefined(call.Argument(0)) {
			delete(ctx.timers, call.Argument(0).ToInteger())
		}
		return goja.Undefined()
	}
	setImmediate := func(call goja.FunctionCall) goja.Value {
		fn, ok := goja.AssertFunction(call.Argument(0))
		if !ok {
			return vm.ToValue(0)
		}
		var args []goja.Value
		if len(call.Arguments) > 1 {
			args = append([]goja.Value(nil), call.Arguments[1:]...)
		}
		ctx.nextTimerID++
		id := ctx.nextTimerID
		ctx.timers[id] = timerEntry{fn: fn, args: args}
		ctx.zeroTimers = append(ctx.zeroTimers, id)
		return vm.ToValue(id)
	}
	_ = vm.Set("setTimeout", setTimer)
	_ = vm.Set("clearTimeout", clearTimer)
	_ = vm.Set("setInterval", setTimer)
	_ = vm.Set("clearInterval", clearTimer)
	_ = vm.Set("setImmediate", setImmediate)
	_ = vm.Set("clearImmediate", clearTimer)
}

func installEncoding(vm *goja.Runtime) error {
	uint8Ctor, ok := goja.AssertConstructor(vm.Get("Uint8Array"))
	if !ok {
		return fmt.Errorf("Uint8Array constructor not found")
	}

	_ = vm.Set("TextEncoder", func(call goja.ConstructorCall) *goja.Object {
		obj := call.This
		_ = obj.Set("encoding", "utf-8")
		_ = obj.Set("encode", func(call goja.FunctionCall) goja.Value {
			var s string
			if len(call.Arguments) > 0 && !goja.IsUndefined(call.Argument(0)) {
				s = call.Argument(0).String()
			}
			ab := vm.NewArrayBuffer([]byte(s))
			arr, err := uint8Ctor(nil, vm.ToValue(ab))
			if err != nil {
				panic(err)
			}
			return arr
		})
		_ = obj.Set("encodeInto", func(call goja.FunctionCall) goja.Value {
			var s string
			if len(call.Arguments) > 0 && !goja.IsUndefined(call.Argument(0)) {
				s = call.Argument(0).String()
			}
			destBytes, err := extractBytes(vm, call.Argument(1))
			if err != nil {
				panic(vm.NewTypeError("TextEncoder.encodeInto: destination must be a Uint8Array"))
			}
			read := 0
			written := 0
			var buf [utf8.UTFMax]byte
			for i := 0; i < len(s); {
				r, size := utf8.DecodeRuneInString(s[i:])
				n := utf8.EncodeRune(buf[:], r)
				if written+n > len(destBytes) {
					break
				}
				copy(destBytes[written:], buf[:n])
				written += n
				if r > 0xFFFF {
					read += 2
				} else {
					read++
				}
				i += size
			}
			res := vm.NewObject()
			_ = res.Set("read", read)
			_ = res.Set("written", written)
			return res
		})
		return nil
	})

	_ = vm.Set("TextDecoder", newTextDecoderCtor(vm))

	_ = vm.Set("atob", func(call goja.FunctionCall) goja.Value {
		raw := stripASCIIWhitespace(call.Argument(0).String())
		b, err := base64.StdEncoding.DecodeString(raw)
		if err != nil {
			b, err = base64.RawStdEncoding.DecodeString(raw)
			if err != nil {
				panic(vm.NewTypeError("atob: invalid base64 string"))
			}
		}
		runes := make([]rune, len(b))
		for i, c := range b {
			runes[i] = rune(c)
		}
		return vm.ToValue(string(runes))
	})
	_ = vm.Set("btoa", func(call goja.FunctionCall) goja.Value {
		s := call.Argument(0).String()
		buf := make([]byte, 0, len(s))
		for _, r := range s {
			if r > 255 {
				panic(vm.NewTypeError("btoa: character out of Latin1 range"))
			}
			buf = append(buf, byte(r))
		}
		return vm.ToValue(base64.StdEncoding.EncodeToString(buf))
	})
	return nil
}

func newTextDecoderCtor(vm *goja.Runtime) func(goja.ConstructorCall) *goja.Object {
	return func(call goja.ConstructorCall) *goja.Object {
		label := "utf-8"
		if len(call.Arguments) > 0 && !goja.IsUndefined(call.Argument(0)) {
			label = strings.TrimSpace(strings.ToLower(call.Argument(0).String()))
		}
		var encoding string
		switch label {
		case "utf-8", "utf8", "unicode-1-1-utf-8":
			encoding = "utf-8"
		case "latin1", "iso-8859-1", "windows-1252", "ascii", "us-ascii":
			encoding = "windows-1252"
		default:
			errVal, err := vm.New(vm.Get("RangeError"), vm.ToValue(fmt.Sprintf("TextDecoder: unsupported encoding %q", label)))
			if err != nil {
				panic(vm.NewTypeError("TextDecoder: unsupported encoding %q", label))
			}
			panic(errVal)
		}

		fatal := false
		ignoreBOM := false
		if len(call.Arguments) > 1 && !goja.IsUndefined(call.Argument(1)) && !goja.IsNull(call.Argument(1)) {
			opts := call.Argument(1).ToObject(vm)
			if v := opts.Get("fatal"); v != nil && !goja.IsUndefined(v) {
				fatal = v.ToBoolean()
			}
			if v := opts.Get("ignoreBOM"); v != nil && !goja.IsUndefined(v) {
				ignoreBOM = v.ToBoolean()
			}
		}

		var pending []byte
		bomChecked := false

		obj := call.This
		_ = obj.Set("encoding", encoding)
		_ = obj.Set("fatal", fatal)
		_ = obj.Set("ignoreBOM", ignoreBOM)
		_ = obj.Set("decode", func(call goja.FunctionCall) goja.Value {
			var input []byte
			if len(call.Arguments) > 0 && !goja.IsUndefined(call.Argument(0)) && !goja.IsNull(call.Argument(0)) {
				b, err := extractBytes(vm, call.Argument(0))
				if err != nil {
					panic(vm.NewTypeError("TextDecoder.decode: %v", err))
				}
				input = b
			}
			streaming := false
			if len(call.Arguments) > 1 && !goja.IsUndefined(call.Argument(1)) && !goja.IsNull(call.Argument(1)) {
				opts := call.Argument(1).ToObject(vm)
				if v := opts.Get("stream"); v != nil && !goja.IsUndefined(v) {
					streaming = v.ToBoolean()
				}
			}

			if encoding != "utf-8" {
				runes := make([]rune, len(input))
				for i, c := range input {
					runes[i] = rune(c)
				}
				return vm.ToValue(string(runes))
			}

			buf := input
			if len(pending) > 0 {
				combined := make([]byte, len(pending)+len(input))
				copy(combined, pending)
				copy(combined[len(pending):], input)
				buf = combined
				pending = nil
			}

			if !bomChecked && !ignoreBOM {
				if len(buf) >= 3 {
					if buf[0] == 0xEF && buf[1] == 0xBB && buf[2] == 0xBF {
						buf = buf[3:]
					}
					bomChecked = true
				} else if streaming && len(buf) > 0 && isBOMPrefix(buf) {
					pending = append([]byte(nil), buf...)
					return vm.ToValue("")
				} else if !streaming || len(buf) > 0 {
					bomChecked = true
				}
			}

			var out strings.Builder
			out.Grow(len(buf))
			for i := 0; i < len(buf); {
				r, size := utf8.DecodeRune(buf[i:])
				if r == utf8.RuneError && size == 1 {
					if streaming && isIncompleteUTF8Prefix(buf[i:]) {
						pending = append([]byte(nil), buf[i:]...)
						break
					}
					if fatal {
						pending = nil
						bomChecked = false
						panic(vm.NewTypeError("TextDecoder.decode: invalid UTF-8 sequence"))
					}
					out.WriteRune('\uFFFD')
					i++
					continue
				}
				out.WriteRune(r)
				i += size
			}

			if !streaming {
				pending = nil
				bomChecked = false
			}
			return vm.ToValue(out.String())
		})
		return nil
	}
}

func installCrypto(vm *goja.Runtime) {
	cryptoObj := vm.NewObject()
	_ = cryptoObj.Set("randomUUID", func(goja.FunctionCall) goja.Value {
		var b [16]byte
		_, _ = rand.Read(b[:])
		b[6] = (b[6] & 0x0f) | 0x40
		b[8] = (b[8] & 0x3f) | 0x80
		return vm.ToValue(fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]))
	})
	_ = cryptoObj.Set("getRandomValues", func(call goja.FunctionCall) goja.Value {
		arg := call.Argument(0)
		b, err := extractBytes(vm, arg)
		if err != nil {
			panic(vm.NewTypeError("crypto.getRandomValues: %v", err))
		}
		if len(b) > 65536 {
			panic(vm.NewTypeError("crypto.getRandomValues: byteLength %d exceeds 65536", len(b)))
		}
		_, _ = rand.Read(b)
		return arg
	})
	installCryptoSubtle(vm, cryptoObj)
	_ = vm.Set("crypto", cryptoObj)
}

// installStorage registers ephemeral localStorage/sessionStorage backed by
// per-render maps on ctx (cleared between renders).
func installStorage(vm *goja.Runtime, ctx *vmContext) {
	makeStorage := func(store map[string]string) *goja.Object {
		s := vm.NewObject()
		_ = s.Set("getItem", func(call goja.FunctionCall) goja.Value {
			v, ok := store[call.Argument(0).String()]
			if !ok {
				return goja.Null()
			}
			return vm.ToValue(v)
		})
		_ = s.Set("setItem", func(call goja.FunctionCall) goja.Value {
			store[call.Argument(0).String()] = call.Argument(1).String()
			return goja.Undefined()
		})
		_ = s.Set("removeItem", func(call goja.FunctionCall) goja.Value {
			delete(store, call.Argument(0).String())
			return goja.Undefined()
		})
		_ = s.Set("clear", func(goja.FunctionCall) goja.Value {
			clear(store)
			return goja.Undefined()
		})
		_ = s.Set("key", func(call goja.FunctionCall) goja.Value {
			idx := int(call.Argument(0).ToInteger())
			if idx < 0 || idx >= len(store) {
				return goja.Null()
			}
			keys := make([]string, 0, len(store))
			for k := range store {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			return vm.ToValue(keys[idx])
		})
		_ = s.DefineAccessorProperty("length", vm.ToValue(func(goja.FunctionCall) goja.Value {
			return vm.ToValue(len(store))
		}), nil, goja.FLAG_FALSE, goja.FLAG_TRUE)
		return s
	}
	_ = vm.Set("localStorage", makeStorage(ctx.localStorage))
	_ = vm.Set("sessionStorage", makeStorage(ctx.sessionStorage))
}

func isBOMPrefix(b []byte) bool {
	if len(b) == 1 {
		return b[0] == 0xEF
	}
	if len(b) == 2 {
		return b[0] == 0xEF && b[1] == 0xBB
	}
	return false
}

// isIncompleteUTF8Prefix reports whether b (length 1..3) is a valid prefix of a multi-byte UTF-8 sequence.
func isIncompleteUTF8Prefix(b []byte) bool {
	if len(b) == 0 || len(b) >= 4 {
		return false
	}
	b0 := b[0]
	var expected int
	switch {
	case b0 >= 0xC2 && b0 <= 0xDF:
		expected = 2
	case b0 >= 0xE0 && b0 <= 0xEF:
		expected = 3
	case b0 >= 0xF0 && b0 <= 0xF4:
		expected = 4
	default:
		return false
	}
	if len(b) >= expected {
		return false
	}
	for i := 1; i < len(b); i++ {
		if b[i]&0xC0 != 0x80 {
			return false
		}
		if i == 1 {
			if b0 == 0xE0 && b[1] < 0xA0 {
				return false
			}
			if b0 == 0xED && b[1] > 0x9F {
				return false
			}
			if b0 == 0xF0 && b[1] < 0x90 {
				return false
			}
			if b0 == 0xF4 && b[1] > 0x8F {
				return false
			}
		}
	}
	return true
}

func stripASCIIWhitespace(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case ' ', '\t', '\n', '\f', '\r':
			continue
		default:
			b.WriteByte(s[i])
		}
	}
	return b.String()
}
