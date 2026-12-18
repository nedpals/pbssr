package pbssr_test

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	goruntime "runtime"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/nedpals/playground/pbssr"
	"github.com/nedpals/playground/pbssr/runtime"
)

const deploymentVerificationManifest = `{
  "version": 2,
  "kind": "ssr",
  "clientDir": "client",
  "entry": "server/ssr/entry-server.cjs",
  "global": "__PB_SSR__",
  "template": "client/index.html"
}`

const deploymentVerificationIndex = `<!doctype html><html><head><title>App</title></head><body><div id="root">shell</div></body></html>`

func newDeploymentVerificationSite(t *testing.T, cfg pbssr.SiteConfig) (*pbssr.Site, *atomic.Int32) {
	t.Helper()
	var ssrCalls atomic.Int32
	if cfg.PublicFS == nil {
		cfg.PublicFS = fstest.MapFS{
			"client/index.html":                                       {Data: []byte(deploymentVerificationIndex)},
			"client/assets/app.js":                                    {Data: []byte("console.log('client-asset');")},
			"server/ssr/entry-server.cjs":                             {Data: []byte("placeholder")},
			"server/ssr/pbssr-manifest.json":                          {Data: []byte(deploymentVerificationManifest)},
			"server/ssr/.pbssr-generations/gen-1/entry-server.cjs":    {Data: []byte("secret-gen-bundle")},
			"server/ssr/.pbssr-generations/gen-1/pbssr-manifest.json": {Data: []byte(deploymentVerificationManifest)},
			"server/email/entry-email.cjs":                            {Data: []byte("secret-email-bundle")},
			"server/email/pbssr-manifest.json":                        {Data: []byte(`{"version":2,"kind":"email","entry":"server/email/entry-email.cjs","global":"__PB_EMAIL__"}`)},
			"server/library/entry-library.cjs":                        {Data: []byte("secret-library-bundle")},
			"server/library/pbssr-manifest.json":                      {Data: []byte(`{"version":2,"kind":"library","entry":"server/library/entry-library.cjs","global":"__PB_LIBRARY__"}`)},
			".pbssr-generations/gen-1/entry-server.cjs":               {Data: []byte("secret-root-gen")},
		}
	}
	cfg.Renderer.Runtime.Bundle = runtime.BundleBytes("deployment-ssr.cjs", []byte(`
globalThis.__PB_SSR__ = {
  fetch(req) {
    const u = new URL(req.url);
    if (/(?:^|\/)(?:__emails|_custom-emails)(?:\/|$)/.test(u.pathname)) {
      return new Response('Not Found', { status: 404, headers: { 'content-type': 'text/plain' } });
    }
    return new Response(JSON.stringify({
      origin: u.origin,
      locationOrigin: location.origin,
      pathname: u.pathname,
    }), {
      status: 200,
      headers: { 'content-type': 'application/json; charset=utf-8' },
    });
  },
};
`))
	cfg.Renderer.Runtime.Modules = append(cfg.Renderer.Runtime.Modules, runtime.ModuleFunc(func(v *runtime.VM) error {
		ssrCalls.Add(1)
		return nil
	}))
	site, err := pbssr.NewSite(cfg)
	if err != nil {
		t.Fatalf("NewSite: %v", err)
	}
	t.Cleanup(func() { _ = site.Close() })
	return site, &ssrCalls
}

