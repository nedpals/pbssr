package emaildelivery_test

import (
	"bytes"
	"mime"
	"net/mail"
	"testing"

	"github.com/nedpals/playground/pbssr/email"
	"github.com/nedpals/playground/pbssr/email/emailtest"
	emaildelivery "github.com/nedpals/playground/pbssr/examples/email-delivery"
)

func TestGoMailSerializesMultipartAlternativeOffline(t *testing.T) {
	r := newFixtureRenderer(t)
	rendered := renderWelcome(t, r)

	msg, err := emaildelivery.NewGoMailMessage(fixtureFrom, fixtureTo, "Fallback subject", rendered)
	if err != nil {
		t.Fatalf("NewGoMailMessage: %v", err)
	}
	var wire bytes.Buffer
	n, err := msg.WriteTo(&wire)
	if err != nil {
		t.Fatalf("Msg.WriteTo: %v", err)
	}
	if n == 0 || n != int64(wire.Len()) {
		t.Fatalf("WriteTo reported %d bytes, wrote %d", n, wire.Len())
	}

	header, parts := parseAlternativeMIME(t, wire.Bytes())
	dec := new(mime.WordDecoder)
	subject, err := dec.DecodeHeader(header.Get("Subject"))
	if err != nil {
		t.Fatalf("decode Subject: %v", err)
	}
	if subject != rendered.Subject {
		t.Fatalf("decoded Subject = %q, want %q", subject, rendered.Subject)
	}
	fromHeader, err := dec.DecodeHeader(header.Get("From"))
	if err != nil {
		t.Fatalf("decode From: %v", err)
	}
	from, err := mail.ParseAddress(fromHeader)
	if err != nil || from.Address != "newsletter@example.test" || from.Name != "Davao Café" {
		t.Fatalf("From = %+v (err=%v)", from, err)
	}
	toHeader, err := dec.DecodeHeader(header.Get("To"))
	if err != nil {
		t.Fatalf("decode To: %v", err)
	}
	to, err := mail.ParseAddress(toHeader)
	if err != nil || to.Address != "member@example.test" || to.Name != "Dagul" {
		t.Fatalf("To = %+v (err=%v)", to, err)
	}

	byType := partsByMediaType(t, parts)
	if len(byType) != 2 {
		t.Fatalf("MIME part types = %v, want text/plain and text/html", byType)
	}
	roundTripped := email.Message{
		Subject: subject,
		HTML:    byType["text/html"].Body,
		Text:    byType["text/plain"].Body,
	}
	if roundTripped.HTML != rendered.HTML || normalizeNewlines(roundTripped.Text) != normalizeNewlines(rendered.Text) {
		t.Fatalf("go-mail MIME parts changed rendered bodies:\nhtml=%q\ntext=%q", roundTripped.HTML, roundTripped.Text)
	}
	requireRoundTrippedMessage(t, roundTripped)
}

func TestGoMailSubjectFallbackAndAddressValidation(t *testing.T) {
	r := newFixtureRenderer(t)
	rendered, err := r.Render(emailtest.Context(t), "no-subject", map[string]any{"code": "424242"})
	if err != nil {
		t.Fatalf("render no-subject: %v", err)
	}
	msg, err := emaildelivery.NewGoMailMessage(fixtureFrom, fixtureTo, "Your Davao Café verification code", rendered)
	if err != nil {
		t.Fatalf("NewGoMailMessage: %v", err)
	}
	var wire bytes.Buffer
	if _, err := msg.WriteTo(&wire); err != nil {
		t.Fatalf("Msg.WriteTo: %v", err)
	}
	header, _ := parseAlternativeMIME(t, wire.Bytes())
	subject, err := new(mime.WordDecoder).DecodeHeader(header.Get("Subject"))
	if err != nil || subject != "Your Davao Café verification code" {
		t.Fatalf("decoded fallback Subject = %q (err=%v)", subject, err)
	}

	if _, err := emaildelivery.NewGoMailMessage("Sender <newsletter@example.test>\r\nBcc: attacker@example.test", fixtureTo, "Hello", rendered); err == nil {
		t.Fatal("expected invalid From error")
	}
	if _, err := emaildelivery.NewGoMailMessage(fixtureFrom, "member@example.test\nBcc: attacker@example.test", "Hello", rendered); err == nil {
		t.Fatal("expected invalid To error")
	}
}
