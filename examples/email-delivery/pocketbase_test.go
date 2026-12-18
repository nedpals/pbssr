package emaildelivery_test

import (
	"errors"
	"net/mail"
	"strings"
	"testing"

	"github.com/nedpals/playground/pbssr/email"
	"github.com/nedpals/playground/pbssr/email/emailtest"
	pbadapter "github.com/nedpals/playground/pbssr/pocketbase"
	"github.com/nedpals/playground/pbssr/runtime"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tests"
	"github.com/pocketbase/pocketbase/tools/mailer"
)

func newPocketBaseMailer(t *testing.T) (*tests.TestApp, *pbadapter.Mailer) {
	t.Helper()
	app, err := tests.NewTestApp(t.TempDir())
	if err != nil {
		t.Fatalf("tests.NewTestApp: %v", err)
	}
	t.Cleanup(app.Cleanup)
	app.Settings().Meta.SenderAddress = "newsletter@example.test"
	app.Settings().Meta.SenderName = "Davao Café"

	m := pbadapter.NewMailer(app, pbadapter.MailerConfig{
		Email: email.Config{
			Runtime: runtime.Config{Execution: runtime.Fresh(), Bundle: runtime.BundleBytes("entry-email.cjs", []byte(fixtureBundle))},
		},
	})
	t.Cleanup(func() { _ = m.Close() })
	return app, m
}

func TestPocketBaseFakeMailerMappingAndDeliveryErrors(t *testing.T) {
	app, m := newPocketBaseMailer(t)
	ctx := emailtest.Context(t)
	if err := m.Renderer().ValidateTemplates(ctx, welcomeEmail.Name, "no-subject"); err != nil {
		t.Fatalf("ValidateTemplates: %v", err)
	}

	recipient := mail.Address{Name: "Dagul", Address: "member@example.test"}
	beforeRenders := m.Renderer().Stats().TotalRenders
	if err := m.Send(ctx, &mailer.Message{To: []mail.Address{recipient}}, welcomeEmail.Name, welcomeProps{
		Name: "Ada <Admin> & José",
		URL:  fixtureURL,
	}); err != nil {
		t.Fatalf("Send welcome: %v", err)
	}
	if delta := m.Renderer().Stats().TotalRenders - beforeRenders; delta != 1 {
		t.Fatalf("renderer calls during Send = %d, want 1", delta)
	}
	if app.TestMailer.TotalSend() != 1 {
		t.Fatalf("fake deliveries = %d, want 1", app.TestMailer.TotalSend())
	}
	sent := app.TestMailer.LastMessage()
	if sent.From.Address != "newsletter@example.test" || sent.From.Name != "Davao Café" {
		t.Fatalf("From = %+v", sent.From)
	}
	if len(sent.To) != 1 || sent.To[0] != recipient {
		t.Fatalf("To = %+v, want separately supplied %+v", sent.To, recipient)
	}
	requireRoundTrippedMessage(t, email.Message{
		Subject: sent.Subject,
		HTML:    sent.HTML,
		Text:    sent.Text,
	})

	// Preserve the application-owned subject when the template omits one.
	fallback := &mailer.Message{
		To:      []mail.Address{recipient},
		Subject: "Your Place verification code",
	}
	if err := m.Send(ctx, fallback, "no-subject", map[string]any{"code": "424242"}); err != nil {
		t.Fatalf("Send no-subject: %v", err)
	}
	if app.TestMailer.TotalSend() != 2 {
		t.Fatalf("fake deliveries = %d, want 2", app.TestMailer.TotalSend())
	}
	sent = app.TestMailer.LastMessage()
	if sent.Subject != "Your Place verification code" {
		t.Fatalf("preserved subject = %q", sent.Subject)
	}
	if !strings.Contains(sent.HTML, "<strong>424242</strong>") || !strings.Contains(sent.Text, "424242") {
		t.Fatalf("mapped fallback message = %+v", sent)
	}

	// Renderer errors prevent delivery.
	beforeSends := app.TestMailer.TotalSend()
	err := m.Send(ctx, &mailer.Message{To: []mail.Address{recipient}}, "missing-template", nil)
	if !errors.Is(err, email.ErrTemplateNotFound) {
		t.Fatalf("missing template err = %v, want email.ErrTemplateNotFound", err)
	}
	if app.TestMailer.TotalSend() != beforeSends {
		t.Fatal("renderer error still delivered an email")
	}

	// A delivery error propagates without rerendering.
	deliveryErr := errors.New("smtp unavailable")
	app.OnMailerSend().BindFunc(func(*core.MailerEvent) error { return deliveryErr })
	beforeSends = app.TestMailer.TotalSend()
	beforeRenders = m.Renderer().Stats().TotalRenders
	err = m.Send(ctx, &mailer.Message{To: []mail.Address{recipient}}, welcomeEmail.Name, welcomeProps{
		Name: "Ada <Admin> & José",
		URL:  fixtureURL,
	})
	if !errors.Is(err, deliveryErr) {
		t.Fatalf("delivery err = %v, want %v", err, deliveryErr)
	}
	if delta := m.Renderer().Stats().TotalRenders - beforeRenders; delta != 1 {
		t.Fatalf("renderer calls during failed delivery = %d, want 1 (no rerender)", delta)
	}
	if app.TestMailer.TotalSend() != beforeSends {
		t.Fatal("TestMailer.Send ran despite OnMailerSend failure")
	}
}
