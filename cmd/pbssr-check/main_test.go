package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nedpals/pbssr"
	"github.com/nedpals/pbssr/runtime"
)

func writeTestCheckManifest(t *testing.T, dir string, kind pbssr.ManifestKind, data []byte) {
	t.Helper()
	manifestPath, err := pbssr.ManifestPath(kind)
	if err != nil {
		t.Fatal(err)
	}
	full := filepath.Join(dir, filepath.FromSlash(manifestPath))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestCheckExercisesBundleContract(t *testing.T) {
	for _, test := range []struct{ name, source, want string }{
		{"response", `globalThis.__PB_SSR__={fetch(){return new Response('ok')}};`, ""},
		{"invalid-response", `globalThis.__PB_SSR__={fetch(){return {status:200}}};`, "must return a Response"},
		{"wrong-status", `globalThis.__PB_SSR__={fetch(){return new Response('missing',{status:404})}};`, "unexpected HTTP status 404"},
		{"runaway", `globalThis.__PB_SSR__={fetch(){while(true){}}};`, "deadline exceeded"},
	} {
		t.Run(test.name, func(t *testing.T) {
			bundle := filepath.Join(t.TempDir(), "entry.js")
			if err := os.WriteFile(bundle, []byte(test.source), 0o600); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
			defer cancel()
			var output bytes.Buffer
			err := check(ctx, checkOptions{
				bundle:     bundle,
				requestURL: "http://example.test/health",
				wantStatus: 200,
				output:     &output,
			})
			if test.want == "" {
				if err != nil || !strings.Contains(output.String(), "PASS:") {
					t.Fatalf("%v %s", err, &output)
				}
			} else if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("error=%v want=%s", err, test.want)
			}
		})
	}
}

func TestCheckDirManifestAndTemplate(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "server", "ssr"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "app.html"), []byte("<html><!--app--></html>"), 0o600); err != nil {
		t.Fatal(err)
	}
	manifest := `{"version":2,"kind":"ssr","entry":"server/ssr/entry-server.cjs","global":"__APP__","template":"app.html"}`
	writeTestCheckManifest(t, dir, pbssr.ManifestKindSSR, []byte(manifest))
	bundle := `globalThis.__APP__ = {
  fetch(req, ctx) {
    if (!ctx || !ctx.template || !ctx.template.includes('<!--app-->')) {
      return new Response('missing template', { status: 500 });
    }
    return new Response(ctx.template.replace('<!--app-->', 'ok'), { status: 200 });
  }
};`
	if err := os.WriteFile(filepath.Join(dir, "server", "ssr", "entry-server.cjs"), []byte(bundle), 0o600); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	// -dir loads manifest entry, global, and template.
	var out bytes.Buffer
	if err := check(ctx, checkOptions{dir: dir, requestURL: "http://127.0.0.1/", wantStatus: 200, output: &out}); err != nil {
		t.Fatalf("-dir check failed: %v", err)
	}
	if !strings.Contains(out.String(), "PASS: Goja rendered HTTP 200") {
		t.Fatalf("unexpected output: %s", out.String())
	}

	// Standalone -bundle with adjacent target manifest also picks up global and template.
	out.Reset()
	if err := check(ctx, checkOptions{bundle: filepath.Join(dir, "server", "ssr", "entry-server.cjs"), requestURL: "http://127.0.0.1/", wantStatus: 200, output: &out}); err != nil {
		t.Fatalf("standalone -bundle check failed: %v", err)
	}

	// Standalone -bundle with explicit -template.
	standaloneDir := t.TempDir()
	tplFile := filepath.Join(standaloneDir, "index.html")
	bundleFile := filepath.Join(standaloneDir, "entry.cjs")
	if err := os.WriteFile(tplFile, []byte("<html><!--app--></html>"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bundleFile, []byte(strings.ReplaceAll(bundle, "__APP__", "__PB_SSR__")), 0o600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := check(ctx, checkOptions{bundle: bundleFile, template: tplFile, requestURL: "http://127.0.0.1/", wantStatus: 200, output: &out}); err != nil {
		t.Fatalf("-template check failed: %v", err)
	}
}

func TestCheckSplitClientServerBuildDir(t *testing.T) {
	dir := t.TempDir()
	for _, sub := range []string{"client", "server"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "client", "index.html"), []byte("<html><!--split--></html>"), 0o600); err != nil {
		t.Fatal(err)
	}
	bundle := `globalThis.__PB_SSR__ = {
  fetch(req, ctx) {
    if (!ctx || !ctx.template || !ctx.template.includes('<!--split-->')) {
      return new Response('missing split template', { status: 500 });
    }
    return new Response(ctx.template.replace('<!--split-->', 'ok'), { status: 200 });
  }
};`
	if err := os.MkdirAll(filepath.Join(dir, "server", "ssr"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "server", "ssr", "entry-server.cjs"), []byte(bundle), 0o600); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	// -dir requires the build manifest.
	var out bytes.Buffer
	if err := check(ctx, checkOptions{
		dir:        dir,
		requestURL: "http://127.0.0.1/",
		wantStatus: 200,
		output:     &out,
	}); err == nil || !strings.HasPrefix(err.Error(), "manifest:") {
		t.Fatalf("-dir without manifest = %v, want manifest: error", err)
	}

	// With manifest specifying clientDir and template: -dir loads client/index.html.
	manifest := `{"version":2,"kind":"ssr","entry":"server/ssr/entry-server.cjs","global":"__PB_SSR__","template":"client/index.html","clientDir":"client"}`
	writeTestCheckManifest(t, dir, pbssr.ManifestKindSSR, []byte(manifest))
	out.Reset()
	if err := check(ctx, checkOptions{
		dir:        dir,
		requestURL: "http://127.0.0.1/",
		wantStatus: 200,
		output:     &out,
	}); err != nil {
		t.Fatalf("-dir split with manifest failed: %v", err)
	}
	if !strings.Contains(out.String(), "ms)") {
		t.Fatalf("expected duration in PASS output, got %q", out.String())
	}
}

