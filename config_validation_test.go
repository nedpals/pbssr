package pbssr_test

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/fstest"
	"time"

	"github.com/nedpals/playground/pbssr"
	"github.com/nedpals/playground/pbssr/asynccontext"
	"github.com/nedpals/playground/pbssr/fetch"
	pbruntime "github.com/nedpals/playground/pbssr/runtime"
)

func TestRootConfigValidationUniformLimits(t *testing.T) {
	valid := pbssr.Config{
		Runtime: pbruntime.Config{
			RenderTimeout:  pbruntime.NoTimeout,
			MaxConcurrent:  pbruntime.Unlimited,
			AcquireTimeout: pbruntime.FailFast,
			Execution: pbruntime.PoolConfig{MaxRunsPerVM: pbruntime.Unlimited,
				MaxIdleTime: pbruntime.NoTimeout},
		},
		Fetch: fetch.Config{
			MaxFetchCount:         pbruntime.Unlimited,
			MaxConcurrentFetches:  pbruntime.Unlimited,
			MaxTotalFetchBytes:    pbruntime.Unlimited,
			MaxFetchResponseBytes: pbruntime.Unlimited,
			MaxRequestBodyBytes:   pbruntime.Unlimited,
		},
		MaxRequestBodyBytes:    pbruntime.Unlimited,
		MaxRequestHeaderBytes:  pbruntime.Unlimited,
		MaxResponseBodyBytes:   pbruntime.Unlimited,
		MaxResponseHeaderBytes: pbruntime.Unlimited,
	}
	if err := valid.ValidateConfig(); err != nil {
		t.Fatalf("documented sentinels must validate: %v", err)
	}

	for _, tc := range []struct {
		name string
		cfg  pbssr.Config
	}{
		{"HTTP body negative", pbssr.Config{MaxRequestBodyBytes: -2}},
		{"HTTP header negative", pbssr.Config{MaxRequestHeaderBytes: -2}},
		{"HTTP response body negative", pbssr.Config{MaxResponseBodyBytes: -2}},
		{"HTTP response header negative", pbssr.Config{MaxResponseHeaderBytes: -2}},
		{"runtime negative", pbssr.Config{Runtime: pbruntime.Config{MaxPendingAsync: -2}}},
		{"fetch negative", pbssr.Config{Fetch: fetch.Config{MaxFetchCount: -2}}},
		{"fetch bytes below sentinel", pbssr.Config{Fetch: fetch.Config{MaxTotalFetchBytes: -3}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.cfg.ValidateConfig()
			if !errors.Is(err, pbssr.ErrInvalidConfig) {
				t.Fatalf("ValidateConfig = %v, want ErrInvalidConfig", err)
			}
		})
	}

	// Renderer/entry points report captured configuration errors cleanly.
	invalid := pbssr.New(pbssr.Config{
		Runtime: pbruntime.Config{
			Bundle: pbruntime.BundleBytes("invalid-config.cjs", []byte(`globalThis.__PB_SSR__ = { fetch() { return new Response("ok"); } };`)),
		},
		MaxRequestBodyBytes: -2,
	})
	defer invalid.Close()
	if err := invalid.ValidateConfig(); !errors.Is(err, pbssr.ErrInvalidConfig) {
		t.Fatalf("Renderer.ValidateConfig = %v", err)
	}
	if err := invalid.Validate(t.Context()); !errors.Is(err, pbssr.ErrInvalidConfig) {
		t.Fatalf("Validate = %v", err)
	}
	if err := invalid.Warmup(t.Context(), 1); !errors.Is(err, pbssr.ErrInvalidConfig) {
		t.Fatalf("Warmup = %v", err)
	}
	req := httptest.NewRequest(http.MethodGet, "https://app.example/", nil)
	if _, err := invalid.Fetch(req, pbssr.FetchOptions{}); !errors.Is(err, pbssr.ErrInvalidConfig) {
		t.Fatalf("Fetch = %v", err)
	}
	if err := invalid.ServeFetch(httptest.NewRecorder(), req, pbssr.FetchOptions{}); !errors.Is(err, pbssr.ErrInvalidConfig) {
		t.Fatalf("ServeFetch = %v", err)
	}
}

