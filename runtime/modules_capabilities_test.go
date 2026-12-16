package runtime_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/dop251/goja"
	"github.com/nedpals/playground/pbssr/runtime"
)

type declarativeModule struct {
	caps []runtime.Capability
	init func(*runtime.VM) error
}

func (m declarativeModule) InitVM(v *runtime.VM) error {
	if m.init != nil {
		return m.init(v)
	}
	return nil
}

func (m declarativeModule) Capabilities() []runtime.Capability {
	return append([]runtime.Capability(nil), m.caps...)
}

func TestModuleCapabilityDeclarationValidation(t *testing.T) {
	valid := runtime.Capability{ID: "custom.widget", Status: runtime.CapabilityPartial, Notes: "narrow extension subset"}
	caps, err := runtime.ModuleCapabilities([]runtime.Module{
		nil,
		declarativeModule{caps: []runtime.Capability{valid}},
		declarativeModule{caps: []runtime.Capability{valid}}, // identical duplicate deduplicates
	})
	if err != nil || len(caps) != 1 || caps[0] != valid {
		t.Fatalf("ModuleCapabilities valid = %+v, %v", caps, err)
	}

	for _, tc := range []struct {
		name string
		caps []runtime.Capability
		want error
	}{
		{"empty ID", []runtime.Capability{{ID: "", Status: runtime.CapabilitySupported}}, runtime.ErrInvalidCapability},
		{"malformed ID", []runtime.Capability{{ID: "Bad ID", Status: runtime.CapabilitySupported}}, runtime.ErrInvalidCapability},
		{"reserved suffix", []runtime.Capability{{ID: "custom.widget.partial", Status: runtime.CapabilityPartial}}, runtime.ErrInvalidCapability},
		{"invalid status", []runtime.Capability{{ID: "custom.widget", Status: "maybe"}}, runtime.ErrInvalidCapability},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := runtime.ModuleCapabilities([]runtime.Module{declarativeModule{caps: tc.caps}})
			if !errors.Is(err, tc.want) || !errors.Is(err, runtime.ErrInvalidConfig) {
				t.Fatalf("ModuleCapabilities = %v, want %v + ErrInvalidConfig", err, tc.want)
			}
		})
	}

	_, err = runtime.ModuleCapabilities([]runtime.Module{
		declarativeModule{caps: []runtime.Capability{{ID: "custom.widget", Status: runtime.CapabilitySupported, Notes: "a"}}},
		declarativeModule{caps: []runtime.Capability{{ID: "custom.widget", Status: runtime.CapabilityPartial, Notes: "a"}}},
	})
	if !errors.Is(err, runtime.ErrCapabilityConflict) || !errors.Is(err, runtime.ErrInvalidConfig) || !strings.Contains(err.Error(), "custom.widget") {
		t.Fatalf("conflicting status = %v, want ErrCapabilityConflict + ErrInvalidConfig", err)
	}
	_, err = runtime.ModuleCapabilities([]runtime.Module{
		declarativeModule{caps: []runtime.Capability{{ID: "custom.widget", Status: runtime.CapabilityPartial, Notes: "a"}}},
		declarativeModule{caps: []runtime.Capability{{ID: "custom.widget", Status: runtime.CapabilityPartial, Notes: "b"}}},
	})
	if !errors.Is(err, runtime.ErrCapabilityConflict) {
		t.Fatalf("conflicting notes = %v, want ErrCapabilityConflict", err)
	}

	rt := runtime.New(runtime.Config{
		Bundle:  runtime.BundleBytes("cap.cjs", []byte(`globalThis.__PB_SSR__ = {};`)),
		Modules: []runtime.Module{declarativeModule{caps: []runtime.Capability{{ID: "", Status: runtime.CapabilitySupported}}}},
	})
	defer rt.Close()
	if err := rt.Validate(context.Background()); !errors.Is(err, runtime.ErrInvalidConfig) {
		t.Fatalf("Validate with invalid capability = %v, want ErrInvalidConfig", err)
	}
}

type overrideModule struct {
	overrides []string
	init      func(*runtime.VM) error
}

func (m overrideModule) InitVM(v *runtime.VM) error {
	if m.init != nil {
		return m.init(v)
	}
	return nil
}

func (m overrideModule) GlobalOverrides() []string {
	return append([]string(nil), m.overrides...)
}

