package email_test

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/nedpals/playground/pbssr/email"
	"github.com/nedpals/playground/pbssr/runtime"
)

//go:embed testdata/bundle/server/entry-email.cjs
var embeddedEmailFS embed.FS

const sampleEmailBundle = `
globalThis.__PB_EMAIL__ = {
	render(name, props) {
		if (name === "welcome") {
			return {
				html: "<h1>Hello " + (props && props.name ? props.name : "world") + "</h1>",
				text: "Hello " + (props && props.name ? props.name : "world"),
				subject: "Welcome " + (props && props.name ? props.name : "world"),
			};
		}
		if (name === "async-otp") {
			return Promise.resolve({
				html: "<p>Code: " + props.code + "</p>",
				text: "Code: " + props.code,
			});
		}
		if (name === "check-fetch") {
			return {
				html: "<p>fetch=" + (typeof fetch) + "</p>",
				text: "fetch=" + (typeof fetch),
			};
		}
		if (name === "empty-html") {
			return { html: "", text: "only text", subject: "Empty" };
		}
		if (name === "hang") {
			while (true) {}
		}
		if (name === "broken") {
			throw new Error("pbssr/email: unknown template inside component");
		}
		throw Object.assign(new Error("no such template"), {code: "PBSSR_EMAIL_TEMPLATE_NOT_FOUND"});
	},
	list() {
		return [
			{ name: "welcome", previewProps: { name: "Ada" } },
			{ name: "async-otp" }
		];
	}
};
`

func writeEmailBundle(t *testing.T, dir, body string) string {
	t.Helper()
	p := filepath.Join(dir, "server", "email", "entry-email.cjs")
	if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestRenderSyncAsyncAndNoFetch(t *testing.T) {
	r := email.New(email.Config{
		Runtime: runtime.Config{Bundle: runtime.BundleBytes("entry-email.cjs", []byte(sampleEmailBundle))},
	})
	defer r.Close()

	ctx := context.Background()

	// Sync render with Subject
	msg, err := r.Render(ctx, "welcome", map[string]any{"name": "Ada"})
	if err != nil {
		t.Fatalf("Render(welcome): %v", err)
	}
	if msg.HTML != "<h1>Hello Ada</h1>" || msg.Text != "Hello Ada" || msg.Subject != "Welcome Ada" {
		t.Fatalf("unexpected welcome message: %+v", msg)
	}

	// Async render with Subject omitted
	msg, err = r.Render(ctx, "async-otp", map[string]any{"code": "123456"})
	if err != nil {
		t.Fatalf("Render(async-otp): %v", err)
	}
	if msg.HTML != "<p>Code: 123456</p>" || msg.Text != "Code: 123456" || msg.Subject != "" {
		t.Fatalf("unexpected async-otp message: %+v", msg)
	}

	// Verify fetch is undefined inside email VMs
	msg, err = r.Render(ctx, "check-fetch", nil)
	if err != nil {
		t.Fatalf("Render(check-fetch): %v", err)
	}
	if msg.HTML != "<p>fetch=undefined</p>" {
		t.Fatalf("expected typeof fetch === 'undefined', got %q", msg.HTML)
	}
}

func TestRenderErrors(t *testing.T) {
	r := email.New(email.Config{
		Runtime: runtime.Config{Bundle: runtime.BundleBytes("entry-email.cjs", []byte(sampleEmailBundle))},
	})
	defer r.Close()
	ctx := context.Background()

	if _, err := r.Render(ctx, "", nil); !errors.Is(err, email.ErrTemplateNotFound) {
		t.Fatalf("empty name: got %v, want ErrTemplateNotFound", err)
	}
	if _, err := r.Render(ctx, "broken", nil); err == nil || errors.Is(err, email.ErrTemplateNotFound) {
		t.Errorf("component error misclassified: %v", err)
	}
	if _, err := r.Render(ctx, "does-not-exist", nil); !errors.Is(err, email.ErrTemplateNotFound) {
		t.Fatalf("unknown template: got %v, want ErrTemplateNotFound", err)
	}
	if _, err := r.Render(ctx, "empty-html", nil); !errors.Is(err, email.ErrInvalidResult) {
		t.Fatalf("empty html: got %v, want ErrInvalidResult", err)
	}

	// Missing bundle is lazy at New() and returns ErrBundleNotFound on Render()
	missing := email.New(email.Config{Dir: t.TempDir()})
	defer missing.Close()
	if _, err := missing.Render(ctx, "welcome", nil); !errors.Is(err, email.ErrBundleNotFound) {
		t.Fatalf("missing bundle: got %v, want ErrBundleNotFound", err)
	}
}

func TestRenderTimeoutAndClose(t *testing.T) {
	r := email.New(email.Config{
		Runtime: runtime.Config{Bundle: runtime.BundleBytes("entry-email.cjs", []byte(sampleEmailBundle))},
	})

	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	_, err := r.Render(ctx, "hang", nil)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("hang: got %v, want DeadlineExceeded", err)
	}

	if err := r.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if _, err := r.Render(context.Background(), "welcome", nil); !errors.Is(err, email.ErrClosed) {
		t.Fatalf("after Close Render: got %v, want ErrClosed", err)
	}
	if _, err := r.Templates(context.Background()); !errors.Is(err, email.ErrClosed) {
		t.Fatalf("after Close Templates: got %v, want ErrClosed", err)
	}
}

