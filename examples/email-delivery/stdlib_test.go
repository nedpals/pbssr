package emaildelivery_test

import (
	"bytes"
	"mime"
	"net/mail"
	"strings"
	"testing"

	"github.com/nedpals/playground/pbssr/email"
	"github.com/nedpals/playground/pbssr/email/emailtest"
	emaildelivery "github.com/nedpals/playground/pbssr/examples/email-delivery"
)

func TestStdlibMIMECompositionRoundTripAndSafeHeaders(t *testing.T) {
	r := newFixtureRenderer(t)
	rendered := renderWelcome(t, r)

	raw, err := emaildelivery.BuildStdlibMIME(fixtureFrom, fixtureTo, "Fallback subject", rendered)
	if err != nil {
		t.Fatalf("BuildStdlibMIME: %v", err)
	}
	if bytes.Index(raw, []byte("\r\n\r\n")) < 0 {
		t.Fatal("serialized MIME has no header/body separator")
	}
	headerBlock := raw[:bytes.Index(raw, []byte("\r\n\r\n"))]
	for i, b := range headerBlock {
		if b >= 0x80 {
			t.Fatalf("raw header byte[%d] = 0x%x is not ASCII", i, b)
		}
	}

	header, parts := parseAlternativeMIME(t, raw)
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
	for _, mediaType := range []string{"text/plain", "text/html"} {
		part, ok := byType[mediaType]
		if !ok {
			t.Fatalf("missing MIME part %q", mediaType)
		}
		if !strings.EqualFold(part.Params["charset"], "utf-8") {
			t.Fatalf("%s charset = %q, want utf-8", mediaType, part.Params["charset"])
		}
		if !strings.EqualFold(part.Header.Get("Content-Transfer-Encoding"), "quoted-printable") {
			t.Fatalf("%s transfer encoding = %q, want quoted-printable", mediaType, part.Header.Get("Content-Transfer-Encoding"))
		}
	}
	roundTripped := email.Message{
		Subject: subject,
		HTML:    byType["text/html"].Body,
		Text:    byType["text/plain"].Body,
	}
	if roundTripped.HTML != rendered.HTML || normalizeNewlines(roundTripped.Text) != normalizeNewlines(rendered.Text) {
		t.Fatalf("MIME parts changed rendered bodies:\nhtml=%q\ntext=%q", roundTripped.HTML, roundTripped.Text)
	}
	requireRoundTrippedMessage(t, roundTripped)
}

func TestStdlibMIMERejectsUnsafeHeaders(t *testing.T) {
	base := email.Message{Subject: "Hello", HTML: "<p>ok</p>", Text: "ok"}
	for _, tc := range []struct {
		name            string
		from            string
		to              string
		fallbackSubject string
		messageSubject  string
	}{
		{name: "template subject CRLF", from: fixtureFrom, to: fixtureTo, fallbackSubject: "Fallback", messageSubject: "Hello\r\nBcc: attacker@example.test"},
		{name: "template subject LF", from: fixtureFrom, to: fixtureTo, fallbackSubject: "Fallback", messageSubject: "Hello\nBcc: attacker@example.test"},
		{name: "fallback subject CRLF", from: fixtureFrom, to: fixtureTo, fallbackSubject: "Hello\r\nBcc: attacker@example.test"},
		{name: "fallback subject LF", from: fixtureFrom, to: fixtureTo, fallbackSubject: "Hello\nBcc: attacker@example.test"},
		{name: "from CRLF", from: "Sender <newsletter@example.test>\r\nBcc: attacker@example.test", to: fixtureTo, fallbackSubject: "Hello"},
		{name: "to LF", from: fixtureFrom, to: "member@example.test\nBcc: attacker@example.test", fallbackSubject: "Hello"},
		{name: "invalid from", from: "not-an-address", to: fixtureTo, fallbackSubject: "Hello"},
		{name: "invalid to", from: fixtureFrom, to: "not-an-address", fallbackSubject: "Hello"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rendered := base
			rendered.Subject = tc.messageSubject
			raw, err := emaildelivery.BuildStdlibMIME(tc.from, tc.to, tc.fallbackSubject, rendered)
			if err == nil {
				t.Fatalf("BuildStdlibMIME succeeded unexpectedly: %q", raw)
			}
			if raw != nil {
				t.Fatalf("BuildStdlibMIME returned bytes on error: %q", raw)
			}
		})
	}
}

func TestStdlibMIMESubjectFallbackAndOptionalText(t *testing.T) {
	r := newFixtureRenderer(t)
	ctx := emailtest.Context(t)
	msg, err := r.Render(ctx, "no-subject", map[string]any{"code": "0042<&>"})
	if err != nil {
		t.Fatalf("render no-subject: %v", err)
	}
	emailtest.RequireParts(t, msg)
	emailtest.RequireEscaped(t, msg.HTML, "0042<&>")

	raw, err := emaildelivery.BuildStdlibMIME(fixtureFrom, fixtureTo, "Your Davao Café verification code", msg)
	if err != nil {
		t.Fatalf("BuildStdlibMIME fallback: %v", err)
	}
	header, parts := parseAlternativeMIME(t, raw)
	subject, err := new(mime.WordDecoder).DecodeHeader(header.Get("Subject"))
	if err != nil || subject != "Your Davao Café verification code" {
		t.Fatalf("decoded fallback Subject = %q (err=%v)", subject, err)
	}
	byType := partsByMediaType(t, parts)
	if !strings.Contains(byType["text/plain"].Body, "0042<&>") {
		t.Fatalf("plain text = %q", byType["text/plain"].Body)
	}
	emailtest.RequireEscaped(t, byType["text/html"].Body, "0042<&>")

	// Empty Text is optional: the HTML alternative still serializes on its own.
	htmlOnly := email.Message{Subject: "HTML only", HTML: "<p>Hello</p>"}
	raw, err = emaildelivery.BuildStdlibMIME(fixtureFrom, fixtureTo, "Fallback", htmlOnly)
	if err != nil {
		t.Fatalf("BuildStdlibMIME html-only: %v", err)
	}
	_, parts = parseAlternativeMIME(t, raw)
	byType = partsByMediaType(t, parts)
	if len(byType) != 1 || byType["text/html"].Body != "<p>Hello</p>" {
		t.Fatalf("html-only parts = %+v", byType)
	}
}