func TestModuleGlobalRegistrationCollisionPolicy(t *testing.T) {
	bundle := runtime.BundleBytes("globals.cjs", []byte(`globalThis.__PB_SSR__ = { ok() { return true; } };`))

	// Distinct module globals succeed.
	rt := runtime.New(runtime.Config{
		Bundle: bundle,
		Modules: []runtime.Module{
			runtime.ModuleFunc(func(v *runtime.VM) error { return v.Goja().Set("customA", 1) }),
			runtime.ModuleFunc(func(v *runtime.VM) error { return v.Goja().Set("customB", 2) }),
		},
	})
	if err := rt.Validate(t.Context()); err != nil {
		t.Fatalf("distinct globals failed: %v", err)
	}
	_ = rt.Shutdown(t.Context())

	// Duplicate/conflicting global registrations fail fast on the second module
	// instead of silently last-writer-wins.
	conflict := runtime.New(runtime.Config{
		Bundle: bundle,
		Modules: []runtime.Module{
			runtime.ModuleFunc(func(v *runtime.VM) error {
				v.OnDispose(func() {})
				return v.Goja().Set("customDup", "first")
			}),
			runtime.ModuleFunc(func(v *runtime.VM) error {
				return v.Goja().Set("customDup", "second")
			}),
		},
	})
	err := conflict.Validate(t.Context())
	if !errors.Is(err, runtime.ErrGlobalConflict) || !strings.Contains(err.Error(), "customDup") {
		t.Fatalf("duplicate global = %v, want ErrGlobalConflict", err)
	}
	if conflict.Stats().IdleVMs != 0 || conflict.Stats().VMCreations != 0 {
		t.Fatalf("failed init published VM: %+v", conflict.Stats())
	}
	_ = conflict.Shutdown(t.Context())

	// Overwriting a core global without opting in fails.
	core := runtime.New(runtime.Config{
		Bundle: bundle,
		Modules: []runtime.Module{
			runtime.ModuleFunc(func(v *runtime.VM) error {
				return v.Goja().Set("URL", func(goja.FunctionCall) goja.Value { return goja.Undefined() })
			}),
		},
	})
	if err := core.Validate(t.Context()); !errors.Is(err, runtime.ErrGlobalConflict) || !strings.Contains(err.Error(), "URL") {
		t.Fatalf("core override without declaration = %v, want ErrGlobalConflict", err)
	}
	_ = core.Shutdown(t.Context())

	// Explicit GlobalOverrides opts into intentional core replacement.
	allowed := runtime.New(runtime.Config{
		Bundle: bundle,
		Modules: []runtime.Module{
			overrideModule{
				overrides: []string{"URL"},
				init: func(v *runtime.VM) error {
					return v.Goja().Set("URL", func(goja.FunctionCall) goja.Value { return goja.Undefined() })
				},
			},
		},
	})
	if err := allowed.Validate(t.Context()); err != nil {
		t.Fatalf("declared core override failed: %v", err)
	}
	_ = allowed.Shutdown(t.Context())

	// Override declarations must reference existing core globals.
	invalid := runtime.New(runtime.Config{
		Bundle:  bundle,
		Modules: []runtime.Module{overrideModule{overrides: []string{"NotACoreGlobal"}}},
	})
	if err := invalid.Validate(t.Context()); !errors.Is(err, runtime.ErrInvalidGlobalOverride) {
		t.Fatalf("unknown override = %v, want ErrInvalidGlobalOverride", err)
	}
	_ = invalid.Shutdown(t.Context())

	// Removing another module's or core global without declaration conflicts.
	removed := runtime.New(runtime.Config{
		Bundle: bundle,
		Modules: []runtime.Module{
			runtime.ModuleFunc(func(v *runtime.VM) error { return v.Goja().Set("customOwned", 1) }),
			runtime.ModuleFunc(func(v *runtime.VM) error {
				global := v.Goja().GlobalObject()
				_ = global.Delete("customOwned")
				return nil
			}),
		},
	})
	if err := removed.Validate(t.Context()); !errors.Is(err, runtime.ErrGlobalConflict) {
		t.Fatalf("module removal = %v, want ErrGlobalConflict", err)
	}
	_ = removed.Shutdown(t.Context())
}
