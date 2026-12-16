package emailtest_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/mail"
	"net/textproto"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/nedpals/playground/pbssr/email"
	"github.com/nedpals/playground/pbssr/email/emailtest"
	"github.com/nedpals/playground/pbssr/runtime"
)

// TestExamplePrebuiltTestdataBundle demonstrates testing the real prebuilt
// bundle at pbssr/email/testdata/bundle with typed email.Template[P] and
// ValidateTemplates without Node, browser, or mail delivery.
func TestExamplePrebuiltTestdataBundle(t *testing.T) {
	t.Parallel()

	type welcomeProps struct {
		Name string `json:"name"`
	}
	welcomeTpl := email.NewTemplate[welcomeProps]("welcome")

	t.Run("via prebuilt file", func(t *testing.T) {
		t.Parallel()
		r := emailtest.New(t, email.Config{
			Runtime: runtime.Config{Bundle: runtime.BundleFile(filepath.Join("..", "testdata", "bundle", "server", "entry-email.cjs"))},
		})
		emailtest.RequireTemplates(t, r, welcomeTpl.Name)

		msg := emailtest.Render(t, r, welcomeTpl, welcomeProps{Name: "Ada"})
		emailtest.RequireParts(t, msg)
		emailtest.RequireSubject(t, msg, "Welcome Ada")
		if msg.HTML != "<h1>Hello Ada</h1>" || msg.Text != "Hello Ada" {
			t.Fatalf("unexpected message: %+v", msg)
		}
	})

	t.Run("via fs.FS", func(t *testing.T) {
		t.Parallel()
		r := emailtest.New(t, email.Config{
			Runtime: runtime.Config{Bundle: runtime.BundleFS(os.DirFS("../testdata/bundle"), "server/entry-email.cjs")},
		})
		emailtest.RequireTemplates(t, r, welcomeTpl.Name)

		msg := emailtest.Render(t, r, welcomeTpl, welcomeProps{Name: "Grace"})
		emailtest.RequireParts(t, msg)
		emailtest.RequireSubject(t, msg, "Welcome Grace")
		if !strings.Contains(msg.HTML, "Hello Grace") || !strings.Contains(msg.Text, "Hello Grace") {
			t.Fatalf("unexpected message: %+v", msg)
		}
	})
}

// fakeDelivery demonstrates an application-owned delivery boundary separate
// from pbssr/email rendering (no SMTP, provider SDK, or network needed).
type outboundMail struct {
	From    string
	To      string
	Subject string
	RawMIME []byte
}

type fakeMailer struct {
	sent    []outboundMail
	failErr error
	calls   atomic.Int32
}

func (m *fakeMailer) Send(_ context.Context, mail outboundMail) error {
	m.calls.Add(1)
	if m.failErr != nil {
		return m.failErr
	}
	m.sent = append(m.sent, mail)
	return nil
}

// buildAlternativeMIME serializes an email.Message + separately supplied
// addressing/fallback subject into a standard RFC 5322 multipart/alternative
// payload using only the Go standard library.
func buildAlternativeMIME(from, to, subject string, msg email.Message) ([]byte, error) {
	if strings.ContainsAny(from+to+subject, "\r\n") {
		return nil, errors.New("mail header contains CR/LF")
	}
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)

	var out bytes.Buffer
	fmt.Fprintf(&out, "From: %s\r\n", from)
	fmt.Fprintf(&out, "To: %s\r\n", to)
	fmt.Fprintf(&out, "Subject: %s\r\n", mime.QEncoding.Encode("utf-8", subject))
	fmt.Fprintf(&out, "MIME-Version: 1.0\r\n")
	fmt.Fprintf(&out, "Content-Type: multipart/alternative; boundary=%q\r\n\r\n", mw.Boundary())

	if msg.Text != "" {
		w, err := mw.CreatePart(textproto.MIMEHeader{
			"Content-Type": {"text/plain; charset=utf-8"},
		})
		if err != nil {
			return nil, err
		}
		if _, err := io.WriteString(w, msg.Text); err != nil {
			return nil, err
		}
	}
	w, err := mw.CreatePart(textproto.MIMEHeader{
		"Content-Type": {"text/html; charset=utf-8"},
	})
	if err != nil {
		return nil, err
	}
	if _, err := io.WriteString(w, msg.HTML); err != nil {
		return nil, err
	}
	if err := mw.Close(); err != nil {
		return nil, err
	}
	out.Write(body.Bytes())
	return out.Bytes(), nil
}

