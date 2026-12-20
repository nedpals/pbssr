package unicodeescaping

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/dop251/goja"
	"github.com/nedpals/playground/pbssr/runtime"
)

const (
	nativeHTMLGlobal      = "__PB_EXPERIMENT_NATIVE_ESCAPE_HTML__"
	nativeBootstrapGlobal = "__PB_EXPERIMENT_NATIVE_ESCAPE_BOOTSTRAP__"
	nativeIdentityGlobal  = "__PB_EXPERIMENT_NATIVE_IDENTITY__"
)

func gojaASCIIString(value string) goja.String {
	units := make([]uint16, len(value))
	for i := 0; i < len(value); i++ {
		units[i] = uint16(value[i])
	}
	return goja.StringFromUTF16(units)
}

var (
	htmlAmp      = gojaASCIIString("&amp;")
	htmlLT       = gojaASCIIString("&lt;")
	htmlGT       = gojaASCIIString("&gt;")
	htmlQuot     = gojaASCIIString("&quot;")
	htmlApos     = gojaASCIIString("&#39;")
	bootstrapLT  = gojaASCIIString(`\u003c`)
	bootstrapGT  = gojaASCIIString(`\u003e`)
	bootstrapAmp = gojaASCIIString(`\u0026`)
	bootstrapLS  = gojaASCIIString(`\u2028`)
	bootstrapPS  = gojaASCIIString(`\u2029`)
)

const escapeContextCheckStride = 4096

func checkHostContext(v *runtime.VM, vm *goja.Runtime) {
	if err := v.Context().Err(); err != nil {
		panic(vm.NewGoError(err))
	}
}

func hostEscapeString(v *runtime.VM, vm *goja.Runtime, call goja.FunctionCall, html bool) goja.Value {
	arg := call.Argument(0)
	s, ok := arg.(goja.String)
	if !ok {
		panic(vm.NewTypeError("unicodeescaping experiment: expected string"))
	}
	check := func() { checkHostContext(v, vm) }
	check()
	var out goja.String
	if html {
		out = nativeEscapeHTML(s, check)
	} else {
		out = nativeEscapeBootstrapJSON(s, check)
	}
	return out
}

// nativeEscapeHTML escapes an ECMAScript string by UTF-16 code unit, returning
// the original string unchanged when no escape is needed. It preserves astral
// pairs and lone surrogates because it never crosses a UTF-8 representation.
func nativeEscapeHTML(s goja.String, check func()) goja.String {
	n := s.Length()
	extra := 0
	hasUnicode := false
	for i := 0; i < n; i++ {
		c := s.CharAt(i)
		if c >= 0x80 {
			hasUnicode = true
		}
		switch c {
		case '&':
			extra += 4
		case '<', '>':
			extra += 3
		case '"':
			extra += 5
		case '\'':
			extra += 4
		}
		if check != nil && i%escapeContextCheckStride == escapeContextCheckStride-1 {
			check()
		}
	}
	if extra == 0 {
		return s
	}
	var sb goja.StringBuilder
	if hasUnicode {
		sb.LikelyUnicode(n + extra)
	} else {
		sb.Grow(n + extra)
	}
	start := 0
	for i := 0; i < n; i++ {
		if check != nil && i%escapeContextCheckStride == escapeContextCheckStride-1 {
			check()
		}
		c := s.CharAt(i)
		if c != '&' && c != '<' && c != '>' && c != '"' && c != '\'' {
			continue
		}
		if i > start {
			sb.WriteSubstring(s, start, i)
		}
		switch c {
		case '&':
			sb.WriteString(htmlAmp)
		case '<':
			sb.WriteString(htmlLT)
		case '>':
			sb.WriteString(htmlGT)
		case '"':
			sb.WriteString(htmlQuot)
		case '\'':
			sb.WriteString(htmlApos)
		}
		start = i + 1
	}
	if start < n {
		sb.WriteSubstring(s, start, n)
	}
	return sb.String()
}