func TestTemplatesListAndFreshVMNoIdlePool(t *testing.T) {
	r := email.New(email.Config{
		Runtime: runtime.Config{Bundle: runtime.BundleBytes("entry-email.cjs", []byte(sampleEmailBundle))},
	})
	defer r.Close()

	ctx := context.Background()
	if err := r.Validate(ctx); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if st := r.Stats(); st.IdleVMs != 0 || st.TotalRenders != 0 {
		t.Fatalf("email Validate retained idle VMs: %+v", st)
	}

	list, err := r.Templates(ctx)
	if err != nil {
		t.Fatalf("Templates: %v", err)
	}
	if len(list) != 2 || list[0].Name != "welcome" || list[1].Name != "async-otp" {
		t.Fatalf("unexpected template list: %+v", list)
	}
	var preview map[string]string
	if err := json.Unmarshal(list[0].PreviewProps, &preview); err != nil || preview["name"] != "Ada" {
		t.Fatalf("unexpected previewProps: %s (%v)", list[0].PreviewProps, err)
	}
}

func TestDevReloadVsStableBundle(t *testing.T) {
	v1 := `globalThis.__PB_EMAIL__ = { render() { return { html: "<p>v1</p>", text: "v1" }; }, list() { return []; } };`
	v2 := `globalThis.__PB_EMAIL__ = { render() { return { html: "<p>v2</p>", text: "v2" }; }, list() { return []; } };`

	dir := t.TempDir()
	bundlePath := writeEmailBundle(t, dir, v1)

	devR := email.New(email.Config{Dir: dir, Dev: true})
	defer devR.Close()
	prodR := email.New(email.Config{Dir: dir, Dev: false})
	defer prodR.Close()

	ctx := context.Background()
	if msg, err := devR.Render(ctx, "x", nil); err != nil || msg.HTML != "<p>v1</p>" {
		t.Fatalf("dev v1: %+v, err=%v", msg, err)
	}
	if msg, err := prodR.Render(ctx, "x", nil); err != nil || msg.HTML != "<p>v1</p>" {
		t.Fatalf("prod v1: %+v, err=%v", msg, err)
	}

	// Replace the entry without changing size or modification time.
	info, err := os.Stat(bundlePath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bundlePath, []byte(v2), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(bundlePath, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}

	if msg, err := devR.Render(ctx, "x", nil); err != nil || msg.HTML != "<p>v2</p>" {
		t.Fatalf("dev v2 expected reload, got %+v, err=%v", msg, err)
	}
	if msg, err := prodR.Render(ctx, "x", nil); err != nil || msg.HTML != "<p>v1</p>" {
		t.Fatalf("prod v2 expected fixed bundle, got %+v, err=%v", msg, err)
	}
}

func TestFSAndEmbedLoading(t *testing.T) {
	ctx := context.Background()

	mapFS := fstest.MapFS{
		"server/email/entry-email.cjs": {Data: []byte(sampleEmailBundle)},
	}
	r1 := email.New(email.Config{FS: mapFS})
	defer r1.Close()
	if msg, err := r1.Render(ctx, "welcome", map[string]any{"name": "MapFS"}); err != nil || msg.HTML != "<h1>Hello MapFS</h1>" {
		t.Fatalf("MapFS render: %+v, err=%v", msg, err)
	}

	r2 := email.New(email.Config{
		Runtime: runtime.Config{Bundle: runtime.BundleFS(embeddedEmailFS, "testdata/bundle/server/entry-email.cjs")},
	})
	defer r2.Close()
	if err := r2.Validate(ctx); err != nil {
		t.Fatal(err)
	}
	if msg, err := r2.Render(ctx, "welcome", map[string]any{"name": "Embed"}); err != nil || msg.HTML != "<h1>Hello Embed</h1>" {
		t.Fatalf("embed.FS render: %+v, err=%v", msg, err)
	}
	if _, err := r2.Render(ctx, "missing", nil); !errors.Is(err, email.ErrTemplateNotFound) {
		t.Fatalf("embed.FS missing template: %v", err)
	}
}

func TestManifestDrivenEmailTarget(t *testing.T) {
	const customBundle = `globalThis.CustomMail = {
		render(name, props) { return { html: "<p>" + name + ":" + (props && props.value) + "</p>", text: "ok" }; },
		list() { return [{ name: "welcome" }]; }
	};`
	manifest := `{
		"version": 2,
		"kind": "email",
		"entry": "server/email/entry-email.cjs",
		"global": "CustomMail",
		"requires": ["web.url", "web.encoding"],
		"generation": {
			"id": "gen-1",
			"dir": "server/email/.pbssr-generations/gen-1",
			"entry": "server/email/.pbssr-generations/gen-1/entry-email.cjs"
		}
	}`
	files := fstest.MapFS{
		"server/email/pbssr-manifest.json":                      {Data: []byte(manifest)},
		"server/email/.pbssr-generations/gen-1/entry-email.cjs": {Data: []byte(customBundle)},
	}
	r := email.New(email.Config{FS: files})
	defer r.Close()
	if err := r.Validate(t.Context()); err != nil {
		t.Fatalf("manifest-driven email Validate: %v", err)
	}
	msg, err := r.Render(t.Context(), "welcome", map[string]string{"value": "generation"})
	if err != nil || msg.HTML != "<p>welcome:generation</p>" {
		t.Fatalf("manifest-driven email render: %+v, %v", msg, err)
	}

	// Unsupported per-target requires fails validation and rendering.
	badRequires := strings.Replace(manifest, `["web.url", "web.encoding"]`, `["node.fs"]`, 1)
	badFiles := fstest.MapFS{
		"server/email/pbssr-manifest.json":                      {Data: []byte(badRequires)},
		"server/email/.pbssr-generations/gen-1/entry-email.cjs": {Data: []byte(customBundle)},
	}
	bad := email.New(email.Config{FS: badFiles})
	defer bad.Close()
	if err := bad.Validate(t.Context()); !errors.Is(err, email.ErrUnsupportedCapability) || !strings.Contains(err.Error(), "node.fs") {
		t.Fatalf("unsupported email requires: got %v, want ErrUnsupportedCapability node.fs", err)
	}
	if _, err := bad.Render(t.Context(), "welcome", nil); !errors.Is(err, email.ErrUnsupportedCapability) {
		t.Fatalf("Render with unsupported requires: %v", err)
	}

	// Partial capabilities require explicit .partial opt-in.
	strictPartial := strings.Replace(manifest, `["web.url", "web.encoding"]`, `["web.crypto"]`, 1)
	strict := email.New(email.Config{FS: fstest.MapFS{
		"server/email/pbssr-manifest.json":                      {Data: []byte(strictPartial)},
		"server/email/.pbssr-generations/gen-1/entry-email.cjs": {Data: []byte(customBundle)},
	}})
	defer strict.Close()
	if err := strict.Validate(t.Context()); !errors.Is(err, email.ErrUnsupportedCapability) || !strings.Contains(err.Error(), "web.crypto.partial") {
		t.Fatalf("strict partial email requires: got %v, want ErrUnsupportedCapability with web.crypto.partial hint", err)
	}

	optInPartial := strings.Replace(manifest, `["web.url", "web.encoding"]`, `["web.crypto.partial"]`, 1)
	partial := email.New(email.Config{FS: fstest.MapFS{
		"server/email/pbssr-manifest.json":                      {Data: []byte(optInPartial)},
		"server/email/.pbssr-generations/gen-1/entry-email.cjs": {Data: []byte(customBundle)},
	}})
	defer partial.Close()
	if err := partial.Validate(t.Context()); err != nil {
		t.Fatalf("explicit .partial email requires rejected: %v", err)
	}

	// Mismatched kind manifest is rejected clearly.
	wrongKind := strings.Replace(manifest, `"kind": "email"`, `"kind": "ssr"`, 1)
	wrong := email.New(email.Config{FS: fstest.MapFS{
		"server/email/pbssr-manifest.json": {Data: []byte(wrongKind)},
	}})
	defer wrong.Close()
	if err := wrong.Validate(t.Context()); err == nil || !strings.Contains(err.Error(), `kind "ssr"`) || !strings.Contains(err.Error(), `expected "email"`) {
		t.Fatalf("wrong email manifest kind: got %v", err)
	}

	// Explicit Runtime.Bundle overrides win over a malformed manifest.
	explicit := email.New(email.Config{
		FS: fstest.MapFS{
			"server/email/pbssr-manifest.json": {Data: []byte(`{not-json`)},
			"custom.cjs":                       {Data: []byte(strings.ReplaceAll(customBundle, "CustomMail", "__PB_EMAIL__"))},
		},
		Runtime: runtime.Config{Bundle: runtime.BundleFS(fstest.MapFS{
			"custom.cjs": {Data: []byte(strings.ReplaceAll(customBundle, "CustomMail", "__PB_EMAIL__"))},
		}, "custom.cjs")},
	})
	defer explicit.Close()
	if err := explicit.Validate(t.Context()); err != nil {
		t.Fatalf("explicit Runtime.Bundle override: %v", err)
	}
}

// A bundle can retain inputs in closures, which pool cleanup cannot reset.
func TestEmailCallsUseFreshVMs(t *testing.T) {
	bundle := `
	let previous = "initial";
	globalThis.__PB_EMAIL__ = {
	  render(name, props) {
	    const result = previous;
	    previous = props.secret;
	    return {html: result, text: result};
	  },
	  list() { const result = previous; previous = "from list"; return [{name: result}]; }
	};`
	r := email.New(email.Config{Runtime: runtime.Config{
		Bundle:   runtime.BundleBytes("entry-email.cjs", []byte(bundle)),
		PoolSize: 1,
	}})
	defer r.Close()
	ctx := context.Background()
	if err := r.Runtime().Warmup(ctx, 1); err != nil {
		t.Fatal(err)
	}
	if err := r.Validate(ctx); err != nil {
		t.Fatal(err)
	}
	// Poison the idle VM through the explicitly exposed raw runtime.
	if _, err := runtime.CallWithOptions[email.Message](r.Runtime(), ctx, runtime.CallOptions{AllowPooledVM: true}, "render", "x", map[string]any{"secret": "pooled secret"}); err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"alice secret", "bob secret"} {
		msg, err := r.Render(ctx, "x", map[string]any{"secret": secret})
		if err != nil || msg.HTML != "initial" {
			t.Fatalf("fresh render: %+v, %v", msg, err)
		}
	}
	for i := 0; i < 2; i++ {
		list, err := r.Templates(ctx)
		if err != nil || len(list) != 1 || list[0].Name != "initial" {
			t.Fatalf("fresh list: %+v, %v", list, err)
		}
	}
	// Fresh calls bypass and do not overwrite the idle pool.
	msg, err := runtime.CallWithOptions[email.Message](r.Runtime(), ctx, runtime.CallOptions{AllowPooledVM: true}, "render", "x", map[string]any{"secret": "last"})
	if err != nil || msg.HTML != "pooled secret" {
		t.Fatalf("raw pooled call: %+v, %v", msg, err)
	}
}

