package pocketbase_test

import (
	"context"
	"errors"
	"net/mail"
	"os"
	"path/filepath"
	"testing"

	"github.com/nedpals/playground/pbssr/email"
	pbadapter "github.com/nedpals/playground/pbssr/pocketbase"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tests"
	"github.com/pocketbase/pocketbase/tools/mailer"
)

const testMailerBundle = `
globalThis.__PB_EMAIL__ = {
	render(name, props) {
		props = props || {};
		if (name === "otp") {
			return {
				html: "<p>" + props.siteName + ": " + props.code + " (" + props.origin + ")</p>",
				text: props.siteName + ": " + props.code,
				subject: props.code + " is your " + props.siteName + " code",
			};
		}
		if (name === "no-subject") {
			return {
				html: "<p>Hi " + (props.name || "there") + "</p>",
				text: "Hi " + (props.name || "there"),
			};
		}
		throw Object.assign(new Error("no such template"), {code: "PBSSR_EMAIL_TEMPLATE_NOT_FOUND"});
	},
	list() {
		return [{ name: "otp" }, { name: "no-subject" }];
	}
};
`

func writeTestMailerDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	p := filepath.Join(dir, "server", "email", "entry-email.cjs")
	if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(testMailerBundle), 0600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestMailerEagerInitAndDefaultsMerging(t *testing.T) {
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	defer app.Cleanup()

	dir := writeTestMailerDir(t)
	m := pbadapter.NewMailer(app, pbadapter.MailerConfig{
		PublicDir: dir,
		Defaults: func(a core.App) map[string]any {
			return map[string]any{
				"siteName": "Acme",
				"origin":   "https://acme.test",
				"code":     "DEFAULT",
			}
		},
	})

	ctx := context.Background()

	// Works immediately without OnServe; map[string]any overrides Defaults.
	msg, err := m.Render(ctx, "otp", map[string]any{"code": "999111"})
	if err != nil {
		t.Fatalf("Render(map): %v", err)
	}
	if msg.HTML != "<p>Acme: 999111 (https://acme.test)</p>" {
		t.Fatalf("unexpected map HTML: %q", msg.HTML)
	}
	if msg.Subject != "999111 is your Acme code" {
		t.Fatalf("unexpected map Subject: %q", msg.Subject)
	}

	// Go struct props with json tags also merge over Defaults.
	type otpProps struct {
		Code     string `json:"code"`
		SiteName string `json:"siteName"`
	}
	msg, err = m.Render(ctx, "otp", otpProps{Code: "424242", SiteName: "OverrideCo"})
	if err != nil {
		t.Fatalf("Render(struct): %v", err)
	}
	if msg.HTML != "<p>OverrideCo: 424242 (https://acme.test)</p>" {
		t.Fatalf("unexpected struct HTML: %q", msg.HTML)
	}

	// Nil props still receive Defaults.
	msg, err = m.Render(ctx, "otp", nil)
	if err != nil {
		t.Fatalf("Render(nil): %v", err)
	}
	if msg.HTML != "<p>Acme: DEFAULT (https://acme.test)</p>" {
		t.Fatalf("unexpected nil-props HTML: %q", msg.HTML)
	}
}

func TestMailerPopulateSubjectAndErrors(t *testing.T) {
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	defer app.Cleanup()

	dir := writeTestMailerDir(t)
	m := pbadapter.NewMailer(app, pbadapter.MailerConfig{
		PublicDir: dir,
		Defaults: func(core.App) map[string]any {
			return map[string]any{"siteName": "Acme", "origin": "https://acme.test"}
		},
	})

	ctx := context.Background()

	// Non-empty template Subject overwrites caller Subject.
	msg1 := &mailer.Message{Subject: "Old Subject"}
	if err := m.Populate(ctx, msg1, "otp", map[string]any{"code": "111222"}); err != nil {
		t.Fatalf("Populate(otp): %v", err)
	}
	if msg1.Subject != "111222 is your Acme code" || msg1.HTML == "" || msg1.Text == "" {
		t.Fatalf("unexpected Populate(otp) result: %+v", msg1)
	}

	// Empty template Subject preserves caller Subject.
	msg2 := &mailer.Message{Subject: "Keep Me"}
	if err := m.Populate(ctx, msg2, "no-subject", map[string]any{"name": "Ned"}); err != nil {
		t.Fatalf("Populate(no-subject): %v", err)
	}
	if msg2.Subject != "Keep Me" || msg2.HTML != "<p>Hi Ned</p>" || msg2.Text != "Hi Ned" {
		t.Fatalf("unexpected Populate(no-subject) result: %+v", msg2)
	}

	// Unknown template fails loudly with ErrTemplateNotFound.
	if err := m.Populate(ctx, &mailer.Message{}, "missing", nil); !errors.Is(err, email.ErrTemplateNotFound) {
		t.Fatalf("expected ErrTemplateNotFound, got %v", err)
	}

	// Missing bundle fails loudly with ErrBundleNotFound.
	missingMailer := pbadapter.NewMailer(app, pbadapter.MailerConfig{
		PublicDir: t.TempDir(),
	})
	if err := missingMailer.Populate(ctx, &mailer.Message{}, "otp", nil); !errors.Is(err, email.ErrBundleNotFound) {
		t.Fatalf("expected ErrBundleNotFound, got %v", err)
	}
}

func TestMailerSendAndOnTerminate(t *testing.T) {
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	defer app.Cleanup()

	app.Settings().Meta.SenderAddress = "noreply@acme.test"
	app.Settings().Meta.SenderName = "Acme Mailer"

	dir := writeTestMailerDir(t)
	m := pbadapter.NewMailer(app, pbadapter.MailerConfig{
		PublicDir: dir,
		Defaults: func(core.App) map[string]any {
			return map[string]any{"siteName": "Acme", "origin": "https://acme.test"}
		},
	})

	ctx := context.Background()
	msg := &mailer.Message{
		To: []mail.Address{{Address: "user@example.com"}},
	}
	if err := m.Send(ctx, msg, "otp", map[string]any{"code": "777888"}); err != nil {
		t.Fatalf("Send: %v", err)
	}

	if app.TestMailer.TotalSend() != 1 {
		t.Fatalf("expected 1 sent email, got %d", app.TestMailer.TotalSend())
	}
	sent := app.TestMailer.LastMessage()
	if sent.From.Address != "noreply@acme.test" || sent.From.Name != "Acme Mailer" {
		t.Fatalf("unexpected From: %+v", sent.From)
	}
	if sent.Subject != "777888 is your Acme code" || sent.HTML != "<p>Acme: 777888 (https://acme.test)</p>" {
		t.Fatalf("unexpected sent message: %+v", sent)
	}

	// Trigger OnTerminate and confirm the underlying email.Renderer is closed.
	termEvent := &core.TerminateEvent{App: app}
	if err := app.OnTerminate().Trigger(termEvent, func(e *core.TerminateEvent) error { return nil }); err != nil {
		t.Fatalf("OnTerminate.Trigger: %v", err)
	}
	if _, err := m.Render(ctx, "otp", nil); !errors.Is(err, email.ErrClosed) {
		t.Fatalf("expected ErrClosed after OnTerminate, got %v", err)
	}
}