// nativeEscapeBootstrapJSON escapes raw JSON text with the same five triggers
// as escapeRawBootstrapJson, preserving UTF-16 code units exactly.
func nativeEscapeBootstrapJSON(s goja.String, check func()) goja.String {
	n := s.Length()
	extra := 0
	hasUnicode := false
	for i := 0; i < n; i++ {
		c := s.CharAt(i)
		if c >= 0x80 {
			hasUnicode = true
		}
		switch c {
		case '<', '>', '&', '\u2028', '\u2029':
			extra += 5
		}
		if check != nil && i%escapeContextCheckStride == escapeContextCheckStride-1 {
			check()
		}
	}
	if extra == 0 {
		return s
	}
	var sb goja.StringBuilder
	if hasUnicode {
		sb.LikelyUnicode(n + extra)
	} else {
		sb.Grow(n + extra)
	}
	start := 0
	for i := 0; i < n; i++ {
		if check != nil && i%escapeContextCheckStride == escapeContextCheckStride-1 {
			check()
		}
		c := s.CharAt(i)
		if c != '<' && c != '>' && c != '&' && c != '\u2028' && c != '\u2029' {
			continue
		}
		if i > start {
			sb.WriteSubstring(s, start, i)
		}
		switch c {
		case '<':
			sb.WriteString(bootstrapLT)
		case '>':
			sb.WriteString(bootstrapGT)
		case '&':
			sb.WriteString(bootstrapAmp)
		case '\u2028':
			sb.WriteString(bootstrapLS)
		case '\u2029':
			sb.WriteString(bootstrapPS)
		}
		start = i + 1
	}
	if start < n {
		sb.WriteSubstring(s, start, n)
	}
	return sb.String()
}

// nativeEscapeModule is deliberately a test-only runtime.ModuleFunc. It binds
// private experiment globals on a VM and is not a production or public API.
func nativeEscapeModule() runtime.ModuleFunc {
	return runtime.ModuleFunc(func(v *runtime.VM) error {
		vm := v.Goja()
		if err := vm.Set(nativeHTMLGlobal, func(call goja.FunctionCall) goja.Value {
			return hostEscapeString(v, vm, call, true)
		}); err != nil {
			return err
		}
		if err := vm.Set(nativeBootstrapGlobal, func(call goja.FunctionCall) goja.Value {
			return hostEscapeString(v, vm, call, false)
		}); err != nil {
			return err
		}
		return vm.Set(nativeIdentityGlobal, func(call goja.FunctionCall) goja.Value {
			return call.Argument(0)
		})
	})
}

func referenceEscapeHTMLUnits(units []uint16) []uint16 {
	out := make([]uint16, 0, len(units))
	appendASCII := func(s string) {
		for i := 0; i < len(s); i++ {
			out = append(out, uint16(s[i]))
		}
	}
	for _, unit := range units {
		switch unit {
		case '&':
			appendASCII("&amp;")
		case '<':
			appendASCII("&lt;")
		case '>':
			appendASCII("&gt;")
		case '"':
			appendASCII("&quot;")
		case '\'':
			appendASCII("&#39;")
		default:
			out = append(out, unit)
		}
	}
	return out
}

func referenceEscapeBootstrapUnits(units []uint16) []uint16 {
	out := make([]uint16, 0, len(units))
	appendASCII := func(s string) {
		for i := 0; i < len(s); i++ {
			out = append(out, uint16(s[i]))
		}
	}
	for _, unit := range units {
		switch unit {
		case '<':
			appendASCII(`\u003c`)
		case '>':
			appendASCII(`\u003e`)
		case '&':
			appendASCII(`\u0026`)
		case '\u2028':
			appendASCII(`\u2028`)
		case '\u2029':
			appendASCII(`\u2029`)
		default:
			out = append(out, unit)
		}
	}
	return out
}

func unitsOfString(value string) []uint16 {
	out := make([]uint16, 0, len(value))
	for _, r := range value {
		if r > 0xFFFF {
			r -= 0x10000
			out = append(out, uint16(0xD800+(r>>10)), uint16(0xDC00+(r&0x3FF)))
		} else {
			out = append(out, uint16(r))
		}
	}
	return out
}

func intsToUnits(value []int) []uint16 {
	out := make([]uint16, len(value))
	for i, unit := range value {
		out[i] = uint16(unit)
	}
	return out
}

