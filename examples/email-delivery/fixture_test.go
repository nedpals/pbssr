package emaildelivery_test

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net/mail"
	"net/textproto"
	"strings"
	"testing"

	"github.com/nedpals/playground/pbssr/email"
	"github.com/nedpals/playground/pbssr/email/emailtest"
	"github.com/nedpals/playground/pbssr/runtime"
)

type welcomeProps struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}

var welcomeEmail = email.NewTemplate[welcomeProps]("welcome")

const (
	fixtureFrom = "Davao Café <newsletter@example.test>"
	fixtureTo   = "Dagul <member@example.test>"
	fixtureURL  = "https://place.test/start?org=davao&lang=fil"
)

const fixtureBundle = `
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
		if (name === "welcome") {
			return {
				subject: "Welcome " + props.name + " to Davao Café",
				html: '<!doctype html><html><body><h1>Hello ' + escapeHtml(props.name) + '</h1><p><a href="' + escapeHtml(props.url) + '">Start</a></p></body></html>',
				text: "Hello " + props.name + "\nStart: " + props.url,
			};
		}
		if (name === "no-subject") {
			return {
				html: "<p>Your code is <strong>" + escapeHtml(props.code) + "</strong></p>",
				text: "Your code is " + props.code,
			};
		}
		throw Object.assign(new Error("no such template: " + name), {
			code: "PBSSR_EMAIL_TEMPLATE_NOT_FOUND",
		});
	},
	list() {
		return [{ name: "welcome" }, { name: "no-subject" }];
	},
};
`

func newFixtureRenderer(t *testing.T) *email.Renderer {
	t.Helper()
	r := emailtest.New(t, email.Config{
		Runtime: runtime.Config{Execution: runtime.Fresh(), Bundle: runtime.BundleBytes("entry-email.cjs", []byte(fixtureBundle))},
	})
	emailtest.RequireTemplates(t, r, welcomeEmail.Name, "no-subject")
	return r
}

func renderWelcome(t *testing.T, r *email.Renderer) email.Message {
	t.Helper()
	msg, err := r.Render(emailtest.Context(t), welcomeEmail.Name, welcomeProps{
		Name: "Ada <Admin> & José",
		URL:  fixtureURL,
	})
	if err != nil {
		t.Fatalf("render welcome: %v", err)
	}
	emailtest.RequireParts(t, msg)
	emailtest.RequireLink(t, msg, fixtureURL)
	emailtest.RequireEscaped(t, msg.HTML, "Ada <Admin> & José")
	if !strings.Contains(msg.Text, "Ada <Admin> & José") {
		t.Fatalf("plain-text body missing raw name: %q", msg.Text)
	}
	return msg
}

func requireRoundTrippedMessage(t *testing.T, msg email.Message) {
	t.Helper()
	emailtest.RequireParts(t, msg)
	emailtest.RequireLink(t, msg, fixtureURL)
	emailtest.RequireEscaped(t, msg.HTML, "Ada <Admin> & José")
	if !strings.Contains(msg.Subject, "Davao Café") {
		t.Fatalf("subject missing Unicode: %q", msg.Subject)
	}
	if !strings.Contains(msg.Text, "Ada <Admin> & José") {
		t.Fatalf("text missing Unicode: %q", msg.Text)
	}
}

type parsedMIMEPart struct {
	Header    textproto.MIMEHeader
	MediaType string
	Params    map[string]string
	Body      string
}

func parseAlternativeMIME(t *testing.T, raw []byte) (mail.Header, []parsedMIMEPart) {
	t.Helper()
	parsed, err := mail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("mail.ReadMessage: %v", err)
	}
	mediaType, params, err := mime.ParseMediaType(parsed.Header.Get("Content-Type"))
	if err != nil {
		t.Fatalf("parse Content-Type: %v", err)
	}
	if mediaType != "multipart/alternative" {
		t.Fatalf("Content-Type = %q, want multipart/alternative", mediaType)
	}
	boundary := params["boundary"]
	if boundary == "" {
		t.Fatal("multipart/alternative missing boundary")
	}

	var parts []parsedMIMEPart
	mr := multipart.NewReader(parsed.Body, boundary)
	for {
		part, err := mr.NextRawPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("multipart.NextRawPart: %v", err)
		}
		body, err := readMIMEPartBody(part)
		if err != nil {
			t.Fatalf("read MIME part: %v", err)
		}
		partType, partParams, err := mime.ParseMediaType(part.Header.Get("Content-Type"))
		if err != nil {
			t.Fatalf("parse part Content-Type %q: %v", part.Header.Get("Content-Type"), err)
		}
		parts = append(parts, parsedMIMEPart{
			Header:    part.Header,
			MediaType: partType,
			Params:    partParams,
			Body:      string(body),
		})
	}
	return parsed.Header, parts
}

func readMIMEPartBody(part *multipart.Part) ([]byte, error) {
	switch strings.ToLower(strings.TrimSpace(part.Header.Get("Content-Transfer-Encoding"))) {
	case "", "7bit", "8bit", "binary":
		return io.ReadAll(part)
	case "quoted-printable":
		return io.ReadAll(quotedprintable.NewReader(part))
	case "base64":
		return io.ReadAll(base64.NewDecoder(base64.StdEncoding, part))
	default:
		return nil, fmt.Errorf("unsupported Content-Transfer-Encoding %q", part.Header.Get("Content-Transfer-Encoding"))
	}
}

func normalizeNewlines(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	return strings.ReplaceAll(s, "\r", "\n")
}

func partsByMediaType(t *testing.T, parts []parsedMIMEPart) map[string]parsedMIMEPart {
	t.Helper()
	byType := make(map[string]parsedMIMEPart, len(parts))
	for _, part := range parts {
		if _, exists := byType[part.MediaType]; exists {
			t.Fatalf("duplicate MIME part %q", part.MediaType)
		}
		byType[part.MediaType] = part
	}
	return byType
}