// TestViteEmailBundle runs against the standalone fixture built by js-test/email.test.ts.
func TestViteEmailBundle(t *testing.T) {
	dir := os.Getenv("PBSSR_TEST_EMAIL_DIR")
	if dir == "" {
		t.Skip("run via pnpm test js-test/email.test.ts")
	}
	r := email.New(email.Config{Dir: dir})
	defer r.Close()
	if err := r.Validate(t.Context()); err != nil {
		t.Fatal(err)
	}
	msg, err := r.Render(t.Context(), "ping", map[string]string{"msg": "standalone-ok"})
	if err != nil || msg.Subject != "Ping" || msg.Text != "standalone-ok" {
		t.Fatalf("ping: %+v, %v", msg, err)
	}
	_, err = r.Render(t.Context(), "missing", nil)
	var js *runtime.JSError
	if !errors.Is(err, email.ErrTemplateNotFound) || !errors.As(err, &js) || js.Code != "PBSSR_EMAIL_TEMPLATE_NOT_FOUND" {
		t.Fatalf("missing template: %v", err)
	}
}

func TestValidateEmailEntry(t *testing.T) {
	files := fstest.MapFS{}
	r := email.New(email.Config{FS: files, Runtime: runtime.Config{GlobalName: "Mail"}})
	defer r.Close()
	if err := r.Validate(t.Context()); !errors.Is(err, email.ErrBundleNotFound) {
		t.Fatal(err)
	}
	for _, tc := range []struct{ src, want string }{
		{"var Mail =", "compile"},
		{"throw Error('bad setup')", "bad setup"},
		{"var Mail = {list() {}}", "render"},
		{"var Mail = {render() {}}", "list"},
		{"var Mail = {default: {render() {}, list: 1}}", "list"},
	} {
		files["server/email/entry-email.cjs"] = &fstest.MapFile{Data: []byte(tc.src)}
		if err := r.Validate(t.Context()); err == nil || !strings.Contains(err.Error(), tc.want) || r.Runtime().Revision() != 0 {
			t.Fatalf("Validate(%s) = %v, stats=%+v", tc.src, err, r.Stats())
		}
	}
	files["server/email/entry-email.cjs"] = &fstest.MapFile{Data: []byte(`var Mail = {
		default: {render() {throw Error("unexpected render")}},
		list() {throw Error("unexpected list")}
	}`)}
	before := r.Stats()
	if err := r.Validate(t.Context()); err != nil {
		t.Fatal(err)
	}
	if st := r.Stats(); st.VMCreations != before.VMCreations+1 || st.BundleReloads != 1 || st.IdleVMs != 0 || st.TotalRenders != 0 {
		t.Fatalf("Validate stats=%+v", st)
	}
}