func equalUnits(a, b []uint16) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func seededAdversarialUnits() [][]uint16 {
	var out [][]uint16
	out = append(out,
		[]uint16{},
		unitsOfString("plain ascii"),
		unitsOfString(`&<>"'`),
		unitsOfString(`café 東京 😀 a\u0301`),
		[]uint16{0xD800},
		[]uint16{0xDC00},
		[]uint16{0xD83D, 0xDE00},
		[]uint16{0xDC00, 0xD800},
		[]uint16{0xD800, 'x', 0xDC00},
		[]uint16{0x22, 0xD800, '<', '/', 's', 'c', 'r', 'i', 'p', 't', '>', '&', 0x2028, 0xDC00, 0x22},
		[]uint16{'$', '&', '$', '\'', '$', '`', '$', '1'},
		[]uint16{'<', '!', '-', '-', ' ', '-', '-', '>'},
	)
	// Exercise the cancellation-check stride on a string longer than 4096
	// code units, with astral pairs and lone surrogates at the boundaries.
	long := make([]uint16, 5003)
	for i := 0; i < len(long); i++ {
		switch {
		case i == 4095:
			long[i] = 0xD800
		case i == 4096:
			long[i] = 0xDC00
		case i%17 == 3:
			long[i] = uint16(controlledSpecialCycle[(i/17)%len(controlledSpecialCycle)])
		case i%29 == 5 && i+1 < len(long):
			long[i] = 0xD83D
			long[i+1] = 0xDE00
			i++
		default:
			long[i] = uint16('a' + i%26)
		}
	}
	out = append(out, long)
	return out
}

func TestNativeEscapePrototypeCodeUnits(t *testing.T) {
	rt := newControlledRuntime(t, pooledExecution(), nativeEscapeModule())
	for _, kind := range []string{"html", "bootstrap"} {
		for _, units := range seededAdversarialUnits() {
			jsOut := callEntryInts(t, rt, "escapeCodeUnits", kind, units, "js")
			nativeOut := callEntryInts(t, rt, "escapeCodeUnits", kind, units, "native")
			want := referenceEscapeHTMLUnits(units)
			if kind == "bootstrap" {
				want = referenceEscapeBootstrapUnits(units)
			}
			if !equalUnits(intsToUnits(jsOut), want) {
				t.Fatalf("%s js output mismatch for %v", kind, units)
			}
			if !equalUnits(intsToUnits(nativeOut), want) {
				t.Fatalf("%s native output mismatch for %v\ngot  %v\nwant %v", kind, units, nativeOut, want)
			}
			if !equalUnits(intsToUnits(nativeOut), intsToUnits(jsOut)) {
				t.Fatalf("%s native differs from js for %v", kind, units)
			}
		}
	}
}

func TestNativeEscapePrototypeBootstrapSerialization(t *testing.T) {
	rt := newControlledRuntime(t, pooledExecution(), nativeEscapeModule())
	for _, units := range seededAdversarialUnits() {
		jsOut := callEntryInts(t, rt, "serializeBootstrapCodeUnits", units, "js")
		nativeOut := callEntryInts(t, rt, "serializeBootstrapCodeUnits", units, "native")
		if !equalUnits(intsToUnits(jsOut), intsToUnits(nativeOut)) {
			t.Fatalf("serializeBootstrap native differs from js for %v", units)
		}
		for _, unit := range nativeOut {
			switch unit {
			case '<', '>', '&', 0x2028, 0x2029:
				t.Fatalf("serialized bootstrap contains raw escape trigger U+%04X", unit)
			}
		}
	}
}