// TestExampleOfflineMailerInteroperabilityBoundary demonstrates the separation
// between Goja rendering (email.Renderer + emailtest) and application-owned
// subject fallback, stdlib MIME serialization, and fake delivery:
//   - real Goja render -> subject fallback -> MIME multipart/alternative round-trip
//   - renderer error prevents delivery
//   - delivery error propagates without rerendering
func TestExampleOfflineMailerInteroperabilityBoundary(t *testing.T) {
	t.Parallel()

	r := emailtest.New(t, email.Config{Runtime: runtime.Config{Bundle: runtime.BundleBytes("entry-email.cjs", []byte(richEmailBundle))}})
	emailtest.RequireTemplates(t, r, "invite", "no-subject")

	sendNotification := func(ctx context.Context, mailer *fakeMailer, templateName string, props any, recipient, fallbackSubject string) error {
		msg, err := r.Render(ctx, templateName, props)
		if err != nil {
			return err
		}
		subject := msg.Subject
		if strings.TrimSpace(subject) == "" {
			subject = fallbackSubject
		}
		rawMIME, err := buildAlternativeMIME("noreply@place.test", recipient, subject, msg)
		if err != nil {
			return err
		}
		return mailer.Send(ctx, outboundMail{
			From:    "noreply@place.test",
			To:      recipient,
			Subject: subject,
			RawMIME: rawMIME,
		})
	}

	ctx := emailtest.Context(t)

	// 1. Successful render with Unicode, escaped HTML, link, and missing optional field -> MIME round-trip.
	mailer := &fakeMailer{}
	acceptURL := "https://place.test/invite/xyz?org=davao"
	if err := sendNotification(ctx, mailer, "invite", map[string]any{
		"inviter":   "José <Admin>",
		"workspace": "Davao Café",
		"acceptUrl": acceptURL,
		// optional "note" omitted
	}, "member@example.test", "Fallback Subject"); err != nil {
		t.Fatalf("sendNotification(invite): %v", err)
	}
	if len(mailer.sent) != 1 {
		t.Fatalf("sent count = %d, want 1", len(mailer.sent))
	}

	parsed, err := mail.ReadMessage(bytes.NewReader(mailer.sent[0].RawMIME))
	if err != nil {
		t.Fatalf("mail.ReadMessage: %v", err)
	}
	dec := new(mime.WordDecoder)
	decodedSubject, err := dec.DecodeHeader(parsed.Header.Get("Subject"))
	if err != nil || decodedSubject != "Join Davao Café on Place" {
		t.Fatalf("decoded Subject = %q (err=%v)", decodedSubject, err)
	}
	if parsed.Header.Get("To") != "member@example.test" {
		t.Fatalf("To = %q", parsed.Header.Get("To"))
	}

	mediaType, params, err := mime.ParseMediaType(parsed.Header.Get("Content-Type"))
	if err != nil || mediaType != "multipart/alternative" {
		t.Fatalf("Content-Type = %q (err=%v)", parsed.Header.Get("Content-Type"), err)
	}
	mr := multipart.NewReader(parsed.Body, params["boundary"])
	parts := map[string]string{}
	for {
		p, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("NextPart: %v", err)
		}
		b, err := io.ReadAll(p)
		if err != nil {
			t.Fatalf("ReadAll part: %v", err)
		}
		mt, _, _ := mime.ParseMediaType(p.Header.Get("Content-Type"))
		parts[mt] = string(b)
	}

	roundTripped := email.Message{
		Subject: decodedSubject,
		HTML:    parts["text/html"],
		Text:    parts["text/plain"],
	}
	emailtest.RequireParts(t, roundTripped)
	emailtest.RequireLink(t, roundTripped, acceptURL)
	emailtest.RequireEscaped(t, roundTripped.HTML, "José <Admin>")

	// 2. Application-owned subject fallback when template omits Subject.
	if err := sendNotification(ctx, mailer, "no-subject", map[string]any{"code": "112233"}, "otp@example.test", "Your verification code"); err != nil {
		t.Fatalf("sendNotification(no-subject): %v", err)
	}
	if got := mailer.sent[1].Subject; got != "Your verification code" {
		t.Fatalf("fallback subject = %q, want %q", got, "Your verification code")
	}

	// 3. Renderer error prevents delivery.
	beforeCalls := mailer.calls.Load()
	err = sendNotification(ctx, mailer, "missing-template", nil, "user@example.test", "Fallback")
	if !errors.Is(err, email.ErrTemplateNotFound) {
		t.Fatalf("unknown template err = %v, want email.ErrTemplateNotFound", err)
	}
	if mailer.calls.Load() != beforeCalls {
		t.Fatal("delivery was invoked despite renderer error")
	}

	// 4. Delivery error propagates without rerendering.
	deliveryErr := errors.New("smtp connection refused")
	failingMailer := &fakeMailer{failErr: deliveryErr}
	beforeRenders := r.Stats().TotalRenders
	err = sendNotification(ctx, failingMailer, "no-subject", map[string]any{"code": "999999"}, "user@example.test", "Code")
	if !errors.Is(err, deliveryErr) {
		t.Fatalf("delivery err = %v, want %v", err, deliveryErr)
	}
	if failingMailer.calls.Load() != 1 {
		t.Fatalf("delivery calls = %d, want 1", failingMailer.calls.Load())
	}
	if delta := r.Stats().TotalRenders - beforeRenders; delta != 1 {
		t.Fatalf("renders during failed delivery = %d, want 1 (no implicit rerender)", delta)
	}
}