func TestCheckConsoleStderrDiagnostics(t *testing.T) {
	bundle := filepath.Join(t.TempDir(), "entry.js")
	src := `globalThis.__PB_SSR__ = {
		fetch() {
			console.log("debug-ignored");
			console.warn("hydration warning", 42);
			console.error("render error detail");
			return new Response("ok", { status: 200 });
		}
	};`
	if err := os.WriteFile(bundle, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	var out, errOut bytes.Buffer
	if err := check(ctx, checkOptions{
		bundle:     bundle,
		requestURL: "http://127.0.0.1/",
		wantStatus: 200,
		output:     &out,
		errOutput:  &errOut,
	}); err != nil {
		t.Fatalf("check failed: %v", err)
	}

	gotErr := errOut.String()
	if strings.Contains(gotErr, "debug-ignored") {
		t.Fatalf("unexpected console.log in errOutput: %q", gotErr)
	}
	if !strings.Contains(gotErr, "[console.warn] hydration warning 42") || !strings.Contains(gotErr, "[console.error] render error detail") {
		t.Fatalf("missing console.warn/error in errOutput: %q", gotErr)
	}
}

func TestCheckFixtures(t *testing.T) {
	dir := t.TempDir()
	fixturePath := filepath.Join(dir, "fixtures.json")
	fixtureJSON := `{
		"/api/text": {
			"status": 200,
			"headers": { "content-type": "text/plain" },
			"body": "hello-text"
		},
		"/api/posts": {
			"status": 201,
			"body": { "items": [{ "id": 1, "title": "First" }] }
		}
	}`
	if err := os.WriteFile(fixturePath, []byte(fixtureJSON), 0o600); err != nil {
		t.Fatal(err)
	}

	bundlePath := filepath.Join(dir, "entry.cjs")
	bundle := `globalThis.__PB_SSR__ = {
		async fetch() {
			const textRes = await fetch('/api/text');
			const txt = await textRes.text();
			const postsRes = await fetch('/api/posts');
			const ct = postsRes.headers.get('content-type') || '';
			const posts = await postsRes.json();
			if (postsRes.status !== 201 || !ct.includes('application/json')) {
				return new Response('bad posts response', { status: 500 });
			}
			for (const denied of [fetch('/api/unlisted'), fetch('/api/posts', { method: 'POST' })]) {
				if (!await denied.then(() => false, e => e instanceof TypeError)) {
					return new Response('fixture permission was too broad', { status: 500 });
				}
			}
			let outboundBlocked = false;
			try {
				await fetch('https://example.com/external');
			} catch (e) {
				outboundBlocked = true;
			}
			if (!outboundBlocked) {
				return new Response('outbound was not blocked', { status: 500 });
			}
			return new Response(txt + ':' + posts.items[0].title, { status: 200 });
		}
	};`
	if err := os.WriteFile(bundlePath, []byte(bundle), 0o600); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	var out bytes.Buffer
	if err := check(ctx, checkOptions{
		bundle:     bundlePath,
		fixture:    fixturePath,
		requestURL: "http://127.0.0.1/",
		wantStatus: 200,
		output:     &out,
	}); err != nil {
		t.Fatalf("fixture check failed: %v", err)
	}
	if !strings.Contains(out.String(), "PASS: Goja rendered HTTP 200 (16 bytes,") {
		t.Fatalf("unexpected output: %q", out.String())
	}
}

func TestCheckStagesAndManifestValidation(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	t.Run("invalid manifest", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.MkdirAll(filepath.Join(dir, "server"), 0o755); err != nil {
			t.Fatal(err)
		}
		writeTestCheckManifest(t, dir, pbssr.ManifestKindSSR, []byte(`{"version":2,"kind":"ssr"}`))
		var out bytes.Buffer
		err := check(ctx, checkOptions{dir: dir, requestURL: "http://127.0.0.1/", wantStatus: 200, output: &out})
		if err == nil || !strings.HasPrefix(err.Error(), "manifest:") {
			t.Fatalf("got %v, want manifest: prefix", err)
		}
	})

	t.Run("missing clientDir", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.MkdirAll(filepath.Join(dir, "server"), 0o755); err != nil {
			t.Fatal(err)
		}
		manifest := `{"version":2,"kind":"ssr","entry":"server/app.cjs","global":"__PB_SSR__","template":"index.html","clientDir":"missing-client"}`
		writeTestCheckManifest(t, dir, pbssr.ManifestKindSSR, []byte(manifest))
		var out bytes.Buffer
		err := check(ctx, checkOptions{dir: dir, requestURL: "http://127.0.0.1/", wantStatus: 200, output: &out})
		if err == nil || !strings.HasPrefix(err.Error(), "manifest:") || !strings.Contains(err.Error(), "clientDir") {
			t.Fatalf("got %v, want manifest: clientDir error", err)
		}
	})

	t.Run("bundle stage error", func(t *testing.T) {
		bundle := filepath.Join(t.TempDir(), "entry.js")
		if err := os.WriteFile(bundle, []byte(`const x = 1;`), 0o600); err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		err := check(ctx, checkOptions{bundle: bundle, requestURL: "http://127.0.0.1/", wantStatus: 200, output: &out})
		if err == nil || !strings.HasPrefix(err.Error(), "bundle:") {
			t.Fatalf("got %v, want bundle: prefix", err)
		}
	})

	t.Run("render stage error", func(t *testing.T) {
		bundle := filepath.Join(t.TempDir(), "entry.js")
		if err := os.WriteFile(bundle, []byte(`globalThis.__PB_SSR__ = { fetch() { throw new Error('boom'); } };`), 0o600); err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		err := check(ctx, checkOptions{bundle: bundle, requestURL: "http://127.0.0.1/", wantStatus: 200, output: &out})
		if err == nil || !strings.HasPrefix(err.Error(), "render:") {
			t.Fatalf("got %v, want render: prefix", err)
		}
	})

	t.Run("status stage error", func(t *testing.T) {
		bundle := filepath.Join(t.TempDir(), "entry.js")
		if err := os.WriteFile(bundle, []byte(`globalThis.__PB_SSR__ = { fetch() { return new Response('no', { status: 404 }); } };`), 0o600); err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		err := check(ctx, checkOptions{bundle: bundle, requestURL: "http://127.0.0.1/", wantStatus: 200, output: &out})
		if err == nil || !strings.HasPrefix(err.Error(), "status:") {
			t.Fatalf("got %v, want status: prefix", err)
		}
	})
}