func TestEmailExplicitBundle(t *testing.T) {
	for _, reload := range []bool{false, true} {
		files := fstest.MapFS{"custom.js": {Data: []byte(sampleEmailBundle)}}
		source := runtime.BundleFS(files, "custom.js")
		if reload {
			source = source.WithDevReload()
		}
		r := email.New(email.Config{
			Runtime: runtime.Config{Bundle: source, GlobalName: "__PB_EMAIL__"},
			Dev:     !reload,
		})
		defer r.Close()
		if err := r.Validate(t.Context()); err != nil {
			t.Fatal(err)
		}
		if err := r.Runtime().Warmup(t.Context(), 0); err != nil {
			t.Fatal(err)
		}
		if st := r.Stats(); st.IdleVMs != 2 {
			t.Fatalf("email defaults: %+v", st)
		}
		files["custom.js"].Data = []byte(strings.ReplaceAll(sampleEmailBundle, "Hello", "Howdy"))
		want := "Hello world"
		if reload {
			want = "Howdy world"
		}
		if got, err := r.Render(t.Context(), "welcome", nil); err != nil || got.Text != want {
			t.Fatalf("reload=%v got %+v %v", reload, got, err)
		}
		if got, err := r.Render(t.Context(), "check-fetch", nil); err != nil || got.Text != "fetch=undefined" {
			t.Fatalf("unexpected Fetch access: %+v %v", got, err)
		}
	}
}

