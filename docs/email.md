# Email rendering and delivery recipes

`pbssr/email` renders React Email / JavaScript email templates in-process with
real Goja and returns a transport-independent `email.Message`. This guide covers
standalone email rendering and offline interoperability with common delivery
choices. See [testing.md](testing.md) for the optional `emailtest` helpers and
SSR consumer testing.

## Runtime execution vs. build-time Node

Email rendering needs **no Node process, SSR site, PocketBase instance, or
browser at runtime**:

1. At build time, bundle the email entry (for example with `pbssr({ email: true })` or
   `pbssr({ ssr: true, email: true })` from `pbssr/vite`) into
   `dist/server/email/entry-email.cjs` plus `dist/server/email/pbssr-manifest.json`.
   Node and the frontend toolchain are build-time prerequisites only.
2. At runtime or in tests, `email.New(email.Config{Dir: "dist"})` (or
   `FS`, `BundleBytes`, or `Runtime.Bundle`) reads the email manifest-driven entry,
   global name, generation path, and `requires` validation, then loads that prebuilt
   bundle into a fresh Goja VM per render. No Node process or listening server is required.
3. `Renderer.Render(ctx, name, props)` returns `email.Message{Subject, HTML,
   Text}`. `HTML` is non-empty on success; `Subject` and `Text` are optional
   depending on the template.

`email.Renderer` is a renderer, not a mailer. Recipients, sender, subject
fallback wording, headers, attachments, MIME encoding, retries, queueing, and
SMTP/provider delivery stay in the application or its chosen mail library.
Define typed descriptors with `email.Template[P]` and validate required names
at startup with `ValidateTemplates`; Go-side prop typing does not validate
arbitrary TypeScript runtime prop schemas inside the bundle. `email.Config`
uses the same limit validation as `runtime.Config` (`ValidateConfig` rejects
invalid or negative bounds unless they are documented sentinels), and `email.Renderer`
deliberately exposes no `Warmup` because every email render uses a fresh VM;
`Validate`/`ValidateTemplates` compile and cache the program once per revision
and dispose the validation VM. `Close()`/`Shutdown(ctx)` drain active fresh
renders and idle disposal, with `Shutdown` respecting its context deadline.

Startup and per-send boundaries should stay explicit:

```go
type WelcomeProps struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}

var WelcomeEmail = email.NewTemplate[WelcomeProps]("welcome")

func sendWelcome(ctx context.Context, renderer *email.Renderer, from, to, name, url string) error {
	msg, err := WelcomeEmail.Render(ctx, renderer, WelcomeProps{Name: name, URL: url})
	if err != nil {
		return err // renderer error prevents delivery
	}
	subject := msg.Subject
	if strings.TrimSpace(subject) == "" {
		subject = "Welcome to our newsletter" // application-owned fallback
	}
	return deliver(ctx, from, to, subject, msg) // delivery error propagates
}
```

A renderer error must stop delivery. A delivery error should propagate without
rerendering unless application policy explicitly retries; a retry policy
should not silently render a second time.

## Runnable pinned examples

The standalone module
[`examples/email-delivery`](../examples/email-delivery/README.md) pins the
tested third-party versions and verifies every recipe offline:

| Recipe | Pinned dependency | Example check |
| --- | --- | --- |
| Standard library MIME | Go stdlib | `BuildStdlibMIME` + MIME round-trip and header-injection tests |
| `wneessen/go-mail` | `v0.8.2` | `NewGoMailMessage` + in-memory `Msg.WriteTo` and MIME part round-trip |
| PocketBase mailer | `v0.40.4` | `pbadapter.Mailer` + fake `tests.TestApp.TestMailer` and hook error |
| Resend Go SDK | `resend-go/v3 v3.17.0` | `SendResend` + fake `http.RoundTripper`, no listener/network |

Provider SDKs belong only to that external example module; they are not
dependencies of `pbssr`, `pbssr/email`, `pbssr/email/emailtest`, or
`pbssr/pocketbase`.