func TestNativeEscapePrototypeRenderedOutputMatchesJS(t *testing.T) {
	rt := newControlledRuntime(t, pooledExecution(), nativeEscapeModule())
	for _, tc := range controlledCases(t) {
		js := callRenderFull(t, rt, string(tc.Raw), "js")
		native := callRenderFull(t, rt, string(tc.Raw), "native")
		if js.HTML != native.HTML {
			t.Fatalf("%s html differs between js and native", tc.Name)
		}
		if native.Items != controlledItemCount {
			t.Fatalf("%s items = %d, want %d", tc.Name, native.Items, controlledItemCount)
		}
		if !strings.Contains(native.HTML, `<main data-total="1000"`) {
			t.Fatalf("%s missing main marker", tc.Name)
		}
		if strings.Count(native.HTML, `data-item-id="`) != controlledItemCount {
			t.Fatalf("%s item count in HTML = %d, want %d",
				tc.Name, strings.Count(native.HTML, `data-item-id="`), controlledItemCount)
		}
		bootstrap := extractBootstrapInner(t, native.HTML)
		if strings.ContainsAny(bootstrap, "<>&\u2028\u2029") {
			t.Fatalf("%s bootstrap contains unescaped trigger", tc.Name)
		}
	}

	// Small adversarial raw JSON: literal lone surrogates are generated by
	// JSON.parse from \\uD800 escapes, and output is compared as UTF-16 units so
	// lone surrogates are not replaced while crossing Go's UTF-8 boundary.
	adversarial := `{"generatedAt":"</script><!-- & \u2028 \u2029","total":1,"items":[{"id":1,"title":"<img src=x onerror=alert(1)> \ud800 東京 😀","category":"A&B \"C\" 'D'","price":19.5,"rating":4.5,"stock":3,"summary":"line\u2028para\u2029\u003c/script\u003e"}]}`
	jsUnits := callEntryInts(t, rt, "renderFullCodeUnits", adversarial, "js")
	nativeUnits := callEntryInts(t, rt, "renderFullCodeUnits", adversarial, "native")
	if !equalUnits(intsToUnits(jsUnits), intsToUnits(nativeUnits)) {
		t.Fatal("adversarial render output differs between js and native")
	}
	html := unitsToStringLossy(intsToUnits(nativeUnits))
	if strings.Count(html, "<script") != 1 || strings.Count(html, "</script>") != 1 {
		t.Fatalf("adversarial HTML script boundaries: <script=%d </script>=%d",
			strings.Count(html, "<script"), strings.Count(html, "</script>"))
	}
	if strings.Contains(html, "<img") {
		t.Fatal("adversarial HTML contains literal <img>")
	}
}

func unitsToStringLossy(units []uint16) string {
	var out strings.Builder
	for _, unit := range units {
		out.WriteRune(rune(unit))
	}
	return out.String()
}

func extractBootstrapInner(t testing.TB, html string) string {
	t.Helper()
	marker := `<script id="__PB_SSR_DATA__" type="application/json">`
	start := strings.Index(html, marker)
	if start < 0 {
		t.Fatal("missing bootstrap script")
	}
	start += len(marker)
	end := strings.Index(html[start:], "</script>")
	if end < 0 {
		t.Fatal("missing bootstrap closing tag")
	}
	return html[start : start+end]
}

func TestNativeEscapePrototypePortableFallback(t *testing.T) {
	rt := newControlledRuntime(t, pooledExecution())
	for _, kind := range []string{"html", "bootstrap"} {
		for _, units := range seededAdversarialUnits() {
			fallbackOut := callEntryInts(t, rt, "escapeCodeUnits", kind, units, "native")
			jsOut := callEntryInts(t, rt, "escapeCodeUnits", kind, units, "js")
			if !equalUnits(intsToUnits(fallbackOut), intsToUnits(jsOut)) {
				t.Fatalf("%s fallback differs from js for %v", kind, units)
			}
		}
	}
	tc := controlledCases(t)[0]
	fallback := callRenderFull(t, rt, string(tc.Raw), "native")
	js := callRenderFull(t, rt, string(tc.Raw), "js")
	if fallback.HTML != js.HTML {
		t.Fatal("fallback render output differs from js")
	}
}

