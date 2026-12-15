package email_test

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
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
	p := filepath.Join(dir, "server", "entry-email.cjs")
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
		BundleBytes: []byte(sampleEmailBundle),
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
		BundleBytes: []byte(sampleEmailBundle),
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

func TestLegacyBundleWithoutTemplateCode(t *testing.T) {
	r := email.New(email.Config{BundleBytes: []byte(`
		globalThis.__PB_EMAIL__ = {
			async render(name) {
				if (name === "welcome") return {html: "<p>Hello</p>"};
				throw new Error('pbssr/email: unknown template "' + name + '" (available: welcome)');
			}
		};`)})
	defer r.Close()
	if msg, err := r.Render(t.Context(), "welcome", nil); err != nil || msg.HTML != "<p>Hello</p>" {
		t.Fatalf("legacy render: %+v, %v", msg, err)
	}
	if _, err := r.Render(t.Context(), "", nil); !errors.Is(err, email.ErrTemplateNotFound) {
		t.Fatalf("empty name: %v", err)
	}
	_, err := r.Render(t.Context(), "missing", nil)
	var js *runtime.JSError
	if errors.Is(err, email.ErrTemplateNotFound) || !errors.As(err, &js) || js.Code != "" {
		t.Fatalf("unmarked error should pass through: %v", err)
	}
}

func TestRenderTimeoutAndClose(t *testing.T) {
	r := email.New(email.Config{
		BundleBytes: []byte(sampleEmailBundle),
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

func TestTemplatesListAndWarmup(t *testing.T) {
	r := email.New(email.Config{
		BundleBytes: []byte(sampleEmailBundle),
	})
	defer r.Close()

	ctx := context.Background()
	if err := r.Warmup(ctx, 1); err != nil {
		t.Fatalf("Warmup: %v", err)
	}
	if st := r.Stats(); st.IdleVMs != 1 {
		t.Fatalf("expected 1 idle VM after Warmup(1), got %+v", st)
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

func TestDevReloadVsFixedBundle(t *testing.T) {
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
		"server/entry-email.cjs": {Data: []byte(sampleEmailBundle)},
	}
	r1 := email.New(email.Config{FS: mapFS})
	defer r1.Close()
	if msg, err := r1.Render(ctx, "welcome", map[string]any{"name": "MapFS"}); err != nil || msg.HTML != "<h1>Hello MapFS</h1>" {
		t.Fatalf("MapFS render: %+v, err=%v", msg, err)
	}

	r2 := email.New(email.Config{
		FS:         embeddedEmailFS,
		BundlePath: "testdata/bundle/server/entry-email.cjs",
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
	r := email.New(email.Config{BundleBytes: []byte(bundle), Runtime: runtime.Config{PoolSize: 1}})
	defer r.Close()
	ctx := context.Background()
	if err := r.Warmup(ctx, 1); err != nil {
		t.Fatal(err)
	}
	if err := r.Validate(ctx); err != nil {
		t.Fatal(err)
	}
	// Poison the idle VM through the explicitly exposed raw runtime.
	if _, err := runtime.Call[email.Message](r.Runtime(), ctx, "render", "x", map[string]any{"secret": "pooled secret"}); err != nil {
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
	msg, err := runtime.Call[email.Message](r.Runtime(), ctx, "render", "x", map[string]any{"secret": "last"})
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
	r := email.New(email.Config{FS: files, GlobalName: "Mail"})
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
		files["server/entry-email.cjs"] = &fstest.MapFile{Data: []byte(tc.src)}
		if err := r.Validate(t.Context()); err == nil || !strings.Contains(err.Error(), tc.want) || r.Runtime().Revision() != 0 {
			t.Fatalf("Validate(%s) = %v, stats=%+v", tc.src, err, r.Stats())
		}
	}
	files["server/entry-email.cjs"] = &fstest.MapFile{Data: []byte(`var Mail = {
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
			Runtime:    runtime.Config{Bundle: source, GlobalName: "ignored"},
			GlobalName: "__PB_EMAIL__", Dev: !reload, BundleBytes: []byte("invalid("),
		})
		defer r.Close()
		if err := r.Validate(t.Context()); err != nil {
			t.Fatal(err)
		}
		if err := r.Warmup(t.Context(), 0); err != nil {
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
