package pbssr_test

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/dop251/goja"
	"github.com/nedpals/playground/pbssr"
	"github.com/nedpals/playground/pbssr/fetch"
	pbruntime "github.com/nedpals/playground/pbssr/runtime"
)

func TestEffectiveConfigDefaults(t *testing.T) {
	r := pbssr.New(pbssr.Config{})
	t.Cleanup(func() { _ = r.Close() })
	concurrent := max(2, min(8, runtime.GOMAXPROCS(0)))
	want := pbssr.EffectiveConfig{
		Runtime: pbssr.RuntimeSettings{
			RenderTimeout: 3 * time.Second, MaxConcurrent: concurrent, Execution: pbssr.ExecutionSettings{Mode: "fresh"}, MaxPendingAsync: 32, MaxAsyncWorkers: 256,
			MaxPendingTimers: 4096, MaxTimerTicks: 4096,
		},
		HTTP: pbssr.HTTPLimits{
			MaxRequestBodyBytes: 1 << 20, MaxRequestHeaderBytes: 64 << 10,
			MaxResponseBodyBytes: 8 << 20, MaxResponseHeaderBytes: 64 << 10,
		},
		Fetch: pbssr.FetchLimits{
			MaxFetchCount: 32, MaxConcurrentFetches: 4, MaxTotalFetchBytes: 32 << 20,
			MaxFetchResponseBytes: 8 << 20, MaxRequestBodyBytes: 1 << 20,
		},
	}
	if got := r.EffectiveConfig(); got != want {
		t.Fatalf("default snapshot = %+v, want %+v", got, want)
	}
	if stats := r.Stats(); stats != (pbssr.Stats{}) || r.Runtime().Revision() != 0 {
		t.Fatalf("inspection initialized runtime state: %+v", stats)
	}
}

func TestEffectiveConfigComposed(t *testing.T) {
	r := pbssr.New(pbssr.Config{
		Runtime: pbruntime.Config{
			RenderTimeout:    -1,
			MaxConcurrent:    3,
			Execution:        pbruntime.PoolConfig{MaxIdleTime: -1, MaxRunsPerVM: -1, DisableGlobalCleanup: true},
			MaxPendingTimers: 2,
			MaxPendingAsync:  7,
			ExposeWindow:     true,
			AcquireTimeout:   50 * time.Millisecond,
			MaxAsyncWorkers:  8,
			MaxTimerTicks:    10,
		},
		Fetch: fetch.Config{
			MaxFetchCount:         -1,
			MaxConcurrentFetches:  3,
			MaxRequestBodyBytes:   4,
			MaxFetchResponseBytes: 12,
			MaxTotalFetchBytes:    -3,
		},
		MaxRequestBodyBytes:    15,
		MaxRequestHeaderBytes:  -1,
		MaxResponseBodyBytes:   17,
		MaxResponseHeaderBytes: 18,
	})
	t.Cleanup(func() { _ = r.Close() })
	want := pbssr.EffectiveConfig{
		Runtime: pbssr.RuntimeSettings{
			RenderTimeout: -1, MaxConcurrent: 3, AcquireTimeout: 50 * time.Millisecond, Execution: pbssr.ExecutionSettings{Mode: "pooled", Pool: pbssr.PoolConfig{MaxIdle: 3, MaxIdleTime: -1, MaxRunsPerVM: -1, DisableGlobalCleanup: true}}, MaxPendingAsync: 7, MaxAsyncWorkers: 8,
			MaxPendingTimers: 2, MaxTimerTicks: 10, ExposeWindow: true,
		},
		HTTP: pbssr.HTTPLimits{
			MaxRequestBodyBytes: 15, MaxRequestHeaderBytes: -1, MaxResponseBodyBytes: 17, MaxResponseHeaderBytes: 18,
		},
		Fetch: pbssr.FetchLimits{
			MaxFetchCount: -1, MaxConcurrentFetches: 3, MaxTotalFetchBytes: -3, MaxFetchResponseBytes: 12,
			MaxRequestBodyBytes: 4,
		},
	}
	snapshot := r.EffectiveConfig()
	if snapshot != want {
		t.Fatalf("composed snapshot = %+v, want %+v", snapshot, want)
	}
	snapshot.Runtime.Execution.Pool.MaxIdle = 99
	snapshot.HTTP.MaxRequestBodyBytes = 99
	snapshot.Fetch.MaxRequestBodyBytes = 99
	snapshot.Capabilities.OutboundFetchPolicyActive = true
	if got := r.EffectiveConfig(); got != want {
		t.Fatalf("mutating a snapshot changed a later snapshot to %+v", got)
	}
}

