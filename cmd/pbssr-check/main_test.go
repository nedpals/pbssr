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
}
