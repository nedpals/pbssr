package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nedpals/playground/pbssr"
)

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
	if err := os.MkdirAll(filepath.Join(dir, "server"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "app.html"), []byte("<html><!--app--></html>"), 0o600); err != nil {
		t.Fatal(err)
	}
	manifest := `{"version":1,"entry":"server/app.cjs","globalName":"__APP__","template":"app.html"}`
	if err := os.WriteFile(filepath.Join(dir, pbssr.BuildManifestPath), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	bundle := `globalThis.__APP__ = {
  fetch(req, ctx) {
    if (!ctx || !ctx.template || !ctx.template.includes('<!--app-->')) {
      return new Response('missing template', { status: 500 });
    }
    return new Response(ctx.template.replace('<!--app-->', 'ok'), { status: 200 });
  }
};`
	if err := os.WriteFile(filepath.Join(dir, "server", "app.cjs"), []byte(bundle), 0o600); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	// -dir loads manifest entry, globalName, and template.
	var out bytes.Buffer
	if err := check(ctx, checkOptions{dir: dir, requestURL: "http://127.0.0.1/", wantStatus: 200, output: &out}); err != nil {
		t.Fatalf("-dir check failed: %v", err)
	}
	if !strings.Contains(out.String(), "PASS: Goja rendered HTTP 200") {
		t.Fatalf("unexpected output: %s", out.String())
	}

	// Standalone -bundle with sibling manifest also picks up globalName and template.
	out.Reset()
	if err := check(ctx, checkOptions{bundle: filepath.Join(dir, "server", "app.cjs"), requestURL: "http://127.0.0.1/", wantStatus: 200, output: &out}); err != nil {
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
	if err := os.WriteFile(filepath.Join(dir, "server", "entry-server.cjs"), []byte(bundle), 0o600); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	// Without manifest: -bundle finds client/index.html under parentDir.
	var out bytes.Buffer
	if err := check(ctx, checkOptions{
		bundle:     filepath.Join(dir, "server", "entry-server.cjs"),
		requestURL: "http://127.0.0.1/",
		wantStatus: 200,
		output:     &out,
	}); err != nil {
		t.Fatalf("-bundle split without manifest failed: %v", err)
	}

	// With manifest specifying clientDir and template: -dir loads client/index.html.
	manifest := `{"version":1,"entry":"server/entry-server.cjs","globalName":"__PB_SSR__","template":"client/index.html","clientDir":"client"}`
	if err := os.WriteFile(filepath.Join(dir, pbssr.BuildManifestPath), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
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
		if err := os.WriteFile(filepath.Join(dir, pbssr.BuildManifestPath), []byte(`{"version":1}`), 0o600); err != nil {
			t.Fatal(err)
		}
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
		manifest := `{"version":1,"entry":"server/app.cjs","globalName":"__PB_SSR__","template":"index.html","clientDir":"missing-client"}`
		if err := os.WriteFile(filepath.Join(dir, pbssr.BuildManifestPath), []byte(manifest), 0o600); err != nil {
			t.Fatal(err)
		}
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
		if err := os.WriteFile(filepath.Join(dir, pbssr.BuildManifestPath), []byte(`{"version":1}`), 0o600); err != nil {
			t.Fatal(err)
		}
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