func TestEffectiveConfigFetchCapabilities(t *testing.T) {
	deny := func(*http.Request) bool {
		t.Fatal("inspection called a policy")
		return false
	}
	handler := http.NotFoundHandler()
	transport := syntheticSnapshotTransport{}
	for _, tt := range []struct {
		name   string
		nested fetch.Config
		want   pbssr.FetchCapabilities
	}{
		{"no grants", fetch.Config{}, pbssr.FetchCapabilities{}},
		{"budget only", fetch.Config{MaxFetchCount: 1}, pbssr.FetchCapabilities{}},
		{"handler only", fetch.Config{Handler: handler}, pbssr.FetchCapabilities{
			DefaultFetchHandler: true,
		}},
		{"policy without a default handler", fetch.Config{AllowFetch: deny}, pbssr.FetchCapabilities{
			InProcessFetchPolicy: true,
		}},
		{"transport without a policy", fetch.Config{Transport: transport}, pbssr.FetchCapabilities{
			CustomFetchTransport: true,
		}},
		{"all grants", fetch.Config{
			Handler: handler, AllowFetch: deny, AllowOutboundFetch: deny,
			AllowJSCredentials: true, Transport: transport,
		}, pbssr.FetchCapabilities{
			DefaultFetchHandler: true, InProcessFetchPolicy: true, OutboundFetchPolicyActive: true,
			JSFetchCredentials: true, CustomFetchTransport: true,
		}},
		{"outbound disabled", fetch.Config{
			Handler: handler, AllowFetch: deny, AllowOutboundFetch: deny,
			AllowJSCredentials: true, Transport: transport, DisableOutboundFetch: true,
		}, pbssr.FetchCapabilities{
			DefaultFetchHandler: true, InProcessFetchPolicy: true,
			JSFetchCredentials: true, CustomFetchTransport: true,
		}},
		{"outbound policy uses built-in transport", fetch.Config{AllowOutboundFetch: deny}, pbssr.FetchCapabilities{
			OutboundFetchPolicyActive: true,
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := pbssr.New(pbssr.Config{Fetch: tt.nested})
			t.Cleanup(func() { _ = r.Close() })
			if got := r.EffectiveConfig().Capabilities; got != tt.want {
				t.Fatalf("capabilities = %+v, want %+v", got, tt.want)
			}
		})
	}
}

type syntheticSnapshotTransport struct {
	Credential string
}

func (syntheticSnapshotTransport) RoundTrip(*http.Request) (*http.Response, error) {
	panic("unexpected outbound request")
}

func TestEffectiveConfigRedaction(t *testing.T) {
	const (
		bundleName = "synthetic-private-entry.js"
		globalName = "syntheticPrivateGlobal"
		source     = `globalThis.syntheticPrivateGlobal = () => new Response("synthetic-source-marker")`
		origin     = "https://synthetic-site-origin.invalid"
		proxied    = "https://synthetic-proxy-origin.invalid"
		requestURL = "https://synthetic-request.invalid/invite/synthetic-invite-token"
		contextVal = "synthetic-private-bootstrap"
		credential = "synthetic-transport-credential"
		cookie     = "session=synthetic-cookie-value"
	)
	proxy, err := pbssr.NewTrustedProxyPolicy([]netip.Addr{netip.MustParseAddr("192.0.2.42")}, []string{proxied})
	if err != nil {
		t.Fatal(err)
	}
	site, err := pbssr.NewSite(pbssr.SiteConfig{
		PublicFS: fstest.MapFS{"index.html": {Data: []byte("synthetic-private-template")}},
		Origin:   origin,
		Handler:  http.NotFoundHandler(),
		Options: func(*http.Request) (pbssr.FetchOptions, error) {
			return pbssr.FetchOptions{Context: map[string]any{"bootstrap": contextVal}}, nil
		},
		Renderer: pbssr.Config{
			Runtime: pbruntime.Config{
				Bundle:     pbruntime.BundleBytes(bundleName, []byte(source)),
				GlobalName: globalName,
				OnInitVM:   func(*goja.Runtime) error { return nil },
				Logger:     func(string, ...any) {},
			},
			Fetch: fetch.Config{
				AllowFetch: func(*http.Request) bool { return false },
				Transport:  syntheticSnapshotTransport{Credential: credential},
			},
			TrustedProxy: proxy,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = site.Close() })

	r := site.Renderer()
	before := r.EffectiveConfig()
	if !before.Capabilities.DefaultFetchHandler || !before.Capabilities.InProcessFetchPolicy {
		t.Fatalf("snapshot missed Site-composed Fetch settings: %+v", before.Capabilities)
	}
	req := httptest.NewRequest(http.MethodGet, requestURL, nil)
	req.Header.Set("Cookie", cookie)
	w := httptest.NewRecorder()
	site.ServeHTTP(w, req)
	if w.Code != http.StatusOK || w.Body.String() != "synthetic-source-marker" {
		t.Fatalf("expected SSR for disclosure test, got %d %q", w.Code, w.Body.String())
	}
	after := r.EffectiveConfig()
	if after != before {
		t.Fatalf("render changed the snapshot: before %+v, after %+v", before, after)
	}

	diskPath := filepath.Join(t.TempDir(), "synthetic-private-bundle.cjs")
	disk := pbssr.New(pbssr.Config{Runtime: pbruntime.Config{Bundle: pbruntime.BundleFile(diskPath)}})
	t.Cleanup(func() { _ = disk.Close() })
	for _, snapshot := range []pbssr.EffectiveConfig{after, disk.EffectiveConfig()} {
		data, err := json.Marshal(snapshot)
		if err != nil {
			t.Fatal(err)
		}
		for _, secret := range []string{
			bundleName, globalName, "synthetic-source-marker", base64.StdEncoding.EncodeToString([]byte(source)),
			diskPath, filepath.Base(diskPath), origin, proxied, "192.0.2.42", requestURL, "synthetic-invite-token",
			contextVal, "synthetic-private-template", credential, strings.TrimPrefix(cookie, "session="),
		} {
			if bytes.Contains(data, []byte(secret)) {
				t.Errorf("serialized snapshot disclosed %q: %s", secret, data)
			}
		}
	}
}