func TestEmailRejectsInvalidPublication(t *testing.T) {
	const good = `var Mail = {default: {render(){return {html:"hello"}}}, list(){return [{name:"welcome"}]}}`
	for _, tc := range []struct{ op, entry, missing string }{
		{"render", "{render: false, list(){}}", "render"},
		{"render", "{render(){throw Error('called')}, list: 1}", "list"},
		{"templates", "{render(){}}", "list"},
		{"templates", "{list(){throw Error('called')}}", "render"},
		{"warmup", "{default: {render(){}, list: false}}", "list"},
		{"revision", "{list(){}}", "render"},
		{"run", "{render(){}}", "list"},
	} {
		t.Run(tc.op+"/"+tc.missing, func(t *testing.T) {
			files := fstest.MapFS{"entry": {Data: []byte(good)}}
			var starts, disposed atomic.Int32
			var r *email.Renderer
			r = email.New(email.Config{Runtime: runtime.Config{
				GlobalName: "Mail",
				Bundle:     runtime.BundleFS(files, "entry").WithDevReload(),
				Modules: []runtime.Module{runtime.ModuleFunc(func(v *runtime.VM) error {
					v.OnRunStart(func(context.Context) error { starts.Add(1); return nil })
					v.OnDispose(func() {
						_ = r.Stats()
						disposed.Add(1)
					})
					return nil
				})},
			}})
			defer r.Close()
			ctx := t.Context()
			if err := r.Runtime().Warmup(ctx, 1); err != nil {
				t.Fatal(err)
			}
			files["entry"].Data = []byte("var Mail = " + tc.entry)
			var err error
			switch tc.op {
			case "render":
				_, err = r.Render(ctx, "welcome", nil)
			case "templates":
				_, err = r.Templates(ctx)
			case "warmup":
				err = r.Runtime().Warmup(ctx, 1)
			case "revision":
				_, err = r.Runtime().CheckedRevision(ctx)
			case "run":
				err = r.Runtime().Run(ctx, runtime.RunOptions{}, func(context.Context, *runtime.VM) error {
					t.Fatal("ran rejected entry")
					return nil
				})
			}
			if st := r.Stats(); err == nil || !strings.Contains(err.Error(), tc.missing) || starts.Load() != 0 || disposed.Load() != 1 || st.BundleReloads != 1 || st.IdleVMs != 1 || st.VMCreations != 2 {
				t.Fatalf("rejection: %v, starts=%d disposed=%d stats=%+v", err, starts.Load(), disposed.Load(), st)
			}
			files["entry"].Data = []byte(good)
			if msg, err := r.Render(ctx, "welcome", nil); err != nil || msg.HTML != "hello" || r.Runtime().Revision() != 1 {
				t.Fatalf("standby: %+v %v %+v", msg, err, r.Stats())
			}
			files["entry"].Data = []byte(strings.Replace(good, "welcome", "new", 1))
			if list, err := r.Templates(ctx); err != nil || len(list) != 1 || list[0].Name != "new" || r.Runtime().Revision() != 2 || r.Stats().VMCreations != 4 {
				t.Fatalf("replacement: %+v %v %+v", list, err, r.Stats())
			}
		})
	}
}

func TestEmailRenderOnlyBundleRejected(t *testing.T) {
	const renderOnly = `var Mail = { render(name) { return { html: "<p:" + name + "</p>" }; } }`
	files := fstest.MapFS{"entry": {Data: []byte(renderOnly)}}
	r := email.New(email.Config{Runtime: runtime.Config{
		GlobalName: "Mail",
		Bundle:     runtime.BundleFS(files, "entry"),
	}})
	defer r.Close()
	ctx := t.Context()
	if err := r.Validate(ctx); err == nil || !strings.Contains(err.Error(), "list") || r.Runtime().Revision() != 0 {
		t.Fatalf("Validate: %v rev=%d", err, r.Runtime().Revision())
	}
	if _, err := r.Render(ctx, "welcome", nil); err == nil || !strings.Contains(err.Error(), "list") || r.Runtime().Revision() != 0 {
		t.Fatalf("Render: %v rev=%d", err, r.Runtime().Revision())
	}
}

func TestEmailImplicitPublicationShapes(t *testing.T) {
	for _, shape := range []string{
		`{ render: r, list: l }`,
		`{ default: { render: r, list: l } }`,
		`{ default: { render: r }, list: l }`,
		`{ render: r, default: { list: l } }`,
		`{ default: { render: 1, list: 1 }, render: r, list: l }`,
	} {
		for _, op := range []string{"render", "templates", "warmup", "revision"} {
			t.Run(shape+"/"+op, func(t *testing.T) {
				src := `function r() { return { html: "<p>ok</p>" }; }
				function l() { return [{ name: "welcome" }]; }
				var Mail = ` + shape
				if op == "warmup" || op == "revision" {
					src = `function r() { throw Error("unexpected render"); }
					function l() { throw Error("unexpected list"); }
					var Mail = ` + shape
				}
				r := email.New(email.Config{
					Runtime: runtime.Config{
						GlobalName: "Mail",
						Bundle:     runtime.BundleBytes("entry-email.cjs", []byte(src)),
					},
				})
				defer r.Close()
				ctx := t.Context()
				switch op {
				case "render":
					if msg, err := r.Render(ctx, "welcome", nil); err != nil || msg.HTML != "<p>ok</p>" {
						t.Fatalf("render: %+v %v", msg, err)
					}
				case "templates":
					if list, err := r.Templates(ctx); err != nil || len(list) != 1 || list[0].Name != "welcome" {
						t.Fatalf("templates: %+v %v", list, err)
					}
				case "warmup":
					if err := r.Runtime().Warmup(ctx, 1); err != nil || r.Stats().IdleVMs != 1 || r.Stats().TotalRenders != 0 {
						t.Fatalf("warmup: %v %+v", err, r.Stats())
					}
				case "revision":
					if rev, err := r.Runtime().CheckedRevision(ctx); err != nil || rev != 1 || r.Stats().TotalRenders != 0 {
						t.Fatalf("revision: %d %v %+v", rev, err, r.Stats())
					}
				}
				if st := r.Stats(); st.VMCreations != 1 || st.BundleReloads != 1 {
					t.Fatalf("expected single VM publication: %+v", st)
				}
			})
		}
	}
}