func TestDeploymentReverseProxyAndForwardedHeaderHardening(t *testing.T) {
	proxyPolicy, err := pbssr.NewTrustedProxyPolicy(
		[]netip.Addr{netip.MustParseAddr("10.0.0.5")},
		[]string{"https://app.example", "https://tenant.example:8443"},
	)
	if err != nil {
		t.Fatalf("NewTrustedProxyPolicy: %v", err)
	}

	t.Run("untrusted forwarded and spoofed host headers never override SiteConfig.Origin", func(t *testing.T) {
		site, _ := newDeploymentVerificationSite(t, pbssr.SiteConfig{
			Origin: "https://canonical.example",
		})

		req := httptest.NewRequest(http.MethodGet, "http://attacker.example/dashboard", nil)
		req.Host = "attacker.example"
		req.RemoteAddr = "203.0.113.99:54321"
		req.Header.Set("X-Forwarded-Host", "attacker.example")
		req.Header.Set("X-Forwarded-Proto", "http")
		req.Header.Set("Forwarded", "host=attacker.example;proto=http")

		w := httptest.NewRecorder()
		site.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
		}
		want := `"origin":"https://canonical.example","locationOrigin":"https://canonical.example"`
		if !strings.Contains(w.Body.String(), want) {
			t.Fatalf("SSR rendered %q, want substring %q", w.Body.String(), want)
		}
	})

	t.Run("trusted proxy honors valid forwarded origin only from trusted peer and rejects malformed headers", func(t *testing.T) {
		site, _ := newDeploymentVerificationSite(t, pbssr.SiteConfig{
			FallbackToShell: true,
			Renderer: pbssr.Config{
				TrustedProxy: proxyPolicy,
			},
		})

		// Valid trusted peer request.
		trustedReq := httptest.NewRequest(http.MethodGet, "http://internal.local/profile", nil)
		trustedReq.Host = "internal.local"
		trustedReq.RemoteAddr = "10.0.0.5:41000"
		trustedReq.Header.Set("X-Forwarded-Host", "tenant.example:8443")
		trustedReq.Header.Set("X-Forwarded-Proto", "https")

		w := httptest.NewRecorder()
		site.ServeHTTP(w, trustedReq)
		if w.Code != http.StatusOK {
			t.Fatalf("trusted peer status = %d, body = %s", w.Code, w.Body.String())
		}
		if !strings.Contains(w.Body.String(), `"origin":"https://tenant.example:8443"`) {
			t.Fatalf("trusted peer origin = %q", w.Body.String())
		}

		// Direct/spoofed client must NOT be able to assert a forwarded origin.
		spoofReq := httptest.NewRequest(http.MethodGet, "http://internal.local/profile", nil)
		spoofReq.RemoteAddr = "203.0.113.10:41000"
		spoofReq.Header.Set("X-Forwarded-Host", "tenant.example:8443")
		spoofReq.Header.Set("X-Forwarded-Proto", "https")
		spoofReq.Header.Set("X-Forwarded-For", "10.0.0.5")

		wSpoof := httptest.NewRecorder()
		site.ServeHTTP(wSpoof, spoofReq)
		if wSpoof.Code != http.StatusOK {
			t.Fatalf("untrusted client status = %d, body = %s", wSpoof.Code, wSpoof.Body.String())
		}
		if strings.Contains(wSpoof.Body.String(), "tenant.example") {
			t.Fatalf("untrusted client spoofed proxy origin: %s", wSpoof.Body.String())
		}

		// Malformed / multi-value proxy headers from a trusted peer must fail with 400 + private, no-store (no shell fallback).
		for _, tc := range []struct {
			name string
			edit func(http.Header)
		}{
			{
				name: "multi-value X-Forwarded-Host",
				edit: func(h http.Header) {
					h.Set("X-Forwarded-Host", "app.example, tenant.example:8443")
					h.Set("X-Forwarded-Proto", "https")
				},
			},
			{
				name: "duplicate X-Forwarded-Host header",
				edit: func(h http.Header) {
					h.Add("X-Forwarded-Host", "app.example")
					h.Add("X-Forwarded-Host", "app.example")
					h.Set("X-Forwarded-Proto", "https")
				},
			},
			{
				name: "conflicting Forwarded header",
				edit: func(h http.Header) {
					h.Set("X-Forwarded-Host", "app.example")
					h.Set("X-Forwarded-Proto", "https")
					h.Set("Forwarded", "host=app.example;proto=https")
				},
			},
			{
				name: "unapproved origin",
				edit: func(h http.Header) {
					h.Set("X-Forwarded-Host", "evil.example")
					h.Set("X-Forwarded-Proto", "https")
				},
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				badReq := httptest.NewRequest(http.MethodGet, "http://internal.local/profile", nil)
				badReq.RemoteAddr = "10.0.0.5:41001"
				tc.edit(badReq.Header)

				wBad := httptest.NewRecorder()
				site.ServeHTTP(wBad, badReq)
				if wBad.Code != http.StatusBadRequest {
					t.Fatalf("status = %d, want 400", wBad.Code)
				}
				if cc := wBad.Header().Get("Cache-Control"); cc != "private, no-store" {
					t.Fatalf("Cache-Control = %q, want private, no-store", cc)
				}
				if strings.Contains(wBad.Body.String(), "shell") {
					t.Fatalf("malformed proxy request fell back to shell: %s", wBad.Body.String())
				}
			})
		}
	})
}