func TestCheckCompileOnly(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	t.Run("missing callable", func(t *testing.T) {
		bundle := filepath.Join(t.TempDir(), "entry.js")
		if err := os.WriteFile(bundle, []byte(`globalThis.__PB_SSR__ = { default: { fetch: true } };`), 0o600); err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		err := check(ctx, checkOptions{bundle: bundle, compileOnly: true, output: &out})
		if err == nil || !strings.Contains(err.Error(), "fetch") || out.Len() != 0 {
			t.Fatalf("compile-only: err=%v output=%q", err, out.String())
		}
	})

	t.Run("valid bundle skips fetch", func(t *testing.T) {
		bundle := filepath.Join(t.TempDir(), "entry.js")
		src := `globalThis.__PB_SSR__ = {
			fetch() {
				throw new Error('fetch should not be called in compile-only mode');
			}
		};`
		if err := os.WriteFile(bundle, []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		err := check(ctx, checkOptions{
			bundle:      bundle,
			compileOnly: true,
			output:      &out,
		})
		if err != nil {
			t.Fatalf("compile-only failed: %v", err)
		}
		if !strings.HasPrefix(out.String(), "PASS: Goja compiled and initialized bundle (") {
			t.Fatalf("unexpected output: %q", out.String())
		}
	})

	t.Run("syntax error", func(t *testing.T) {
		bundle := filepath.Join(t.TempDir(), "entry.js")
		if err := os.WriteFile(bundle, []byte(`globalThis.__PB_SSR__ = { fetch( {};`), 0o600); err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		err := check(ctx, checkOptions{
			bundle:      bundle,
			compileOnly: true,
			output:      &out,
		})
		if err == nil || !strings.HasPrefix(err.Error(), "bundle:") {
			t.Fatalf("got %v, want bundle: prefix", err)
		}
	})

	t.Run("browser global ReferenceError", func(t *testing.T) {
		bundle := filepath.Join(t.TempDir(), "entry.js")
		src := `const el = document.createElement('div');
		globalThis.__PB_SSR__ = { fetch() { return new Response(String(el)); } };`
		if err := os.WriteFile(bundle, []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		err := check(ctx, checkOptions{
			bundle:      bundle,
			compileOnly: true,
			output:      &out,
		})
		if err == nil || !strings.HasPrefix(err.Error(), "bundle:") || !strings.Contains(err.Error(), "document") {
			t.Fatalf("got %v, want bundle: ReferenceError for document", err)
		}
	})

	t.Run("dir manifest validation", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.MkdirAll(filepath.Join(dir, "server"), 0o755); err != nil {
			t.Fatal(err)
		}
		writeTestCheckManifest(t, dir, pbssr.ManifestKindSSR, []byte(`{"version":2,"kind":"ssr"}`))
		var out bytes.Buffer
		err := check(ctx, checkOptions{
			dir:         dir,
			compileOnly: true,
			output:      &out,
		})
		if err == nil || !strings.HasPrefix(err.Error(), "manifest:") {
			t.Fatalf("got %v, want manifest: prefix", err)
		}
	})
}

func TestCheckMultipleURLs(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	bundle := filepath.Join(t.TempDir(), "entry.js")
	src := `let initCount = 0;
	initCount++;
	globalThis.__PB_SSR__ = {
		fetch(req) {
			const u = new URL(req.url);
			if (u.pathname === '/missing') {
				return new Response('nope', { status: 404 });
			}
			return new Response('init=' + initCount + ':' + u.pathname + u.search, { status: 200 });
		}
	};`
	if err := os.WriteFile(bundle, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Run("repeatable and comma-separated URLs reuse warmed VM", func(t *testing.T) {
		var flagURLs urlListFlag
		if err := flagURLs.Set("http://127.0.0.1/, http://127.0.0.1/about?tab=1"); err != nil {
			t.Fatal(err)
		}
		if err := flagURLs.Set("http://127.0.0.1/pricing"); err != nil {
			t.Fatal(err)
		}

		var out bytes.Buffer
		err := check(ctx, checkOptions{
			bundle:      bundle,
			requestURLs: flagURLs,
			wantStatus:  200,
			output:      &out,
		})
		if err != nil {
			t.Fatalf("multi-URL check failed: %v", err)
		}
		lines := strings.Split(strings.TrimSpace(out.String()), "\n")
		if len(lines) != 3 {
			t.Fatalf("expected 3 PASS lines, got %d:\n%s", len(lines), out.String())
		}
		for i, wantPath := range []string{"/", "/about?tab=1", "/pricing"} {
			if !strings.Contains(lines[i], "PASS: "+wantPath+" -> Goja rendered HTTP 200") {
				t.Fatalf("line %d = %q, want PASS for %s", i, lines[i], wantPath)
			}
		}
	})

	t.Run("failure reports failing URL path", func(t *testing.T) {
		var out bytes.Buffer
		err := check(ctx, checkOptions{
			bundle:      bundle,
			requestURLs: []string{"http://127.0.0.1/", "http://127.0.0.1/missing"},
			wantStatus:  200,
			output:      &out,
		})
		if err == nil || !strings.Contains(err.Error(), "/missing") || !strings.Contains(err.Error(), "404") {
			t.Fatalf("got %v, want /missing 404 error", err)
		}
	})
}

func TestCheckManifestCapabilitiesAndKind(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	makeBuild := func(t *testing.T, manifest string) string {
		t.Helper()
		dir := t.TempDir()
		for _, sub := range []string{"client", "server", "server/ssr"} {
			if err := os.MkdirAll(filepath.Join(dir, sub), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(dir, "client", "index.html"), []byte("<html></html>"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "server", "ssr", "entry-server.cjs"), []byte(`globalThis.__PB_SSR__ = { fetch() { return new Response("ok"); } };`), 0o600); err != nil {
			t.Fatal(err)
		}
		writeTestCheckManifest(t, dir, pbssr.ManifestKindSSR, []byte(manifest))
		return dir
	}

	t.Run("unsupported and unknown capability fails manifest stage", func(t *testing.T) {
		dir := makeBuild(t, `{"version":2,"kind":"ssr","clientDir":"client","entry":"server/ssr/entry-server.cjs","global":"__PB_SSR__","template":"client/index.html","requires":["web.fetch","node.fs","custom.missing"]}`)
		var out bytes.Buffer
		err := check(ctx, checkOptions{dir: dir, compileOnly: true, output: &out})
		if err == nil || !strings.HasPrefix(err.Error(), "manifest:") || !errors.Is(err, pbssr.ErrUnsupportedCapability) {
			t.Fatalf("got %v, want manifest: ErrUnsupportedCapability", err)
		}
		for _, want := range []string{"node.fs", "custom.missing"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("err=%q missing %q", err.Error(), want)
			}
		}
	})

	t.Run("web.fetch.inprocess requires fixture and passes with fixture", func(t *testing.T) {
		dir := makeBuild(t, `{"version":2,"kind":"ssr","clientDir":"client","entry":"server/ssr/entry-server.cjs","global":"__PB_SSR__","template":"client/index.html","requires":["web.fetch","web.fetch.inprocess"]}`)
		var out bytes.Buffer
		err := check(ctx, checkOptions{dir: dir, compileOnly: true, output: &out})
		if !errors.Is(err, pbssr.ErrUnsupportedCapability) || !strings.Contains(err.Error(), "web.fetch.inprocess") {
			t.Fatalf("without fixture: got %v, want web.fetch.inprocess error", err)
		}

		fixturePath := filepath.Join(dir, "fixtures.json")
		if err := os.WriteFile(fixturePath, []byte(`{"/api/ping":{"status":200,"body":"pong"}}`), 0o600); err != nil {
			t.Fatal(err)
		}
		out.Reset()
		if err := check(ctx, checkOptions{dir: dir, fixture: fixturePath, requestURL: "http://127.0.0.1/", wantStatus: 200, output: &out}); err != nil {
			t.Fatalf("with fixture: %v", err)
		}
		if !strings.Contains(out.String(), "PASS:") {
			t.Fatalf("unexpected output: %q", out.String())
		}
	})

	t.Run("partial capability emits notice and succeeds", func(t *testing.T) {
		dir := makeBuild(t, `{"version":2,"kind":"ssr","clientDir":"client","entry":"server/ssr/entry-server.cjs","global":"__PB_SSR__","template":"client/index.html","requires":["web.fetch","web.crypto.partial","web.intl.partial"]}`)
		var out, errOut bytes.Buffer
		if err := check(ctx, checkOptions{dir: dir, compileOnly: true, output: &out, errOutput: &errOut}); err != nil {
			t.Fatalf("partial capability check failed: %v", err)
		}
		for _, want := range []string{"[capability.partial] web.crypto:", "[capability.partial] web.intl:"} {
			if !strings.Contains(errOut.String(), want) {
				t.Errorf("errOutput=%q missing %q", errOut.String(), want)
			}
		}
	})

	t.Run("strict partial capability fails with migration hint", func(t *testing.T) {
		dir := makeBuild(t, `{"version":2,"kind":"ssr","clientDir":"client","entry":"server/ssr/entry-server.cjs","global":"__PB_SSR__","template":"client/index.html","requires":["web.fetch","web.crypto"]}`)
		var out bytes.Buffer
		err := check(ctx, checkOptions{dir: dir, compileOnly: true, output: &out})
		if err == nil || !strings.HasPrefix(err.Error(), "manifest:") || !errors.Is(err, pbssr.ErrUnsupportedCapability) {
			t.Fatalf("got %v, want manifest: ErrUnsupportedCapability for strict partial requirement", err)
		}
		if !strings.Contains(err.Error(), "web.crypto.partial") {
			t.Fatalf("err=%q missing explicit .partial migration hint", err.Error())
		}
	})

	t.Run("email manifest validates per target without HTML template or fetch export", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.MkdirAll(filepath.Join(dir, "server", "email"), 0o755); err != nil {
			t.Fatal(err)
		}
		emailBundle := `globalThis.__PB_EMAIL__ = { render() { return { html: "<p>ok</p>", text: "ok" }; }, list() { return []; } };`
		if err := os.WriteFile(filepath.Join(dir, "server", "email", "entry-email.cjs"), []byte(emailBundle), 0o600); err != nil {
			t.Fatal(err)
		}
		emailManifest := `{"version":2,"kind":"email","entry":"server/email/entry-email.cjs","global":"__PB_EMAIL__","requires":["web.url","web.encoding"]}`
		writeTestCheckManifest(t, dir, pbssr.ManifestKindEmail, []byte(emailManifest))

		var out bytes.Buffer
		if err := check(ctx, checkOptions{dir: dir, target: "email", output: &out}); err != nil {
			t.Fatalf("email target check failed: %v", err)
		}
		if !strings.Contains(out.String(), "PASS: Goja compiled and initialized email bundle (") {
			t.Fatalf("unexpected output: %q", out.String())
		}

		// Requesting an absent target is rejected with a manifest error naming the canonical path.
		err := check(ctx, checkOptions{dir: dir, target: "ssr", output: &out})
		if err == nil || !strings.HasPrefix(err.Error(), "manifest:") || !strings.Contains(err.Error(), "server/ssr/pbssr-manifest.json") {
			t.Fatalf("email as ssr: got %v, want manifest: missing SSR manifest error", err)
		}

		// -url is rejected for email manifests at the manifest stage.
		err = check(ctx, checkOptions{dir: dir, target: "email", requestURL: "http://127.0.0.1/", output: &out})
		if err == nil || !strings.HasPrefix(err.Error(), "manifest:") || !strings.Contains(err.Error(), `kind "email"`) {
			t.Fatalf("email with -url: got %v, want manifest: kind \"email\" error", err)
		}

		// Unsupported per-target requires (including web.fetch for offline email) fails clearly.
		for _, badReq := range []string{"node.fs", "web.fetch"} {
			badManifest := `{"version":2,"kind":"email","entry":"server/email/entry-email.cjs","global":"__PB_EMAIL__","requires":["` + badReq + `"]}`
			writeTestCheckManifest(t, dir, pbssr.ManifestKindEmail, []byte(badManifest))
			err = check(ctx, checkOptions{dir: dir, target: "email", compileOnly: true, output: &out})
			if err == nil || !strings.HasPrefix(err.Error(), "manifest:") || !errors.Is(err, pbssr.ErrUnsupportedCapability) {
				t.Fatalf("email unsupported capability %q: got %v, want manifest: ErrUnsupportedCapability", badReq, err)
			}
		}
	})

	t.Run("library manifest validates without HTML template or fetch export", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.MkdirAll(filepath.Join(dir, "server", "library"), 0o755); err != nil {
			t.Fatal(err)
		}
		manifest := `{"version":2,"kind":"library","entry":"server/library/entry-library.cjs","global":"__MY_LIB__","requires":["web.url","web.encoding"]}`
		writeTestCheckManifest(t, dir, pbssr.ManifestKindLibrary, []byte(manifest))
		libBundle := `globalThis.__MY_LIB__ = {
			sum(values) { return values.reduce((a, b) => a + b, 0); },
			async formatURL(base, slug) { return new URL(slug, base).href; }
		};`
		if err := os.WriteFile(filepath.Join(dir, "server", "library", "entry-library.cjs"), []byte(libBundle), 0o600); err != nil {
			t.Fatal(err)
		}

		// -dir auto-detects the single library target manifest.
		var out bytes.Buffer
		if err := check(ctx, checkOptions{dir: dir, output: &out}); err != nil {
			t.Fatalf("library -dir check failed: %v", err)
		}
		if !strings.Contains(out.String(), "PASS: Goja compiled and initialized library bundle (") {
			t.Fatalf("unexpected output: %q", out.String())
		}

		out.Reset()
		if err := check(ctx, checkOptions{dir: dir, target: "library", compileOnly: true, output: &out}); err != nil {
			t.Fatalf("library -compile-only failed: %v", err)
		}
		if !strings.Contains(out.String(), "PASS: Goja compiled and initialized library bundle (") {
			t.Fatalf("unexpected output: %q", out.String())
		}

		// Standalone -bundle detects the adjacent target manifest.
		out.Reset()
		if err := check(ctx, checkOptions{bundle: filepath.Join(dir, "server", "library", "entry-library.cjs"), output: &out}); err != nil {
			t.Fatalf("library -bundle check failed: %v", err)
		}

		// Passing -url against a library bundle fails clearly at manifest stage.
		out.Reset()
		err := check(ctx, checkOptions{dir: dir, requestURL: "http://127.0.0.1/", output: &out})
		if err == nil || !strings.HasPrefix(err.Error(), "manifest:") || !strings.Contains(err.Error(), `kind "library"`) {
			t.Fatalf("library with -url: got %v, want manifest: kind \"library\" error", err)
		}

		// Library manifest requiring an unsupported capability fails manifest stage.
		badManifest := `{"version":2,"kind":"library","entry":"server/library/entry-library.cjs","global":"__MY_LIB__","requires":["node.fs"]}`
		writeTestCheckManifest(t, dir, pbssr.ManifestKindLibrary, []byte(badManifest))
		err = check(ctx, checkOptions{dir: dir, compileOnly: true, output: &out})
		if err == nil || !strings.HasPrefix(err.Error(), "manifest:") || !errors.Is(err, pbssr.ErrUnsupportedCapability) {
			t.Fatalf("library unsupported capability: got %v, want manifest: ErrUnsupportedCapability", err)
		}
	})
}