func TestTemplateTypedRender(t *testing.T) {
	// Verify structural compatibility with an application-owned renderer interface.
	type consumerRenderer interface {
		Render(ctx context.Context, name string, props any) (email.Message, error)
	}
	var _ consumerRenderer = (*email.Renderer)(nil)

	type welcomeProps struct {
		Name string `json:"name"`
	}
	type otpProps struct {
		Code string `json:"code"`
	}

	welcome := email.Template[welcomeProps]{Name: "welcome"}
	otp := email.NewTemplate[otpProps]("async-otp")
	welcomeMap := email.NewTemplate[map[string]any]("welcome")
	emptyHTML := email.NewTemplate[struct{}]("empty-html")
	unknown := email.NewTemplate[welcomeProps]("does-not-exist")
	emptyName := email.Template[welcomeProps]{}
	blankName := email.NewTemplate[welcomeProps]("   ")

	r := email.New(email.Config{
		Runtime: runtime.Config{Bundle: runtime.BundleBytes("entry-email.cjs", []byte(sampleEmailBundle))},
	})
	defer r.Close()
	ctx := t.Context()

	// Typed struct props returning Subject, HTML, and Text together.
	msg, err := welcome.Render(ctx, r, welcomeProps{Name: "Grace"})
	if err != nil {
		t.Fatalf("welcome.Render: %v", err)
	}
	if msg.Subject != "Welcome Grace" || msg.HTML != "<h1>Hello Grace</h1>" || msg.Text != "Hello Grace" {
		t.Fatalf("unexpected welcome message: %+v", msg)
	}

	// Async typed template with omitted Subject (caller owns subject fallback).
	msg, err = otp.Render(ctx, r, otpProps{Code: "987654"})
	if err != nil {
		t.Fatalf("otp.Render: %v", err)
	}
	if msg.Subject != "" || msg.HTML != "<p>Code: 987654</p>" || msg.Text != "Code: 987654" {
		t.Fatalf("unexpected otp message: %+v", msg)
	}

	// Map props through Template[map[string]any].
	msg, err = welcomeMap.Render(ctx, r, map[string]any{"name": "Linus"})
	if err != nil {
		t.Fatalf("welcomeMap.Render: %v", err)
	}
	if msg.Subject != "Welcome Linus" || msg.HTML != "<h1>Hello Linus</h1>" || msg.Text != "Hello Linus" {
		t.Fatalf("unexpected map message: %+v", msg)
	}

	// Nil renderer fails cleanly without panicking.
	if _, err := welcome.Render(ctx, nil, welcomeProps{Name: "Nil"}); err == nil {
		t.Fatal("expected error for nil renderer")
	}

	// Empty and whitespace template names fail before JS with structured TemplateNotFoundError.
	for _, tc := range []struct {
		label string
		tpl   email.Template[welcomeProps]
		want  string
	}{
		{"empty", emptyName, ""},
		{"blank", blankName, "   "},
	} {
		_, err := tc.tpl.Render(ctx, r, welcomeProps{Name: "Ada"})
		var notFound *email.TemplateNotFoundError
		if !errors.Is(err, email.ErrTemplateNotFound) || !errors.As(err, &notFound) {
			t.Fatalf("%s name: got %v, want *TemplateNotFoundError wrapping ErrTemplateNotFound", tc.label, err)
		}
		if notFound.Name != tc.want || !slices.Equal(notFound.Missing, []string{tc.want}) || notFound.Err != nil {
			t.Fatalf("%s name: unexpected fields %+v", tc.label, notFound)
		}
		if !strings.Contains(err.Error(), "empty template name") {
			t.Fatalf("%s name: unexpected message %q", tc.label, err.Error())
		}
	}

	// Unknown template name wraps both ErrTemplateNotFound and *runtime.JSError in *TemplateNotFoundError.
	_, err = unknown.Render(ctx, r, welcomeProps{Name: "Ada"})
	var notFound *email.TemplateNotFoundError
	var jsErr *runtime.JSError
	if !errors.Is(err, email.ErrTemplateNotFound) || !errors.As(err, &notFound) || !errors.As(err, &jsErr) {
		t.Fatalf("unknown template: got %v, want *TemplateNotFoundError wrapping ErrTemplateNotFound and *runtime.JSError", err)
	}
	if notFound.Name != "does-not-exist" || !slices.Equal(notFound.Missing, []string{"does-not-exist"}) || jsErr.Code != "PBSSR_EMAIL_TEMPLATE_NOT_FOUND" {
		t.Fatalf("unknown template: unexpected structured fields notFound=%+v jsErr=%+v", notFound, jsErr)
	}

	// Invalid render result (empty HTML) returns ErrInvalidResult, not ErrTemplateNotFound.
	_, err = emptyHTML.Render(ctx, r, struct{}{})
	if !errors.Is(err, email.ErrInvalidResult) || errors.Is(err, email.ErrTemplateNotFound) {
		t.Fatalf("empty-html: got %v, want ErrInvalidResult", err)
	}
}