func TestDeploymentSubpathStripPrefixAndPreviewContainment(t *testing.T) {
	t.Run("http.StripPrefix subpath mount serves assets and SSR while returning 404 for private artifacts and previews", func(t *testing.T) {
		site, _ := newDeploymentVerificationSite(t, pbssr.SiteConfig{
			Origin: "https://app.example",
		})
		mux := http.NewServeMux()
		mux.Handle("/app/", http.StripPrefix("/app", site))

		// Client asset works under /app/.
		assetRec := httptest.NewRecorder()
		mux.ServeHTTP(assetRec, httptest.NewRequest(http.MethodGet, "https://app.example/app/assets/app.js", nil))
		if assetRec.Code != http.StatusOK || !strings.Contains(assetRec.Body.String(), "client-asset") {
			t.Fatalf("client asset = %d %q", assetRec.Code, assetRec.Body.String())
		}

		// SSR route works under /app/.
		ssrRec := httptest.NewRecorder()
		mux.ServeHTTP(ssrRec, httptest.NewRequest(http.MethodGet, "https://app.example/app/dashboard", nil))
		if ssrRec.Code != http.StatusOK || !strings.Contains(ssrRec.Body.String(), `"pathname":"/dashboard"`) {
			t.Fatalf("SSR route = %d %q", ssrRec.Code, ssrRec.Body.String())
		}

		// Private server paths, generation artifacts, and dev preview routes must return 404.
		for _, blocked := range []string{
			"/app/server/ssr/entry-server.cjs",
			"/app/server/ssr/pbssr-manifest.json",
			"/app/server/ssr/.pbssr-generations/gen-1/entry-server.cjs",
			"/app/server/email/entry-email.cjs",
			"/app/server/email/pbssr-manifest.json",
			"/app/server/library/entry-library.cjs",
			"/app/server/library/pbssr-manifest.json",
			"/app/.pbssr-generations/gen-1/entry-server.cjs",
			"/app/__emails",
			"/app/__emails/welcome",
			"/app/_custom-emails",
			"/app/_custom-emails/welcome",
		} {
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "https://app.example"+blocked, nil))
			if rec.Code != http.StatusNotFound {
				t.Fatalf("GET %s = %d %q, want 404", blocked, rec.Code, rec.Body.String())
			}
		}
	})

	t.Run("MountPath custom prefix containment", func(t *testing.T) {
		site, _ := newDeploymentVerificationSite(t, pbssr.SiteConfig{
			MountPath: "/portal",
			Origin:    "https://app.example",
		})
		mux := http.NewServeMux()
		mux.Handle("/portal/", site)

		assetRec := httptest.NewRecorder()
		mux.ServeHTTP(assetRec, httptest.NewRequest(http.MethodGet, "https://app.example/portal/assets/app.js", nil))
		if assetRec.Code != http.StatusOK || !strings.Contains(assetRec.Body.String(), "client-asset") {
			t.Fatalf("mounted client asset = %d %q", assetRec.Code, assetRec.Body.String())
		}

		ssrRec := httptest.NewRecorder()
		mux.ServeHTTP(ssrRec, httptest.NewRequest(http.MethodGet, "https://app.example/portal/settings", nil))
		if ssrRec.Code != http.StatusOK || !strings.Contains(ssrRec.Body.String(), `"pathname":"/portal/settings"`) {
			t.Fatalf("mounted SSR route = %d %q", ssrRec.Code, ssrRec.Body.String())
		}

		for _, blocked := range []string{
			"/portal/server/ssr/entry-server.cjs",
			"/portal/server/email/entry-email.cjs",
			"/portal/server/library/entry-library.cjs",
			"/portal/server/ssr/.pbssr-generations/gen-1/entry-server.cjs",
			"/portal/.pbssr-generations/gen-1/entry-server.cjs",
			"/portal/__emails",
			"/portal/_custom-emails",
		} {
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "https://app.example"+blocked, nil))
			if rec.Code != http.StatusNotFound {
				t.Fatalf("GET %s = %d %q, want 404", blocked, rec.Code, rec.Body.String())
			}
		}
	})
}

