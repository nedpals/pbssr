package emailtest_test

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/nedpals/playground/pbssr/email"
	"github.com/nedpals/playground/pbssr/email/emailtest"
	"github.com/nedpals/playground/pbssr/runtime"
)

type fakeTB struct {
	testing.TB
	mu       sync.Mutex
	cleanups []func()
	failed   bool
	logs     []string
}

func newFakeTB(tb testing.TB) *fakeTB {
	return &fakeTB{TB: tb}
}

func (f *fakeTB) Helper() {}

func (f *fakeTB) Cleanup(fn func()) {
	f.mu.Lock()
	f.cleanups = append(f.cleanups, fn)
	f.mu.Unlock()
}

func (f *fakeTB) Fail() {
	f.mu.Lock()
	f.failed = true
	f.mu.Unlock()
}

func (f *fakeTB) Failed() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.failed
}

func (f *fakeTB) Errorf(format string, args ...any) {
	f.mu.Lock()
	f.failed = true
	f.logs = append(f.logs, fmt.Sprintf(format, args...))
	f.mu.Unlock()
}

func (f *fakeTB) Fatalf(format string, args ...any) {
	f.Errorf(format, args...)
	panic(errFakeFatal{})
}

func (f *fakeTB) Fatal(args ...any) {
	f.mu.Lock()
	f.failed = true
	f.logs = append(f.logs, fmt.Sprint(args...))
	f.mu.Unlock()
	panic(errFakeFatal{})
}

type errFakeFatal struct{}

func (f *fakeTB) runCleanups() {
	for {
		f.mu.Lock()
		n := len(f.cleanups)
		if n == 0 {
			f.mu.Unlock()
			return
		}
		fn := f.cleanups[n-1]
		f.cleanups = f.cleanups[:n-1]
		f.mu.Unlock()
		fn()
	}
}