func TestTemplateTypedRenderFreshVMIsolation(t *testing.T) {
	bundle := `
	let previous = "initial";
	globalThis.__PB_EMAIL__ = {
	  render(name, props) {
	    const seen = previous;
	    previous = props.secret;
	    return { html: "<p>" + seen + "</p>", text: seen, subject: "For " + props.user };
	  },
	  list() { return [{ name: "secret" }]; }
	};`
	type secretProps struct {
		User   string `json:"user"`
		Secret string `json:"secret"`
	}
	secretTpl := email.NewTemplate[secretProps]("secret")

	r := email.New(email.Config{
		Runtime: runtime.Config{
			Bundle:         runtime.BundleBytes("entry-email.cjs", []byte(bundle)),
			MaxConcurrent:  4,
			PoolSize:       2,
			AcquireTimeout: 5 * time.Second,
		},
	})
	defer r.Close()
	ctx := t.Context()

	if err := r.Runtime().Warmup(ctx, 1); err != nil {
		t.Fatal(err)
	}
	// Poison the idle VM via the raw runtime.
	if _, err := runtime.CallWithOptions[email.Message](r.Runtime(), ctx, runtime.CallOptions{AllowPooledVM: true}, "render", "secret", secretProps{User: "pool", Secret: "poisoned"}); err != nil {
		t.Fatal(err)
	}

	// Consecutive typed renders must each see fresh VM state.
	for _, user := range []string{"alice", "bob", "carol"} {
		msg, err := secretTpl.Render(ctx, r, secretProps{User: user, Secret: user + "-token"})
		if err != nil {
			t.Fatalf("consecutive %s: %v", user, err)
		}
		if msg.HTML != "<p>initial</p>" || msg.Text != "initial" || msg.Subject != "For "+user {
			t.Fatalf("consecutive %s leaked state: %+v", user, msg)
		}
	}

	// Concurrent typed renders must remain isolated under -race.
	var wg sync.WaitGroup
	errs := make(chan error, 32)
	for g := range 8 {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for iter := range 4 {
				user := fmt.Sprintf("u%d-%d", worker, iter)
				msg, err := secretTpl.Render(ctx, r, secretProps{User: user, Secret: "secret-" + user})
				if err != nil {
					errs <- fmt.Errorf("%s: %w", user, err)
					return
				}
				if msg.HTML != "<p>initial</p>" || msg.Text != "initial" || msg.Subject != "For "+user {
					errs <- fmt.Errorf("%s: leaked state %+v", user, msg)
					return
				}
			}
		}(g)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}

	// Idle pooled VM was neither consumed nor cleared by typed fresh renders.
	msg, err := runtime.CallWithOptions[email.Message](r.Runtime(), ctx, runtime.CallOptions{AllowPooledVM: true}, "render", "secret", secretProps{User: "check", Secret: "after"})
	if err != nil || msg.Text != "poisoned" {
		t.Fatalf("expected untouched poisoned pool VM, got %+v, %v", msg, err)
	}
}