func TestRuntimeHint(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want []string
	}{
		{
			name: "browser window global",
			err:  errors.New("ReferenceError: window is not defined"),
			want: []string{"browser-only global", "window", "useEffect", "clientOnlyPackages", "clientStubs"},
		},
		{
			name: "browser document global",
			err:  &runtime.JSError{Name: "ReferenceError", Message: "document is not defined"},
			want: []string{"browser-only global", "document", "useEffect", "clientOnlyPackages", "clientStubs"},
		},
		{
			name: "browser localStorage global",
			err:  errors.New("ReferenceError: localStorage is not defined"),
			want: []string{"browser-only global", "localStorage", "clientOnlyPackages"},
		},
		{
			name: "browser navigator global",
			err:  errors.New("ReferenceError: navigator is not defined"),
			want: []string{"browser-only global", "navigator", "clientOnlyPackages"},
		},
		{
			name: "browser HTMLElement global",
			err:  errors.New("ReferenceError: HTMLElement is not defined"),
			want: []string{"browser-only global", "HTMLElement", "clientOnlyPackages"},
		},
		{
			name: "Node Buffer global",
			err:  errors.New("ReferenceError: Buffer is not defined"),
			want: []string{"Node-only global", "Buffer", "pbssr/nodejs", "Go host"},
		},
		{
			name: "Node process global",
			err:  &runtime.JSError{Name: "ReferenceError", Message: "process is not defined"},
			want: []string{"Node-only global", "process", "pbssr/nodejs", "Go host"},
		},
		{
			name: "__dirname global",
			err:  errors.New("ReferenceError: __dirname is not defined"),
			want: []string{"Node-only global", "__dirname", "Go host", "pbssr/nodejs"},
		},
		{
			name: "__filename global",
			err:  errors.New("ReferenceError: __filename is not defined"),
			want: []string{"Node-only global", "__filename", "Go host"},
		},
		{
			name: "require global",
			err:  errors.New("ReferenceError: require is not defined"),
			want: []string{"Node-only global", "require", "Go host"},
		},
		{
			name: "ungranted in-process fetch",
			err:  errors.New("TypeError: fetch: GET /api/posts: subrequest is not allowed during SSR"),
			want: []string{"fetch.AllowRoutes", "fetch.Config.AllowFetch", "-fixture"},
		},
		{
			name: "disabled outbound fetch",
			err:  errors.New("TypeError: fetch: GET https://example.com/: external network requests are disabled during SSR"),
			want: []string{"fetch.AllowRoutes", "fetch.Config.AllowFetch", "-fixture"},
		},
		{
			name: "denied outbound fetch",
			err:  errors.New("TypeError: fetch: GET https://example.com/: outbound request is not allowed during SSR"),
			want: []string{"fetch.AllowRoutes", "fetch.Config.AllowFetch", "-fixture"},
		},
		{
			name: "client stub called",
			err: &runtime.JSError{
				Code:    "PBSSR_CLIENT_STUB_CALLED",
				Message: "pbssr: client-only stub \"browser-charts.renderChart\" cannot be called during SSR",
			},
			want: []string{"PBSSR_CLIENT_STUB_CALLED", "client-only", "SSR", "client lifecycle", "replace"},
		},
		{
			name: "node stream stub called",
			err: &runtime.JSError{
				Code:    "PBSSR_NODE_STREAM_UNSUPPORTED",
				Message: "pbssr: \"Readable\" from \"node:stream\" is unavailable in the Goja SSR runtime",
			},
			want: []string{"PBSSR_NODE_STREAM_UNSUPPORTED", "SSR", "client lifecycle", "readable-stream"},
		},
		{
			name: "unrelated error",
			err:  errors.New("some other failure"),
			want: nil,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			hint := runtimeHint(tc.err)
			if len(tc.want) == 0 {
				if hint != "" {
					t.Fatalf("runtimeHint(%v) = %q, want empty", tc.err, hint)
				}
				return
			}
			for _, want := range tc.want {
				if !strings.Contains(hint, want) {
					t.Fatalf("runtimeHint(%v) = %q, missing %q", tc.err, hint, want)
				}
			}
		})
	}

	if hint := runtimeHint(nil); hint != "" {
		t.Fatalf("runtimeHint(nil) = %q, want empty", hint)
	}
}

