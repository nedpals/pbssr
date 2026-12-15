package emaildelivery

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net/mail"
	"net/textproto"
	"strings"

	"github.com/nedpals/playground/pbssr/email"
	"github.com/resend/resend-go/v3"
	gomail "github.com/wneessen/go-mail"
)

func subjectOrFallback(msg email.Message, fallback string) string {
	if strings.TrimSpace(msg.Subject) != "" {
		return msg.Subject
	}
	return fallback
}

// NewGoMailMessage maps a rendered email.Message into a wneessen/go-mail
// multipart/alternative message without connecting to an SMTP server.
//
// Callers own the separately supplied from/to addresses and the fallback
// subject used when the template omits Subject. Production code can serialize
// the message with Msg.WriteTo or hand it to a go-mail Client; tests serialize
// it to memory with Msg.WriteTo.
func NewGoMailMessage(from, to, fallbackSubject string, msg email.Message) (*gomail.Msg, error) {
	m := gomail.NewMsg()
	if err := m.From(from); err != nil {
		return nil, fmt.Errorf("go-mail: from address: %w", err)
	}
	if err := m.To(to); err != nil {
		return nil, fmt.Errorf("go-mail: to address: %w", err)
	}
	m.Subject(subjectOrFallback(msg, fallbackSubject))

	switch {
	case strings.TrimSpace(msg.Text) != "" && msg.HTML != "":
		m.SetBodyString(gomail.TypeTextPlain, msg.Text)
		m.AddAlternativeString(gomail.TypeTextHTML, msg.HTML)
	case msg.HTML != "":
		m.SetBodyString(gomail.TypeTextHTML, msg.HTML)
	case strings.TrimSpace(msg.Text) != "":
		m.SetBodyString(gomail.TypeTextPlain, msg.Text)
	default:
		return nil, errors.New("go-mail: rendered message has no body")
	}
	return m, nil
}

// BuildStdlibMIME composes an RFC 5322 multipart/alternative message using
// only the standard library (net/mail, mime, mime/multipart and
// mime/quotedprintable).
//
// Header values are validated before composition: CR/LF/control characters are
// rejected to prevent header injection, addresses are parsed with
// net/mail.ParseAddress, and Subject display names are RFC 2047 encoded.
// net/smtp is intentionally not imported here; when used for transport it is a
// frozen package and should carry TLS with explicit ServerName and a modern
// minimum version, with SMTP auth only over TLS.
func BuildStdlibMIME(from, to, fallbackSubject string, msg email.Message) ([]byte, error) {
	fromHeader, err := encodeAddress("From", from)
	if err != nil {
		return nil, err
	}
	toHeader, err := encodeAddress("To", to)
	if err != nil {
		return nil, err
	}
	subject := subjectOrFallback(msg, fallbackSubject)
	if err := validateHeaderValue("Subject", subject); err != nil {
		return nil, err
	}
	if msg.HTML == "" && strings.TrimSpace(msg.Text) == "" {
		return nil, errors.New("stdlib mime: rendered message has no body")
	}

	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	if strings.TrimSpace(msg.Text) != "" {
		if err := writeQuotedPrintablePart(mw, "text/plain", msg.Text); err != nil {
			return nil, err
		}
	}
	if msg.HTML != "" {
		if err := writeQuotedPrintablePart(mw, "text/html", msg.HTML); err != nil {
			return nil, err
		}
	}
	if err := mw.Close(); err != nil {
		return nil, fmt.Errorf("stdlib mime: close multipart: %w", err)
	}

	var out bytes.Buffer
	fmt.Fprintf(&out, "From: %s\r\n", fromHeader)
	fmt.Fprintf(&out, "To: %s\r\n", toHeader)
	fmt.Fprintf(&out, "Subject: %s\r\n", mime.QEncoding.Encode("utf-8", subject))
	fmt.Fprintf(&out, "MIME-Version: 1.0\r\n")
	fmt.Fprintf(&out, "Content-Type: multipart/alternative; boundary=%q\r\n\r\n", mw.Boundary())
	out.Write(body.Bytes())
	return out.Bytes(), nil
}

func encodeAddress(headerName, raw string) (string, error) {
	if err := validateHeaderValue(headerName, raw); err != nil {
		return "", err
	}
	addr, err := mail.ParseAddress(raw)
	if err != nil {
		return "", fmt.Errorf("stdlib mime: %s address: %w", headerName, err)
	}
	return addr.String(), nil
}

func validateHeaderValue(headerName, value string) error {
	if strings.ContainsAny(value, "\r\n\x00") {
		return fmt.Errorf("stdlib mime: %s contains a header control character", headerName)
	}
	return nil
}

func writeQuotedPrintablePart(mw *multipart.Writer, mediaType, content string) error {
	w, err := mw.CreatePart(textproto.MIMEHeader{
		"Content-Type":              {mime.FormatMediaType(mediaType, map[string]string{"charset": "utf-8"})},
		"Content-Transfer-Encoding": {"quoted-printable"},
	})
	if err != nil {
		return fmt.Errorf("stdlib mime: create %s part: %w", mediaType, err)
	}
	qp := quotedprintable.NewWriter(w)
	if _, err := io.WriteString(qp, content); err != nil {
		return fmt.Errorf("stdlib mime: write %s part: %w", mediaType, err)
	}
	if err := qp.Close(); err != nil {
		return fmt.Errorf("stdlib mime: close %s part: %w", mediaType, err)
	}
	return nil
}

// SendResend maps a rendered email.Message into a Resend SDK SendEmailRequest
// and sends it with the supplied client. Callers own the client (production can
// use resend.NewClient; tests can use resend.NewCustomClient with a fake
// http.RoundTripper and a non-network base URL).
//
// From, recipient, and fallback subject are supplied separately from the
// rendered template. Errors from rendering should be handled before calling
// this function, and any delivery error returned here should be propagated
// without rerendering unless application policy explicitly retries.
func SendResend(
	ctx context.Context,
	client *resend.Client,
	from, to, fallbackSubject string,
	msg email.Message,
) (*resend.SendEmailResponse, error) {
	if client == nil {
		return nil, errors.New("resend: nil client")
	}
	return client.Emails.SendWithContext(ctx, &resend.SendEmailRequest{
		From:    from,
		To:      []string{to},
		Subject: subjectOrFallback(msg, fallbackSubject),
		Html:    msg.HTML,
		Text:    msg.Text,
	})
}