func TestSiteConfigValidationAcquireTimeoutAndWarmupEffective(t *testing.T) {
	if err := (pbssr.SiteConfig{Renderer: pbssr.Config{Execution: pbssr.PoolConfig{Warmup: -1}}}).ValidateConfig(); !errors.Is(err, pbssr.ErrInvalidConfig) {
		t.Fatalf("negative Warmup = %v, want ErrInvalidConfig", err)
	}
	if err := (pbssr.SiteConfig{Renderer: pbssr.Config{Runtime: pbruntime.Config{AcquireTimeout: -2}}}).ValidateConfig(); !errors.Is(err, pbssr.ErrInvalidConfig) {
		t.Fatalf("AcquireTimeout -2 = %v, want ErrInvalidConfig", err)
	}
	if err := (pbssr.SiteConfig{Cache: &pbssr.CacheConfig{TTL: -1}}).ValidateConfig(); !errors.Is(err, pbssr.ErrInvalidConfig) {
		t.Fatalf("negative Cache.TTL = %v, want ErrInvalidConfig", err)
	}

	files := fstest.MapFS{
		"index.html":                  {Data: []byte("<html><!--ssr--></html>")},
		"server/ssr/entry-server.cjs": {Data: []byte(`globalThis.__PB_SSR__ = { fetch() { return new Response("ok"); } };`)},
	}
	site, err := pbssr.NewSite(pbssr.SiteConfig{
		PublicFS: files,

		Renderer: pbssr.Config{Execution: pbssr.PoolConfig{Warmup: 2}, Runtime: pbruntime.Config{AcquireTimeout: pbruntime.FailFast}},
	})
	if err != nil {
		t.Fatalf("NewSite: %v", err)
	}
	t.Cleanup(func() { _ = site.Close() })
	eff := site.Renderer().EffectiveConfig()
	if eff.Runtime.Execution.Pool.Warmup != 2 {
		t.Fatalf("EffectiveConfig Warmup = %d, want 2", eff.Runtime.Execution.Pool.Warmup)
	}
	if eff.Runtime.AcquireTimeout != pbruntime.FailFast {
		t.Fatalf("EffectiveConfig AcquireTimeout = %v, want FailFast", eff.Runtime.AcquireTimeout)
	}

	defaultSite, err := pbssr.NewSite(pbssr.SiteConfig{PublicFS: files})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = defaultSite.Close() })
	if got := defaultSite.Renderer().EffectiveConfig().Runtime.AcquireTimeout; got != 2*time.Second {
		t.Fatalf("Site default AcquireTimeout = %v, want 2s", got)
	}
	if got := defaultSite.Renderer().EffectiveConfig().Runtime.Execution.Pool.Warmup; got != 0 {
		t.Fatalf("Site default Warmup = %d, want 0", got)
	}
	standalone := pbssr.New(pbssr.Config{})
	t.Cleanup(func() { _ = standalone.Close() })
	if got := standalone.EffectiveConfig().Runtime.AcquireTimeout; got != 0 {
		t.Fatalf("standalone AcquireTimeout = %v, want 0 (fail-fast)", got)
	}

	// NewSite rejects invalid configuration before touching PublicDir.
	if _, err := pbssr.NewSite(pbssr.SiteConfig{Renderer: pbssr.Config{Execution: pbssr.PoolConfig{Warmup: -1}}}); !errors.Is(err, pbssr.ErrInvalidConfig) {
		t.Fatalf("NewSite negative Warmup = %v, want ErrInvalidConfig", err)
	}
	if _, err := pbssr.NewSite(pbssr.SiteConfig{Renderer: pbssr.Config{Runtime: pbruntime.Config{AcquireTimeout: -2}}}); !errors.Is(err, pbssr.ErrInvalidConfig) {
		t.Fatalf("NewSite AcquireTimeout -2 = %v, want ErrInvalidConfig", err)
	}
}