func TestCheckRuntimeHintAppendedToStageErrors(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	t.Run("browser global render failure", func(t *testing.T) {
		bundle := filepath.Join(t.TempDir(), "entry.js")
		src := `globalThis.__PB_SSR__ = { fetch() { return new Response(String(window.location.href)); } };`
		if err := os.WriteFile(bundle, []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		err := check(ctx, checkOptions{bundle: bundle, requestURL: "http://127.0.0.1/", wantStatus: 200, output: &out})
		if err == nil || !strings.HasPrefix(err.Error(), "render:") {
			t.Fatalf("got %v, want render: error", err)
		}
		for _, want := range []string{"hint:", "browser-only global", "window", "clientOnlyPackages"} {
			if !strings.Contains(err.Error(), want) {
				t.Fatalf("error=%q missing %q", err.Error(), want)
			}
		}
	})

	t.Run("ungranted fetch failure", func(t *testing.T) {
		bundle := filepath.Join(t.TempDir(), "entry.js")
		src := `globalThis.__PB_SSR__ = { async fetch() { await fetch('https://example.com/'); return new Response('ok'); } };`
		if err := os.WriteFile(bundle, []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		err := check(ctx, checkOptions{bundle: bundle, requestURL: "http://127.0.0.1/", wantStatus: 200, output: &out})
		if err == nil || !strings.HasPrefix(err.Error(), "render:") {
			t.Fatalf("got %v, want render: error", err)
		}
		for _, want := range []string{"hint:", "fetch.AllowRoutes", "fetch.Config.AllowFetch", "-fixture"} {
			if !strings.Contains(err.Error(), want) {
				t.Fatalf("error=%q missing %q", err.Error(), want)
			}
		}
	})
}

func TestCheckSourceMappedStackDiagnostics(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	t.Run("render failure reports mapped original tsx location", func(t *testing.T) {
		dir := t.TempDir()
		bundlePath := filepath.Join(dir, "entry-server.cjs")
		src := "globalThis.__PB_SSR__ = { fetch() { throw new Error('boom-from-tsx'); } };\n//# sourceMappingURL=entry-server.cjs.map\n"
		mapJSON := `{"version":3,"sources":["src/pages/Home.tsx"],"names":[],"mappings":"AACA,8DAAA"}`
		if err := os.WriteFile(bundlePath, []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(bundlePath+".map", []byte(mapJSON), 0o600); err != nil {
			t.Fatal(err)
		}

		var out bytes.Buffer
		err := check(ctx, checkOptions{bundle: bundlePath, requestURL: "http://127.0.0.1/", wantStatus: 200, output: &out})
		if err == nil {
			t.Fatal("expected render error")
		}
		if !strings.HasPrefix(err.Error(), "render:") {
			t.Fatalf("got %q, want render: prefix", err.Error())
		}
		if !strings.Contains(err.Error(), "boom-from-tsx") || !strings.Contains(err.Error(), "src/pages/Home.tsx:2") {
			t.Fatalf("expected mapped TS/JSX location in CLI error, got:\n%s", err.Error())
		}
	})

	t.Run("bundle init failure reports mapped original tsx location", func(t *testing.T) {
		dir := t.TempDir()
		bundlePath := filepath.Join(dir, "entry-server.cjs")
		src := "throw new Error('init-boom');\n//# sourceMappingURL=entry-server.cjs.map\n"
		mapJSON := `{"version":3,"sources":["src/entry-server.tsx"],"names":[],"mappings":"AAIA,uBAAA"}`
		if err := os.WriteFile(bundlePath, []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(bundlePath+".map", []byte(mapJSON), 0o600); err != nil {
			t.Fatal(err)
		}

		var out bytes.Buffer
		err := check(ctx, checkOptions{bundle: bundlePath, compileOnly: true, output: &out})
		if err == nil || !strings.HasPrefix(err.Error(), "bundle:") {
			t.Fatalf("got %v, want bundle: prefix", err)
		}
		if !strings.Contains(err.Error(), "src/entry-server.tsx:5") {
			t.Fatalf("expected mapped src/entry-server.tsx:5 in CLI error, got:\n%s", err.Error())
		}
	})

	t.Run("corrupt source map falls back cleanly without crashing", func(t *testing.T) {
		dir := t.TempDir()
		bundlePath := filepath.Join(dir, "entry-server.cjs")
		src := "globalThis.__PB_SSR__ = { fetch() { throw new Error('corrupt-map-boom'); } };\n//# sourceMappingURL=entry-server.cjs.map\n"
		if err := os.WriteFile(bundlePath, []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(bundlePath+".map", []byte("{not-json"), 0o600); err != nil {
			t.Fatal(err)
		}

		var out bytes.Buffer
		err := check(ctx, checkOptions{bundle: bundlePath, requestURL: "http://127.0.0.1/", wantStatus: 200, output: &out})
		if err == nil || !strings.HasPrefix(err.Error(), "render:") {
			t.Fatalf("got %v, want render: error", err)
		}
		if !strings.Contains(err.Error(), "corrupt-map-boom") || !strings.Contains(err.Error(), "entry-server.cjs:") {
			t.Fatalf("expected fallback frame in CLI error, got:\n%s", err.Error())
		}
	})
}

func TestCheckEmailRequiresCallableExports(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "server", "email"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeTestCheckManifest(t, dir, pbssr.ManifestKindEmail, []byte(`{"version":2,"kind":"email","entry":"server/email/entry-email.cjs","global":"__PB_EMAIL__"}`))
	if err := os.WriteFile(filepath.Join(dir, "server", "email", "entry-email.cjs"), []byte(`globalThis.__PB_EMAIL__ = { render() { return { html: "<p>ok</p>" }; } };`), 0o600); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	err := check(ctx, checkOptions{dir: dir, target: "email", output: &out})
	if err == nil || !strings.HasPrefix(err.Error(), "bundle:") || !strings.Contains(err.Error(), "list") {
		t.Fatalf("email bundle missing list(): got %v, want bundle: error mentioning list", err)
	}
}

func TestCheckDefaultFetchBudgetAllowsMoreThanFourFixtureCalls(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	dir := t.TempDir()
	fixturePath := filepath.Join(dir, "fixtures.json")
	if err := os.WriteFile(fixturePath, []byte(`{"/api/ping":{"status":200,"body":"ok"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	bundlePath := filepath.Join(dir, "entry.cjs")
	bundle := `globalThis.__PB_SSR__ = {
		async fetch() {
			for (let i = 0; i < 6; i++) {
				const res = await fetch('/api/ping');
				if (res.status !== 200) return new Response('fail', { status: 500 });
			}
			return new Response('six-ok', { status: 200 });
		}
	};`
	if err := os.WriteFile(bundlePath, []byte(bundle), 0o600); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	if err := check(ctx, checkOptions{
		bundle:     bundlePath,
		fixture:    fixturePath,
		requestURL: "http://127.0.0.1/",
		wantStatus: 200,
		output:     &out,
	}); err != nil {
		t.Fatalf("6 fixture fetches failed: %v", err)
	}
}

func TestCheckMissingDefaultBundleShowsUsageHint(t *testing.T) {
	t.Chdir(t.TempDir())
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	var out bytes.Buffer
	err := check(ctx, checkOptions{wantStatus: 200, output: &out})
	if err == nil || !strings.Contains(err.Error(), "hint: pass -dir ./web/dist") {
		t.Fatalf("missing default bundle error = %v, want -dir hint", err)
	}
}

func TestWriteUsageIncludesExamples(t *testing.T) {
	var buf bytes.Buffer
	writeUsage(&buf, func() {})
	text := buf.String()
	for _, want := range []string{"Examples:", "-compile-only", "-fixture", "-target email", "-target library", "pbssr/nodejs"} {
		if !strings.Contains(text, want) {
			t.Fatalf("usage missing %q:\n%s", want, text)
		}
	}
}
