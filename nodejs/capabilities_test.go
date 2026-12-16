package nodejs_test

import (
	"context"
	"errors"
	"testing"

	"github.com/nedpals/playground/pbssr"
	"github.com/nedpals/playground/pbssr/nodejs"
	"github.com/nedpals/playground/pbssr/runtime"
)

func TestNodeJSCapabilityDeclarations(t *testing.T) {
	const bundle = `globalThis.__PB_SSR__ = { fetch() { return new Response("ok"); } };`

	defaultRenderer := pbssr.New(pbssr.Config{
		Runtime: runtime.Config{
			Bundle:  runtime.BundleBytes("node-cap.cjs", []byte(bundle)),
			Modules: []runtime.Module{nodejs.New(nodejs.Options{})},
		},
	})
	defer defaultRenderer.Close()
	if err := defaultRenderer.Validate(t.Context()); err != nil {
		t.Fatalf("default nodejs Validate: %v", err)
	}
	report := defaultRenderer.Capabilities()
	for _, id := range []string{"node.require", "node.buffer", "node.util", "node.url", "node.console"} {
		if got := report.Probe(id); got.Status != pbssr.CapabilityPartial {
			t.Fatalf("default Probe(%q) = %+v, want partial", id, got)
		}
	}
	if got := report.Probe("node.url.global"); got.Status != pbssr.CapabilityUnsupported {
		t.Fatalf("default node.url.global = %+v, want unsupported", got)
	}
	if got := report.Probe("node.async_local_storage.run"); got.Status != pbssr.CapabilityUnsupported {
		t.Fatalf("default async local storage = %+v, want unsupported", got)
	}
	// Installing nodejs must not grant request authority or claim full Node.
	if got := report.Probe("node.async_hooks"); got.Status != pbssr.CapabilityUnsupported {
		t.Fatalf("node.async_hooks = %+v, must remain unsupported", got)
	}
	if got := report.Probe("web.fetch.inprocess"); got.Status != pbssr.CapabilityUnsupported {
		t.Fatalf("nodejs metadata must not grant fetch authority: %+v", got)
	}

	options := nodejs.Options{
		EnableGlobalURL:         true,
		EnableConsole:           true,
		EnableAsyncLocalStorage: true,
	}
	// Configured intentional core replacements declare GlobalOverrides and pass
	// the runtime collision policy; optional capability entries appear.
	enabledRenderer := pbssr.New(pbssr.Config{
		Runtime: runtime.Config{
			Bundle:  runtime.BundleBytes("node-cap-enabled.cjs", []byte(bundle)),
			Modules: []runtime.Module{nodejs.New(options)},
		},
	})
	defer enabledRenderer.Close()
	if err := enabledRenderer.Validate(t.Context()); err != nil {
		t.Fatalf("enabled nodejs Validate: %v", err)
	}
	enabledReport := enabledRenderer.Capabilities()
	if got := enabledReport.Probe("node.url.global"); got.Status != pbssr.CapabilityPartial {
		t.Fatalf("enabled node.url.global = %+v, want partial", got)
	}
	if got := enabledReport.Probe("node.async_local_storage.run"); got.Status != pbssr.CapabilityPartial {
		t.Fatalf("enabled async local storage = %+v, want partial", got)
	}
	if got := enabledReport.Probe("node.async_hooks"); got.Status != pbssr.CapabilityUnsupported {
		t.Fatalf("enabled node.async_hooks = %+v, must remain unsupported", got)
	}

	// Nodejs GlobalOverrides only declare configured replacements.
	if got := nodejs.New(nodejs.Options{}).(runtime.GlobalOverrideProvider).GlobalOverrides(); len(got) != 0 {
		t.Fatalf("default nodejs global overrides = %v, want none", got)
	}
	if got := nodejs.New(options).(runtime.GlobalOverrideProvider).GlobalOverrides(); len(got) != 3 {
		t.Fatalf("configured nodejs global overrides = %v, want URL, URLSearchParams, console", got)
	}

	// Verify the configured require('node:async_hooks') subset actually runs and
	// does not expose the full async_hooks surface.
	rt := runtime.New(runtime.Config{
		Bundle: runtime.BundleBytes("node-als.cjs", []byte(`
			globalThis.__PB_SSR__ = {
				check() {
					const { AsyncLocalStorage } = require('node:async_hooks');
					const als = new AsyncLocalStorage();
					return als.run('store', () => als.getStore()) + '|' + String(typeof require('node:async_hooks').createHook);
				},
			};`)),
		Modules: []runtime.Module{nodejs.New(options)},
	})
	defer rt.Close()
	got, err := runtime.Call[string](rt, context.Background(), "check")
	if err != nil || got != "store|undefined" {
		t.Fatalf("node:async_hooks subset = %q, %v; want store|undefined", got, err)
	}

	// Configured module overrides an intentional core replacement; unconfigured
	// overwrites still fail fast in the runtime.
	conflict := pbssr.New(pbssr.Config{
		Runtime: runtime.Config{
			Bundle: runtime.BundleBytes("node-conflict.cjs", []byte(bundle)),
			Modules: []runtime.Module{
				nodejs.New(nodejs.Options{}),
				runtime.ModuleFunc(func(v *runtime.VM) error {
					return v.Goja().Set("console", 123)
				}),
			},
		},
	})
	defer conflict.Close()
	if err := conflict.Validate(t.Context()); !errors.Is(err, runtime.ErrGlobalConflict) {
		t.Fatalf("conflicting console override = %v, want ErrGlobalConflict", err)
	}
	if _, ok := nodejs.New(nodejs.Options{}).(runtime.CapabilityProvider); !ok {
		t.Fatal("nodejs module must implement runtime.CapabilityProvider")
	}
	if _, ok := nodejs.New(nodejs.Options{}).(runtime.GlobalOverrideProvider); !ok {
		t.Fatal("nodejs module must implement runtime.GlobalOverrideProvider")
	}
}