func TestValidateTemplates(t *testing.T) {
	ctx := t.Context()

	t.Run("no required names validates exports without calling list or render", func(t *testing.T) {
		bundle := `globalThis.__PB_EMAIL__ = {
			render() { throw new Error("unexpected render"); },
			list() { throw new Error("unexpected list"); }
		};`
		r := email.New(email.Config{Runtime: runtime.Config{Bundle: runtime.BundleBytes("entry-email.cjs", []byte(bundle))}})
		defer r.Close()

		if err := r.ValidateTemplates(ctx); err != nil {
			t.Fatalf("ValidateTemplates(): %v", err)
		}
		if st := r.Stats(); st.VMCreations != 1 || st.IdleVMs != 0 || st.TotalRenders != 0 {
			t.Fatalf("unexpected stats: %+v", st)
		}
	})

	t.Run("validates required names in fresh VM without invoking render", func(t *testing.T) {
		bundle := `globalThis.__PB_EMAIL__ = {
			render() { throw new Error("unexpected render"); },
			list() {
				return [
					{ name: "welcome" },
					{ name: "issue" },
					{ name: "welcome" },
					{ name: "" },
					{ name: "   " }
				];
			}
		};`
		r := email.New(email.Config{Runtime: runtime.Config{Bundle: runtime.BundleBytes("entry-email.cjs", []byte(bundle))}})
		defer r.Close()

		if err := r.ValidateTemplates(ctx, "welcome", "issue", "welcome"); err != nil {
			t.Fatalf("ValidateTemplates(welcome, issue): %v", err)
		}
		if st := r.Stats(); st.VMCreations != 1 || st.IdleVMs != 0 {
			t.Fatalf("expected single fresh VM without pooling, got %+v", st)
		}

		// Missing, duplicate, empty, and blank required names return structured *TemplateNotFoundError.
		err := r.ValidateTemplates(ctx, "welcome", "", "submission", "submission", "  ", "digest")
		var notFound *email.TemplateNotFoundError
		if !errors.Is(err, email.ErrTemplateNotFound) || !errors.As(err, &notFound) {
			t.Fatalf("got %v, want *TemplateNotFoundError wrapping ErrTemplateNotFound", err)
		}
		wantMissing := []string{"", "submission", "  ", "digest"}
		wantAvailable := []string{"welcome", "issue"}
		if notFound.Name != "" || !slices.Equal(notFound.Missing, wantMissing) || !slices.Equal(notFound.Available, wantAvailable) {
			t.Fatalf("unexpected TemplateNotFoundError: %+v", notFound)
		}
		if msg := err.Error(); !strings.Contains(msg, `"submission"`) || !strings.Contains(msg, `(available: welcome, issue)`) {
			t.Fatalf("unexpected error string: %q", msg)
		}

		// Empty name is still rejected even though the bundle's list() emitted {name: ""}.
		err = r.ValidateTemplates(ctx, "")
		notFound = nil
		if !errors.Is(err, email.ErrTemplateNotFound) || !errors.As(err, &notFound) {
			t.Fatalf("empty required name: got %v", err)
		}
		if notFound.Name != "" || !slices.Equal(notFound.Missing, []string{""}) || !strings.EqualFold(notFound.Available[0], "welcome") {
			t.Fatalf("empty required name fields: %+v", notFound)
		}
		if !strings.Contains(err.Error(), "empty template name") {
			t.Fatalf("empty required name message: %q", err.Error())
		}
	})

	t.Run("fresh VM isolation against poisoned pooled VM", func(t *testing.T) {
		bundle := `
		let listed = ["welcome", "otp"];
		globalThis.__PB_EMAIL__ = {
			render(name) {
				listed = ["poisoned"];
				return { html: "<p>ok</p>", text: "ok" };
			},
			list() {
				const out = listed.map(name => ({ name }));
				listed = ["mutated"];
				return out;
			}
		};`
		r := email.New(email.Config{Runtime: runtime.Config{
		Bundle:   runtime.BundleBytes("entry-email.cjs", []byte(bundle)),
		PoolSize: 1,
	}})
		defer r.Close()

		if err := r.Runtime().Warmup(ctx, 1); err != nil {
			t.Fatal(err)
		}
		if _, err := runtime.CallWithOptions[email.Message](r.Runtime(), ctx, runtime.CallOptions{AllowPooledVM: true}, "render", "welcome", nil); err != nil {
			t.Fatal(err)
		}
		for range 2 {
			if err := r.ValidateTemplates(ctx, "welcome", "otp"); err != nil {
				t.Fatalf("ValidateTemplates saw poisoned/mutated state: %v", err)
			}
		}
		// Idle pool still holds the poisoned VM, proving ValidateTemplates bypassed it.
		list, err := runtime.CallWithOptions[[]email.TemplateInfo](r.Runtime(), ctx, runtime.CallOptions{AllowPooledVM: true}, "list")
		if err != nil || len(list) != 1 || list[0].Name != "poisoned" {
			t.Fatalf("expected poisoned pool VM untouched, got %+v, %v", list, err)
		}
	})

	t.Run("rejects broken exports, missing bundle, and closed renderer", func(t *testing.T) {
		noRender := email.New(email.Config{Runtime: runtime.Config{Bundle: runtime.BundleBytes("entry-email.cjs", []byte(`globalThis.__PB_EMAIL__ = { list() { return [{name: "welcome"}]; } };`))}})
		defer noRender.Close()
		if err := noRender.ValidateTemplates(ctx, "welcome"); err == nil || !strings.Contains(err.Error(), "render") || noRender.Runtime().Revision() != 0 {
			t.Fatalf("missing render export: got %v rev=%d", err, noRender.Runtime().Revision())
		}

		noList := email.New(email.Config{Runtime: runtime.Config{Bundle: runtime.BundleBytes("entry-email.cjs", []byte(`globalThis.__PB_EMAIL__ = { render() { return { html: "<p>ok</p>" }; } };`))}})
		defer noList.Close()
		if err := noList.ValidateTemplates(ctx, "welcome"); err == nil || !strings.Contains(err.Error(), "list") || noList.Runtime().Revision() != 0 {
			t.Fatalf("missing list export: got %v rev=%d", err, noList.Runtime().Revision())
		}

		missing := email.New(email.Config{Dir: t.TempDir()})
		defer missing.Close()
		if err := missing.ValidateTemplates(ctx, "welcome"); !errors.Is(err, email.ErrBundleNotFound) {
			t.Fatalf("missing bundle: got %v, want ErrBundleNotFound", err)
		}

		closed := email.New(email.Config{Runtime: runtime.Config{Bundle: runtime.BundleBytes("entry-email.cjs", []byte(sampleEmailBundle))}})
		if err := closed.Close(); err != nil {
			t.Fatal(err)
		}
		if err := closed.ValidateTemplates(ctx); !errors.Is(err, email.ErrClosed) {
			t.Fatalf("closed ValidateTemplates(): got %v, want ErrClosed", err)
		}
		if err := closed.ValidateTemplates(ctx, "welcome"); !errors.Is(err, email.ErrClosed) {
			t.Fatalf("closed ValidateTemplates(welcome): got %v, want ErrClosed", err)
		}
		if err := closed.ValidateTemplates(ctx, ""); !errors.Is(err, email.ErrClosed) {
			t.Fatalf("closed ValidateTemplates(''): got %v, want ErrClosed", err)
		}
	})
}

func TestTemplateNotFoundErrorFormatting(t *testing.T) {
	if got := (&email.TemplateNotFoundError{}).Error(); got != email.ErrTemplateNotFound.Error() {
		t.Fatalf("zero error = %q", got)
	}
	if got := (&email.TemplateNotFoundError{Name: "welcome"}).Error(); !strings.Contains(got, `"welcome"`) {
		t.Fatalf("name-only error = %q", got)
	}
	cause := errors.New("boom")
	e := &email.TemplateNotFoundError{Err: cause}
	if !errors.Is(e, email.ErrTemplateNotFound) || !errors.Is(e, cause) || !strings.Contains(e.Error(), "boom") {
		t.Fatalf("cause-only error = %q", e.Error())
	}
}