## Go standard library recipe (`net/mail`, `mime/multipart`, `mime/quotedprintable`)

Use the standard library when you need a small, dependency-free MIME message or
a custom transport. Compose headers and bodies with explicit validation:

- Reject `\r`, `\n`, and NUL in every header value before writing headers, so
  attacker-controlled subject or display-name text cannot inject headers.
- Parse addresses with `net/mail.ParseAddress` and format them with
  `mail.Address.String()`; encode non-ASCII subjects with
  `mime.QEncoding.Encode` (or `mime.BEncoding`).
- Use `mime/multipart` for `multipart/alternative` with `text/plain` first and
  `text/html` second, and `mime/quotedprintable` for UTF-8-safe bodies when the
  content is not already 7-bit safe.
- Remember `net/smtp` is frozen (transport only; prefer a maintained mailer for
  general production use). When using it, configure TLS explicitly with
  `tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}` and verify
  certificates; do not authenticate over plaintext or silently downgrade TLS.
  Its package-level `smtp.SendMail` helper does not expose custom TLS
  configuration, so use a maintained mailer unless you control the client
  setup.

The composition shape is:

```go
// Reject CR/LF/NUL before interpolating any header value; parse addresses
// with net/mail so display-name quoting/encoding is safe.
if strings.ContainsAny(subject, "\r\n\x00") {
	return nil, errors.New("subject contains a header control character")
}
fromAddr, err := mail.ParseAddress(from)
if err != nil {
	return nil, err
}
toAddr, err := mail.ParseAddress(to)
if err != nil {
	return nil, err
}

var body bytes.Buffer
mw := multipart.NewWriter(&body)
for _, part := range []struct{ mediaType, content string }{
	{"text/plain", msg.Text},
	{"text/html", msg.HTML},
} {
	if strings.TrimSpace(part.content) == "" {
		continue
	}
	w, err := mw.CreatePart(textproto.MIMEHeader{
		"Content-Type":              {mime.FormatMediaType(part.mediaType, map[string]string{"charset": "utf-8"})},
		"Content-Transfer-Encoding": {"quoted-printable"},
	})
	if err != nil {
		return nil, err
	}
	qp := quotedprintable.NewWriter(w)
	if _, err := io.WriteString(qp, part.content); err != nil {
		return nil, err
	}
	if err := qp.Close(); err != nil {
		return nil, err
	}
}
if err := mw.Close(); err != nil {
	return nil, err
}

var out bytes.Buffer
fmt.Fprintf(&out, "From: %s\r\n", fromAddr.String())
fmt.Fprintf(&out, "To: %s\r\n", toAddr.String())
fmt.Fprintf(&out, "Subject: %s\r\n", mime.QEncoding.Encode("utf-8", subject))
fmt.Fprintf(&out, "MIME-Version: 1.0\r\n")
fmt.Fprintf(&out, "Content-Type: multipart/alternative; boundary=%q\r\n\r\n", mw.Boundary())
out.Write(body.Bytes())
raw := out.Bytes()
// Hand raw to your SMTP transport; tests parse it back with net/mail +
// mime/multipart and assert text/plain, text/html, Unicode, links, and escaping.
```

The complete tested implementation is
[`BuildStdlibMIME`](../examples/email-delivery/compose.go) with round-trip and
unsafe-header tests in
[`stdlib_test.go`](../examples/email-delivery/stdlib_test.go). Production
messages should also set `Date` and `Message-ID`; those headers are omitted
from the deterministic example.

`net/mail` is for parsing messages and addresses; it is not a serializer.
`mime/multipart` and `mime/quotedprintable` build the body, and `net/smtp` is
only the transport.

## `wneessen/go-mail` recipe (`v0.8.2`)

Use `go-mail` for a maintained SMTP mailer with automatic multipart handling:

