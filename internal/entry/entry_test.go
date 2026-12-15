package entry

import (
	"strings"
	"testing"

	"github.com/dop251/goja"
)

func evalObject(t *testing.T, expr string) *goja.Object {
	t.Helper()
	vm := goja.New()
	val, err := vm.RunString("(" + expr + ")")
	if err != nil {
		t.Fatalf("eval %s: %v", expr, err)
	}
	return val.ToObject(vm)
}

func TestResolve(t *testing.T) {
	if _, _, err := Resolve(nil, "fetch"); err == nil || !strings.Contains(err.Error(), "nil") {
		t.Fatalf("nil entry: %v", err)
	}
	if _, _, err := Resolve(evalObject(t, `{}`)); err == nil || !strings.Contains(err.Error(), "empty") {
		t.Fatalf("empty methods: %v", err)
	}

	for _, tc := range []struct {
		name    string
		expr    string
		methods []string
		want    string
	}{
		{"entry fn", `function() { return "entry"; }`, []string{"", "fetch"}, "entry"},
		{"default fn", `{ default: function() { return "default"; } }`, []string{"", "fetch"}, "default"},
		{"default method", `{ default: { tag: "def", fetch() { return this.tag; } } }`, []string{"", "fetch"}, "def"},
		{"named method", `{ tag: "root", fetch() { return this.tag; } }`, []string{"", "fetch"}, "root"},
		{"fallback from non-callable default.fetch", `{ default: { fetch: 1 }, tag: "root", fetch() { return this.tag; } }`, []string{"", "fetch"}, "root"},
		{"default fn beats fetch", `{ default: function() { return "fn"; }, fetch() { return "method"; } }`, []string{"", "fetch"}, "fn"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			obj := evalObject(t, tc.expr)
			fn, thisObj, err := Resolve(obj, tc.methods...)
			if err != nil {
				t.Fatalf("Resolve(%s): %v", tc.expr, err)
			}
			got, err := fn(thisObj)
			if err != nil || got.String() != tc.want {
				t.Fatalf("call = %v %v, want %q", got, err, tc.want)
			}
		})
	}

	for _, tc := range []struct {
		name    string
		expr    string
		methods []string
		wantErr string
	}{
		{"missing single", `{}`, []string{"render"}, `entry "render" is not a function`},
		{"missing default fn", `{}`, []string{""}, `entry is not a function`},
		{"missing alternatives", `{ default: { fetch: false } }`, []string{"", "fetch"}, `expected a default function or a "fetch" method`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, err := Resolve(evalObject(t, tc.expr), tc.methods...); err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("Resolve(%s) = %v, want %q", tc.expr, err, tc.wantErr)
			}
		})
	}
}

func TestCheckOptional(t *testing.T) {
	for _, tc := range []struct {
		name    string
		expr    string
		wantErr bool
	}{
		{"absent root", `{ render() {} }`, false},
		{"absent default", `{ default: { render() {} } }`, false},
		{"callable root", `{ render() {}, list() {} }`, false},
		{"callable default", `{ default: { render() {}, list() {} } }`, false},
		{"non-callable default overridden by root", `{ default: { list: false }, list() {} }`, false},
		{"non-callable root", `{ render() {}, list: 1 }`, true},
		{"non-callable default", `{ default: { render() {}, list: false } }`, true},
		{"explicit undefined root", `{ render() {}, list: undefined }`, true},
		{"explicit null default", `{ default: { render() {}, list: null } }`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := CheckOptional(evalObject(t, tc.expr), "list")
			if (err != nil) != tc.wantErr {
				t.Fatalf("CheckOptional(%s) = %v, wantErr=%v", tc.expr, err, tc.wantErr)
			}
		})
	}
}