func TestCacheConfigValidation(t *testing.T) {
	r := pbssr.New(pbssr.Config{
		Runtime: pbruntime.Config{
			Bundle: pbruntime.BundleBytes("cache-config.cjs", []byte(`globalThis.__PB_SSR__ = { fetch() { return new Response("ok"); } };`)),
		},
	})
	defer r.Close()
	bad := pbssr.NewResponseCache(r, pbssr.CacheConfig{TTL: -1})
	if bad == nil {
		t.Fatal("NewResponseCache returned nil")
	}
	if _, _, err := bad.FetchWithStatus(httptest.NewRequest(http.MethodGet, "/", nil), pbssr.FetchOptions{}); !errors.Is(err, pbssr.ErrInvalidConfig) {
		t.Fatalf("invalid cache Fetch = %v, want ErrInvalidConfig", err)
	}
	if err := bad.Shutdown(t.Context()); !errors.Is(err, pbssr.ErrInvalidConfig) {
		t.Fatalf("invalid cache Shutdown = %v, want ErrInvalidConfig", err)
	}
}

type capabilityModule struct {
	caps []pbssr.Capability
}

func (m capabilityModule) InitVM(*pbruntime.VM) error { return nil }
func (m capabilityModule) Capabilities() []pbssr.Capability {
	return append([]pbssr.Capability(nil), m.caps...)
}

func TestCapabilityProviderAndModuleDeclarationValidation(t *testing.T) {
	valid := capabilityModule{caps: []pbssr.Capability{
		{ID: "custom.widget", Status: pbssr.CapabilityPartial, Notes: "widget subset"},
		{ID: "node.fs", Status: pbssr.CapabilityPartial, Notes: "sandboxed partial fs from extension"},
	}}
	r := pbssr.New(pbssr.Config{
		Runtime: pbruntime.Config{Modules: []pbruntime.Module{valid}},
	})
	defer r.Close()
	if err := r.ValidateConfig(); err != nil {
		t.Fatalf("valid module capabilities: %v", err)
	}
	report := r.Capabilities()
	if got := report.Probe("custom.widget"); got.Status != pbssr.CapabilityPartial || got.Notes != "widget subset" {
		t.Fatalf("module capability missing: %+v", got)
	}
	// A module may refine a built-in unsupported capability without executing JS.
	if got := report.Probe("node.fs"); got.Status != pbssr.CapabilityPartial || got.Notes != "sandboxed partial fs from extension" {
		t.Fatalf("unsupported built-in was not refined: %+v", got)
	}
	if _, ok := r.Capabilities().Lookup("custom.widget"); !ok {
		t.Fatal("Lookup missed module capability")
	}

	// Direct helper merges the same module entries deterministically.
	direct := pbssr.CapabilitiesForConfig(r.EffectiveConfig(), valid)
	if got := direct.Probe("custom.widget"); got.Status != pbssr.CapabilityPartial {
		t.Fatalf("CapabilitiesForConfig module merge: %+v", got)
	}

	// Empty/malformed/reserved capability declarations fail validation.
	for _, caps := range [][]pbssr.Capability{
		{{ID: "", Status: pbssr.CapabilitySupported}},
		{{ID: "Bad", Status: pbssr.CapabilitySupported}},
		{{ID: "custom.widget.partial", Status: pbssr.CapabilityPartial}},
		{{ID: "custom.widget", Status: "maybe"}},
	} {
		cfg := pbssr.Config{Runtime: pbruntime.Config{Modules: []pbruntime.Module{capabilityModule{caps: caps}}}}
		err := cfg.ValidateConfig()
		if !errors.Is(err, pbssr.ErrInvalidConfig) || !errors.Is(err, pbssr.ErrInvalidCapability) {
			t.Fatalf("invalid declaration %+v: got %v", caps, err)
		}
	}

	// Conflicting declarations across modules are rejected clearly.
	conflicting := pbssr.Config{Runtime: pbruntime.Config{Modules: []pbruntime.Module{
		capabilityModule{caps: []pbssr.Capability{{ID: "custom.widget", Status: pbssr.CapabilitySupported, Notes: "a"}}},
		capabilityModule{caps: []pbssr.Capability{{ID: "custom.widget", Status: pbssr.CapabilityPartial, Notes: "a"}}},
	}}}
	err := conflicting.ValidateConfig()
	if !errors.Is(err, pbssr.ErrInvalidConfig) || !errors.Is(err, pbssr.ErrCapabilityConflict) {
		t.Fatalf("conflicting modules: got %v", err)
	}
	conflictRenderer := pbssr.New(conflicting)
	defer conflictRenderer.Close()
	if err := conflictRenderer.Validate(t.Context()); !errors.Is(err, pbssr.ErrCapabilityConflict) {
		t.Fatalf("Renderer.Validate conflicting capabilities = %v", err)
	}

	// Conflict with a built-in supported/partial capability is rejected too.
	builtinConflict := pbssr.Config{Runtime: pbruntime.Config{Modules: []pbruntime.Module{
		capabilityModule{caps: []pbssr.Capability{{ID: "web.url", Status: pbssr.CapabilityPartial, Notes: "custom url"}}},
	}}}
	if err := builtinConflict.ValidateConfig(); !errors.Is(err, pbssr.ErrCapabilityConflict) || !errors.Is(err, pbssr.ErrInvalidConfig) {
		t.Fatalf("built-in conflict = %v", err)
	}
}