func expectFatal(t *testing.T, fn func(fake *fakeTB)) string {
	t.Helper()
	fake := newFakeTB(t)
	defer fake.runCleanups()

	var panicked bool
	func() {
		defer func() {
			r := recover()
			if r == nil {
				return
			}
			if _, ok := r.(errFakeFatal); ok {
				panicked = true
				return
			}
			panic(r)
		}()
		fn(fake)
	}()

	if !panicked || !fake.Failed() {
		t.Fatalf("expected Fatal/Fatalf, failed=%v panicked=%v logs=%v", fake.Failed(), panicked, fake.logs)
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	return strings.Join(fake.logs, "\n")
}

const richEmailBundle = `
function escapeHtml(s) {
	return String(s).replace(/[&<>"']/g, (c) => ({
		"&": "&amp;",
		"<": "&lt;",
		">": "&gt;",
		'"': "&quot;",
		"'": "&#x27;",
	})[c]);
}

globalThis.__PB_EMAIL__ = {
	render(name, props) {
		props = props || {};
		if (name === "invite") {
			const inviter = props.inviter || "Someone";
			const workspace = props.workspace || "Workspace";
			const url = props.acceptUrl || "";
			const note = props.note || "";
			const noteHtml = note ? "<p>" + escapeHtml(note) + "</p>" : "";
			const noteText = note ? "\nNote: " + note : "";
			return {
				subject: "Join " + workspace + " on Place",
				html: '<!doctype html><html><body>' +
					'<h1>' + escapeHtml(inviter) + ' invited you to ' + escapeHtml(workspace) + '</h1>' +
					noteHtml +
					'<p><a href="' + escapeHtml(url) + '">Accept invite</a></p>' +
					'<p><a href="https://place.test/help">Help</a></p>' +
					'</body></html>',
				text: inviter + " invited you to " + workspace + noteText + "\nAccept: " + url + "\nHelp: https://place.test/help",
			};
		}
		if (name === "unsafe") {
			return {
				subject: "Unsafe",
				html: "<p>" + props.raw + "</p>",
				text: String(props.raw || ""),
			};
		}
		if (name === "html-only") {
			return {
				subject: "HTML Only",
				html: '<p><a href="https://example.test/go">Go</a></p>',
				text: "",
			};
		}
		if (name === "no-subject") {
			return {
				html: "<p>Code: " + escapeHtml(props.code || "") + "</p>",
				text: "Code: " + (props.code || ""),
			};
		}
		throw Object.assign(new Error("no such template: " + name), {
			code: "PBSSR_EMAIL_TEMPLATE_NOT_FOUND",
		});
	},
	list() {
		return [
			{ name: "invite" },
			{ name: "unsafe" },
			{ name: "html-only" },
			{ name: "no-subject" },
		];
	},
};
`

func TestCleanupRunsDeterministicallyOnFailureAndSubtestCompletion(t *testing.T) {
	t.Run("cleanup drains warmed VMs on simulated test failure", func(t *testing.T) {
		var disposed atomic.Int32
		fake := newFakeTB(t)

		r := emailtest.New(fake, email.Config{
			Runtime: runtime.Config{
				Bundle:    runtime.BundleBytes("entry-email.cjs", []byte(richEmailBundle)),
				Execution: runtime.PoolConfig{MaxIdle: 2},
				Modules: []runtime.Module{
					runtime.ModuleFunc(func(v *runtime.VM) error {
						v.OnDispose(func() { disposed.Add(1) })
						return nil
					}),
				},
			},
		})
		// Validate ran 1 fresh VM and disposed it immediately.
		if got := disposed.Load(); got != 1 {
			t.Fatalf("disposed after validate = %d, want 1", got)
		}

		if err := r.Runtime().Warmup(emailtest.Context(fake), 2); err != nil {
			t.Fatalf("Warmup: %v", err)
		}
		if r.Stats().IdleVMs != 2 {
			t.Fatalf("IdleVMs = %d, want 2", r.Stats().IdleVMs)
		}

		func() {
			defer func() {
				if _, ok := recover().(errFakeFatal); !ok {
					t.Fatal("expected simulated fatal panic")
				}
			}()
			fake.Fatalf("simulated failure")
		}()

		if disposed.Load() != 1 {
			t.Fatalf("disposed before cleanup = %d, want 1", disposed.Load())
		}

		fake.runCleanups()

		if disposed.Load() != 3 {
			t.Fatalf("disposed after cleanup = %d, want 3", disposed.Load())
		}
		if _, err := r.Render(t.Context(), "invite", nil); !errors.Is(err, email.ErrClosed) {
			t.Fatalf("Render after cleanup err = %v, want email.ErrClosed", err)
		}
	})

	t.Run("cleanup runs on subtest completion", func(t *testing.T) {
		var disposed atomic.Int32
		var r *email.Renderer

		t.Run("inner", func(t *testing.T) {
			r = emailtest.New(t, email.Config{
				FS: emailtest.MapFS(map[string]string{
					"server/email/entry-email.cjs": richEmailBundle,
				}),
				Runtime: runtime.Config{
					Execution: runtime.PoolConfig{MaxIdle: 1},
					Modules: []runtime.Module{
						runtime.ModuleFunc(func(v *runtime.VM) error {
							v.OnDispose(func() { disposed.Add(1) })
							return nil
						}),
					},
				},
			})
			if err := r.Runtime().Warmup(emailtest.Context(t), 1); err != nil {
				t.Fatalf("Warmup: %v", err)
			}
		})

		if disposed.Load() != 2 {
			t.Fatalf("disposed after subtest = %d, want 2", disposed.Load())
		}
		if _, err := r.Templates(t.Context()); !errors.Is(err, email.ErrClosed) {
			t.Fatalf("Templates after subtest err = %v, want email.ErrClosed", err)
		}
	})

	t.Run("New fails fast on invalid bundle and RequireTemplates catches missing names", func(t *testing.T) {
		msg := expectFatal(t, func(fake *fakeTB) {
			emailtest.New(fake, email.Config{
				Runtime: runtime.Config{Bundle: runtime.BundleBytes("entry-email.cjs", []byte(`globalThis.__PB_EMAIL__ = {};`))},
			})
		})
		if !strings.Contains(msg, "Validate") {
			t.Fatalf("unexpected failure message: %q", msg)
		}

		r := emailtest.New(t, email.Config{Runtime: runtime.Config{Bundle: runtime.BundleBytes("entry-email.cjs", []byte(richEmailBundle))}})
		missingMsg := expectFatal(t, func(fake *fakeTB) {
			emailtest.RequireTemplates(fake, r, "invite", "does-not-exist")
		})
		if !strings.Contains(missingMsg, "does-not-exist") {
			t.Fatalf("unexpected missing template message: %q", missingMsg)
		}
	})
}

func TestInspectionAndAssertionHelpers(t *testing.T) {
	t.Parallel()

	r := emailtest.New(t, email.Config{Runtime: runtime.Config{Bundle: runtime.BundleBytes("entry-email.cjs", []byte(richEmailBundle))}})
	emailtest.RequireTemplates(t, r, "invite", "no-subject")

	type inviteProps struct {
		Inviter   string `json:"inviter"`
		Workspace string `json:"workspace"`
		AcceptURL string `json:"acceptUrl"`
		Note      string `json:"note,omitempty"`
	}
	inviteTpl := email.NewTemplate[inviteProps]("invite")

	acceptURL := "https://place.test/invite/tok_123?team=alpha&ref=mail"
	xssPayload := `<script>alert('xss')</script>`
	msg := emailtest.Render(t, r, inviteTpl, inviteProps{
		Inviter:   `Ada "Lovelace" O'Brien & Co`,
		Workspace: "Davao Builders 🚀",
		AcceptURL: acceptURL,
		Note:      xssPayload,
	})

	emailtest.RequireParts(t, msg)
	emailtest.RequireSubject(t, msg, "Join Davao Builders 🚀 on Place")
	emailtest.RequireLink(t, msg, acceptURL)
	emailtest.RequireLink(t, msg, "https://place.test/help")
	emailtest.RequireEscaped(t, msg.HTML, xssPayload)
	emailtest.RequireEscaped(t, msg.HTML, `Ada "Lovelace" O'Brien & Co`)
	emailtest.RequireNoUnescaped(t, msg.HTML, `<script>`)

	links := emailtest.Links(msg.HTML)
	if len(links) != 2 || links[0] != acceptURL || links[1] != "https://place.test/help" {
		t.Fatalf("Links = %q", links)
	}
	if !emailtest.HasLink(msg.HTML, acceptURL) || emailtest.HasLink(msg.HTML, "https://evil.test") {
		t.Fatalf("HasLink mismatch for %q", links)
	}

	// RenderByName works for untyped/dynamic template invocation.
	otp := emailtest.RenderByName(t, r, "no-subject", map[string]string{"code": "424242"})
	emailtest.RequireParts(t, otp)
	if otp.Subject != "" || !strings.Contains(otp.Text, "424242") {
		t.Fatalf("unexpected no-subject render: %+v", otp)
	}

	// Negative cases fail via testing.TB.
	unsafeMsg := emailtest.RenderByName(t, r, "unsafe", map[string]string{"raw": `<img src=x onerror=alert(1)>`})
	expectFatal(t, func(fake *fakeTB) {
		emailtest.RequireEscaped(fake, unsafeMsg.HTML, `<img src=x onerror=alert(1)>`)
	})
	expectFatal(t, func(fake *fakeTB) {
		emailtest.RequireNoUnescaped(fake, unsafeMsg.HTML, `<img src=x`)
	})
	expectFatal(t, func(fake *fakeTB) {
		emailtest.RequireEscaped(fake, msg.HTML, `<not-present-at-all>`)
	})
	expectFatal(t, func(fake *fakeTB) {
		emailtest.RequireEscaped(fake, msg.HTML, "plain-text-only")
	})

	htmlOnly := emailtest.RenderByName(t, r, "html-only", nil)
	expectFatal(t, func(fake *fakeTB) {
		emailtest.RequireParts(fake, htmlOnly)
	})
	expectFatal(t, func(fake *fakeTB) {
		emailtest.RequireLink(fake, msg, "https://place.test/missing")
	})
	expectFatal(t, func(fake *fakeTB) {
		emailtest.RequireSubject(fake, msg, "Wrong Subject")
	})
	// Link in HTML but missing from non-empty plain-text fails RequireLink.
	expectFatal(t, func(fake *fakeTB) {
		emailtest.RequireLink(fake, email.Message{
			HTML: `<a href="https://place.test/only-html">Click</a>`,
			Text: "Plain text without URL",
		}, "https://place.test/only-html")
	})
}

func TestParallelSafetyNoSharedGlobalState(t *testing.T) {
	t.Parallel()

	for i := range 8 {
		t.Run(fmt.Sprintf("tenant-%d", i), func(t *testing.T) {
			t.Parallel()
			r := emailtest.New(t, email.Config{Runtime: runtime.Config{Bundle: runtime.BundleBytes("entry-email.cjs", []byte(richEmailBundle))}})
			emailtest.RequireTemplates(t, r, "invite")

			url := fmt.Sprintf("https://place.test/invite/u-%d", i)
			msg := emailtest.RenderByName(t, r, "invite", map[string]any{
				"inviter":   fmt.Sprintf("User <%d>", i),
				"workspace": fmt.Sprintf("Team %d", i),
				"acceptUrl": url,
			})
			emailtest.RequireParts(t, msg)
			emailtest.RequireLink(t, msg, url)
			emailtest.RequireEscaped(t, msg.HTML, fmt.Sprintf("User <%d>", i))
		})
	}
}