```go
msg, err := emaildelivery.NewGoMailMessage(
	"WebDavao Newsletter <newsletter@example.org>",
	"member@example.org",
	"Welcome to WebDavao Newsletter", // used when rendered Subject is empty
	rendered,
)
if err != nil {
	return err
}
// Production: client.DialAndSendWithContext(ctx, msg) with explicit TLS config.
// Tests: serialize msg.WriteTo(&buf) and parse the MIME parts in memory.
```

The example sets `TypeTextPlain` as the body and adds `TypeTextHTML` as the
alternative; when `rendered.Text` is empty it emits the HTML body alone. Tests
verify Unicode subject and display names, escaping, links, and exact
`text/plain`/`text/html` round-trip without opening an SMTP connection.

## PocketBase mailer recipe (`v0.40.4`)

The `pbssr/pocketbase` adapter integrates `email.Renderer` with PocketBase
message structs and hooks. `Mailer.Send` populates
`mailer.Message{Subject, HTML, Text}` from the rendered template (preserving a
caller-supplied subject when the template omits `Subject`), defaults `From`
from PocketBase app settings when empty, and sends through
`app.NewMailClient()`. Use `Mailer.Populate` when the application owns delivery
separately, and validate required templates on `OnServe` for production
startup.

```go
m := pbadapter.NewMailer(app, pbadapter.MailerConfig{
	PublicDir: "./pb_public",
	Email: email.Config{Runtime: runtime.Config{RenderTimeout: 15 * time.Second}},
})
if err := m.Renderer().ValidateTemplates(ctx, "welcome"); err != nil {
	return err
}
msg := &mailer.Message{To: []mail.Address{{Address: "member@example.org"}}}
err := m.Send(ctx, msg, "welcome", props) // no delivery in template tests
```

In tests, use PocketBase's `tests.NewTestApp` fake `TestMailer` to inspect the
mapped message (`From`, separately supplied `To`, `Subject`, `HTML`, `Text`)
and bind an `OnMailerSend` hook returning an error to verify delivery errors
propagate without rerendering. No SMTP server or recipient is contacted. See
[`pocketbase_test.go`](../examples/email-delivery/pocketbase_test.go).

## Resend Go SDK recipe (`resend-go/v3 v3.17.0`)

Map the rendered message directly into `resend.SendEmailRequest`, keeping the
sender and recipient supplied separately by the application:

```go
resp, err := emaildelivery.SendResend(
	ctx,
	client,
	"WebDavao Newsletter <newsletter@example.org>",
	"member@example.org",
	"Welcome to WebDavao Newsletter",
	rendered,
)
```

`SendResend` sets `From`, `To: []string{recipient}`, `Subject` (with the
application fallback), `Html`, and `Text`; a `nil` client returns an error.
Tests inject `resend.NewCustomClient(&http.Client{Transport: fake}, "test-key")`
and point `BaseURL` at a non-network URL so the fake `http.RoundTripper`
records the JSON request without a socket, API key, or real recipient. The
suite asserts field mapping, fallback subject, API error propagation, transport
error propagation, and that one render is used even when delivery fails. See
[`resend_test.go`](../examples/email-delivery/resend_test.go).

## Offline verification and scope

```sh
cd pbssr/examples/email-delivery
go vet ./...
go test -race ./...
```

All tests execute real Goja rendering against an in-memory bundle, serialize
MIME in memory, and use fake delivery clients/transports. They require no Node,
browser, SMTP server, network listener, API keys, or real recipients. The
examples module is compiled and tested by `scripts/check.sh`,
`scripts/verify-pack.sh`, and the PBSSR CI Go matrix so pinned documentation
examples cannot bit-rot silently. Product builds still need to build their
frontend email bundle separately before running Go tests or deployment; see
[testing.md](testing.md#build-prerequisites-kept-separate-from-go-test).

Not provided here: provider adapter packages in core, arbitrary TypeScript prop
schema validation, guaranteed delivery, delivery retry queues, or HTML
sanitization. Those remain application or library responsibilities.