func TestDeploymentNodeFreeNoCGOSingleBinary(t *testing.T) {
	tmpDir := t.TempDir()

	exeSuffix := ""
	nodeFreeEnv := []string{"PATH="}
	if goruntime.GOOS == "windows" {
		exeSuffix = ".exe"
		if sysRoot := os.Getenv("SYSTEMROOT"); sysRoot != "" {
			nodeFreeEnv = append(nodeFreeEnv, "SYSTEMROOT="+sysRoot)
		}
	}

	// 1. Build pbssr/cmd/pbssr-check with CGO_ENABLED=0 and execute with PATH="".
	checkBin := filepath.Join(tmpDir, "pbssr-check"+exeSuffix)
	buildCheck := exec.Command("go", "build", "-o", checkBin, "./cmd/pbssr-check")
	buildCheck.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := buildCheck.CombinedOutput(); err != nil {
		t.Fatalf("CGO_ENABLED=0 go build ./cmd/pbssr-check failed: %v\n%s", err, out)
	}

	distDir := filepath.Join(tmpDir, "dist")
	if err := os.MkdirAll(filepath.Join(distDir, "client"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(distDir, "server", "ssr"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(distDir, "client", "index.html"), []byte(deploymentVerificationIndex), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(distDir, "server", "ssr", "pbssr-manifest.json"), []byte(deploymentVerificationManifest), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(distDir, "server", "ssr", "entry-server.cjs"), []byte(`
globalThis.__PB_SSR__ = {
  fetch(req, ctx) {
    return new Response(ctx.template.replace('shell', '<h1>NoCGO Goja OK</h1>'), {
      status: 200,
      headers: { 'content-type': 'text/html; charset=utf-8' },
    });
  },
};
`), 0o600); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	runCheck := exec.CommandContext(ctx, checkBin, "-dir", distDir, "-url", "https://example.test/")
	runCheck.Env = nodeFreeEnv
	if out, err := runCheck.CombinedOutput(); err != nil {
		t.Fatalf("pbssr-check with PATH='' failed: %v\n%s", err, out)
	} else if !strings.Contains(string(out), "PASS: Goja rendered HTTP 200") {
		t.Fatalf("unexpected pbssr-check output: %s", out)
	}

	// 2. Build pbssr/examples/vanilla with CGO_ENABLED=0 and serve an embedded SSR request with PATH="".
	vanillaBin := filepath.Join(tmpDir, "pbssr-vanilla"+exeSuffix)
	buildVanilla := exec.Command("go", "build", "-o", vanillaBin, ".")
	buildVanilla.Dir = filepath.Join("examples", "vanilla")
	buildVanilla.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := buildVanilla.CombinedOutput(); err != nil {
		t.Fatalf("CGO_ENABLED=0 go build ./examples/vanilla failed: %v\n%s", err, out)
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()

	srvCtx, srvCancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer srvCancel()
	srv := exec.CommandContext(srvCtx, vanillaBin, "-http", addr, "-origin", "http://"+addr)
	srv.Env = nodeFreeEnv
	if err := srv.Start(); err != nil {
		t.Fatalf("start pbssr-vanilla with PATH='': %v", err)
	}
	defer func() {
		srvCancel()
		if srv.Process != nil {
			_ = srv.Process.Kill()
		}
		_ = srv.Wait()
	}()

	client := &http.Client{Timeout: time.Second}
	var body string
	var lastErr error
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		resp, err := client.Get("http://" + addr + "/")
		if err == nil {
			b, readErr := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if readErr == nil && resp.StatusCode == http.StatusOK {
				body = string(b)
				lastErr = nil
				break
			}
			lastErr = readErr
		} else {
			lastErr = err
		}
		time.Sleep(20 * time.Millisecond)
	}
	if lastErr != nil {
		t.Fatalf("GET embedded vanilla SSR failed: %v", lastErr)
	}
	if !strings.Contains(body, "HTML rendered by JavaScript, served by Go.") {
		t.Fatalf("unexpected vanilla SSR body: %q", body)
	}
}

func TestDeploymentReactViteNodeFreeNoCGOSingleBinary(t *testing.T) {
	manifestPath := filepath.Join("examples", "react-vite", "web", "dist", "server", "ssr", "pbssr-manifest.json")
	if _, err := os.Stat(manifestPath); err != nil {
		if os.IsNotExist(err) && os.Getenv("PBSSR_REQUIRE_FIXTURES") != "1" {
			t.Skipf("skipping: %s is not built (run make build in examples/react-vite)", manifestPath)
		}
		t.Fatalf("React Vite dist missing: %v (run make build in examples/react-vite)", err)
	}

	exeSuffix := ""
	nodeFreeEnv := []string{"PATH="}
	if goruntime.GOOS == "windows" {
		exeSuffix = ".exe"
		if sysRoot := os.Getenv("SYSTEMROOT"); sysRoot != "" {
			nodeFreeEnv = append(nodeFreeEnv, "SYSTEMROOT="+sysRoot)
		}
	}

	buildDir := t.TempDir()
	builtBin := filepath.Join(buildDir, "react-vite"+exeSuffix)
	build := exec.Command("go", "build", "-o", builtBin, ".")
	build.Dir = filepath.Join("examples", "react-vite")
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("CGO_ENABLED=0 go build examples/react-vite failed: %v\n%s", err, out)
	}

	// Copy only the compiled binary into an otherwise empty directory.
	runDir := t.TempDir()
	binary, err := os.ReadFile(builtBin)
	if err != nil {
		t.Fatal(err)
	}
	runBin := filepath.Join(runDir, "react-vite"+exeSuffix)
	if err := os.WriteFile(runBin, binary, 0o755); err != nil {
		t.Fatal(err)
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()

	srvCtx, srvCancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer srvCancel()
	srv := exec.CommandContext(srvCtx, runBin, "-addr", addr, "-origin", "http://"+addr)
	srv.Dir = runDir
	srv.Env = nodeFreeEnv
	if err := srv.Start(); err != nil {
		t.Fatalf("start react-vite with PATH='': %v", err)
	}
	defer func() {
		srvCancel()
		if srv.Process != nil {
			_ = srv.Process.Kill()
		}
		_ = srv.Wait()
	}()

	client := &http.Client{Timeout: 5 * time.Second}
	var body string
	var lastErr error
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		resp, err := client.Get("http://" + addr + "/")
		if err == nil {
			b, readErr := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if readErr == nil && resp.StatusCode == http.StatusOK {
				body = string(b)
				lastErr = nil
				break
			}
			if readErr != nil {
				lastErr = readErr
			} else {
				lastErr = fmt.Errorf("GET / returned HTTP %d", resp.StatusCode)
			}
		} else {
			lastErr = err
		}
		time.Sleep(20 * time.Millisecond)
	}
	if lastErr != nil {
		t.Fatalf("GET embedded react-vite SSR failed: %v", lastErr)
	}
	for _, want := range []string{
		`<h1>pbssr + React 19 + Vite</h1>`,
		"Server-rendered in Goja",
		"Hydrated in React 19",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("embedded react-vite SSR body missing %q:\n%s", want, body)
		}
	}

	assetPattern := regexp.MustCompile(`(?:src|href)="(/assets/[^"]+)"`)
	assetMatch := assetPattern.FindStringSubmatch(body)
	if len(assetMatch) < 2 {
		t.Fatalf("embedded react-vite SSR body has no client asset URL:\n%s", body)
	}
	assetResp, err := client.Get("http://" + addr + assetMatch[1])
	if err != nil {
		t.Fatalf("GET client asset %s: %v", assetMatch[1], err)
	}
	assetBody, readErr := io.ReadAll(assetResp.Body)
	_ = assetResp.Body.Close()
	if readErr != nil {
		t.Fatal(readErr)
	}
	if assetResp.StatusCode != http.StatusOK || len(assetBody) == 0 {
		t.Fatalf("GET client asset %s: status=%d bytes=%d, want 200 non-empty", assetMatch[1], assetResp.StatusCode, len(assetBody))
	}

	privateResp, err := client.Get("http://" + addr + "/server/ssr/entry-server.cjs")
	if err != nil {
		t.Fatal(err)
	}
	_ = privateResp.Body.Close()
	if privateResp.StatusCode != http.StatusNotFound {
		t.Fatalf("GET /server/ssr/entry-server.cjs: status=%d, want 404", privateResp.StatusCode)
	}
}