func TestAsynccontextCapabilityDeclarationAndFetchDefault(t *testing.T) {
	without := pbssr.New(pbssr.Config{})
	defer without.Close()
	if got := without.Capabilities().Probe("node.async_local_storage.run"); got.Status != pbssr.CapabilityUnsupported {
		t.Fatalf("without asynccontext = %+v, want unsupported unknown", got)
	}
	if got := without.Capabilities().Probe("web.fetch.inprocess"); got.Status != pbssr.CapabilityUnsupported {
		t.Fatalf("default fetch in-process must stay unsupported: %+v", got)
	}

	with := pbssr.New(pbssr.Config{
		Runtime: pbruntime.Config{Modules: []pbruntime.Module{asynccontext.New()}},
	})
	defer with.Close()
	if err := with.ValidateConfig(); err != nil {
		t.Fatalf("ValidateConfig: %v", err)
	}
	if got := with.Capabilities().Probe("node.async_local_storage.run"); got.Status != pbssr.CapabilityPartial {
		t.Fatalf("asynccontext capability = %+v, want partial", got)
	}
	// Narrow subset declaration must not claim full node.async_hooks support.
	if got := with.Capabilities().Probe("node.async_hooks"); got.Status != pbssr.CapabilityUnsupported {
		t.Fatalf("node.async_hooks = %+v, must remain unsupported", got)
	}
	if got := with.Capabilities().Probe("web.fetch.inprocess"); got.Status != pbssr.CapabilityUnsupported {
		t.Fatalf("capability metadata must not grant fetch authority: %+v", got)
	}

	// Site.Capabilities exposes module declarations as a defensive snapshot.
	site, err := pbssr.NewSite(pbssr.SiteConfig{
		PublicFS: fstest.MapFS{"index.html": {Data: []byte("<html></html>")}},
		Renderer: pbssr.Config{Runtime: pbruntime.Config{Modules: []pbruntime.Module{asynccontext.New()}}},
	})
	if err != nil {
		t.Fatalf("NewSite: %v", err)
	}
	defer site.Close()
	if got := site.Capabilities().Probe("node.async_local_storage.run"); got.Status != pbssr.CapabilityPartial {
		t.Fatalf("Site.Capabilities = %+v, want partial", got)
	}
	// Mutating the returned snapshot does not affect later calls.
	snap := site.Capabilities()
	for i := range snap.Capabilities {
		if snap.Capabilities[i].ID == "node.async_local_storage.run" {
			snap.Capabilities[i].Status = pbssr.CapabilityUnsupported
		}
	}
	if got := site.Capabilities().Probe("node.async_local_storage.run"); got.Status != pbssr.CapabilityPartial {
		t.Fatalf("snapshot mutation leaked: %+v", got)
	}
}