func TestNativeEscapeUntouchedFastPathAllocations(t *testing.T) {
	shortASCII := goja.New().ToValue("plain clean ASCII text").(goja.String)
	shortUnicode := goja.StringFromUTF16(unitsOfString("café 東京 😀 clean"))
	longASCII := goja.New().ToValue(strings.Repeat("abcdefgh", 10)).(goja.String)
	longUnicode := goja.StringFromUTF16(unitsOfString(strings.Repeat("café 東京 😀 ", 20)))
	clean := []struct {
		name  string
		value goja.String
	}{
		{"short-ascii", shortASCII},
		{"short-unicode", shortUnicode},
		{"long-ascii", longASCII},
		{"long-unicode", longUnicode},
	}
	for _, tc := range clean {
		for _, kind := range []string{"html", "bootstrap"} {
			var got goja.String
			allocs := testing.AllocsPerRun(100, func() {
				if kind == "html" {
					got = nativeEscapeHTML(tc.value, nil)
				} else {
					got = nativeEscapeBootstrapJSON(tc.value, nil)
				}
			})
			if allocs != 0 {
				t.Fatalf("%s %s fast path allocations = %v, want 0", tc.name, kind, allocs)
			}
			if got.String() != tc.value.String() {
				t.Fatalf("%s %s fast path output changed", tc.name, kind)
			}
		}
	}
}

func TestNativeEscapePrototypeBoundaryAndCancellation(t *testing.T) {
	rt := newControlledRuntime(t, pooledExecution(), nativeEscapeModule())
	warmupRuntime(t, rt)

	pattern := "aé中😀&<>\"'\u2028\u2029"
	value := strings.Repeat(pattern, 2048)
	for _, kind := range []string{"html", "bootstrap"} {
		js := callEntryMap(t, rt, "measureBoundary", value, "js", kind)
		native := callEntryMap(t, rt, "measureBoundary", value, "native", kind)
		if js["outputUnits"] != native["outputUnits"] {
			t.Fatalf("%s boundary output units: js=%v native=%v", kind, js["outputUnits"], native["outputUnits"])
		}
	}

	// A render timeout must interrupt a long native escape scan rather than
	// waiting for the full string; the helper polls the run context at a fixed
	// code-unit stride. Prepare the JS-owned string in a separate run so the
	// timed run exercises the escape scan itself.
	if err := callEntry(context.Background(), rt, "prepareBoundaryInput",
		[]any{"&", 8 << 20}, nil); err != nil {
		t.Fatalf("prepare boundary input: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	start := time.Now()
	err := rt.Run(ctx, runtime.RunOptions{Timeout: 5 * time.Millisecond}, func(ctx context.Context, vm *runtime.VM) error {
		gojaVM := vm.Goja()
		_, err := vm.CallEntry(vm.Entry(), "measurePreparedBoundary",
			gojaVM.ToValue("native"), gojaVM.ToValue("html"))
		return err
	})
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("expected timeout error for long native escape")
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("timeout error = %v, want DeadlineExceeded", err)
	}
	if elapsed > time.Second {
		t.Fatalf("native timeout overshoot = %v, want <= 1s", elapsed)
	}
	if elapsed < 5*time.Millisecond {
		t.Fatalf("native timeout returned in %v, before the configured 5ms deadline", elapsed)
	}
	t.Logf("native 8MiB escape timeout elapsed=%v", elapsed)
}

func BenchmarkNativeEscapeCallOverhead(b *testing.B) {
	rt := newControlledRuntime(b, pooledExecution(), nativeEscapeModule())
	warmupRuntime(b, rt)
	const callsPerSample = 10000
	const value = "plain ascii text"
	for _, mode := range []string{"js", "native"} {
		for _, kind := range []string{"identity", "html", "bootstrap"} {
			b.Run(mode+"/"+kind, func(b *testing.B) {
				var out map[string]float64
				b.ReportAllocs()
				b.ResetTimer()
				for i := 0; i < b.N; i++ {
					if err := callEntry(context.Background(), rt, "measureCallOverhead",
						[]any{value, callsPerSample, mode, kind}, &out); err != nil {
						b.Fatal(err)
					}
				}
				b.StopTimer()
				nsPerCall := float64(b.Elapsed().Nanoseconds()) / (float64(b.N) * callsPerSample)
				b.ReportMetric(nsPerCall, "ns/call")
				b.ReportMetric(out["totalMs"]*1e6/callsPerSample, "js-ns/call")
			})
		}
	}
}
