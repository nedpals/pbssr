# Render email templates

`github.com/nedpals/pbssr/email` renders React Email or plain JavaScript templates in Goja and returns an `email.Message` (`Subject`, `HTML`, `Text`). Go tests and production binaries can render prebuilt bundles offline.

`email.Renderer` is a renderer, not a mailer. Recipients, sender addresses, subject fallback text, MIME encoding, retries, queueing, HTML sanitization, and SMTP/provider delivery stay in your application. See [GoDoc for `pbssr/email`](https://pkg.go.dev/github.com/nedpals/pbssr/email) for exported types and defaults.

## 1. Build an email bundle

Enable the `email` target in `pbssr()` from `@nedpals/pbssr/vite` (either standalone without `index.html`, or co-hosted alongside `ssr: true`):

```ts
// vite.config.ts
import { defineConfig } from 'vite';
import { pbssr } from '@nedpals/pbssr/vite';

export default defineConfig({
  plugins: [pbssr({ ssr: true, email: true })],
  // Standalone email build (no index.html required): plugins: [pbssr({ email: true })],
});
```

```tsx
// src/entry-email.tsx
import { Body, Head, Html, Text } from 'react-email';
import { defineEmails } from '@nedpals/pbssr/email';

export default defineEmails({
  welcome: {
    component: ({ name }: { name: string }) => (
      <Html>
        <Head />
        <Body>
          <Text>Hello {name}</Text>
        </Body>
      </Html>
    ),
    subject: ({ name }) => `Welcome, ${name}`,
    previewProps: { name: 'Ada' },
  },
});
```

`pnpm run build` writes `dist/server/email/entry-email.cjs`, its private source map, and a `kind: "email"` manifest at `dist/server/email/pbssr-manifest.json`. During `vite dev`, an enabled email target serves a Node-rendered template gallery at `/__emails` (configure with `email.preview`, or set `preview: false` to disable). Keep preview routes out of production.

Validate the compiled bundle in Goja with:

```sh
go run ./cmd/pbssr-check -dir ./dist -target email
```

## 2. Render templates from Go

Define typed descriptors with `email.NewTemplate[P]`, validate required template names at startup with `ValidateTemplates`, and render inside your send boundary:

```go
package main

import (
	"context"
	"fmt"
	"log"
	"strings"

	"github.com/nedpals/pbssr/email"
)

type WelcomeProps struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}

var welcomeEmail = email.NewTemplate[WelcomeProps]("welcome")

func main() {
	ctx := context.Background()
	renderer := email.New(email.Config{Dir: "./dist"})
	defer renderer.Close()

	if err := renderer.ValidateTemplates(ctx, welcomeEmail.Name); err != nil {
		log.Fatal(err)
	}
	msg, err := welcomeEmail.Render(ctx, renderer, WelcomeProps{
		Name: "Ada",
		URL:  "https://example.org/start",
	})
	if err != nil {
		log.Fatal(err)
	}
	subject := msg.Subject
	if strings.TrimSpace(subject) == "" {
		subject = "Welcome" // application-owned fallback
	}
	fmt.Printf("%s\n%s\n%s\n", subject, msg.Text, msg.HTML)
}
```

### Bundle discovery, isolation, and error contracts

- **Bundle sources:** Without `Runtime.Bundle`, `email.New` reads `server/email/pbssr-manifest.json` from `FS` or `Dir` (requiring `kind: "email"`), resolves its effective generation entry and global name, and checks `requires` capabilities; it falls back to `server/email/entry-email.cjs` when no manifest exists. Setting `Runtime.Bundle` (via `BundleFS`, `BundleFile`, or `BundleBytes`) overrides `Dir`, `FS`, and `Dev` and skips manifest discovery. `Runtime.GlobalName` overrides the manifest global (default `__PB_EMAIL__`). With no source configured, `Render` returns `ErrBundleNotFound`.
- **Fresh VMs by default.** Keep the default for recipient data such as reset tokens. Email installs no Fetch bindings by default. Fresh and pooled execution share request, result, cancellation and capability contracts. Pooled VMs run reset hooks and may retain VM/native resources and module state until disposal. See the [security guide](../security.md#3-understand-vm-isolation-privacy-and-caching) and [security model](../../reports/verification/security-model.md). You can set `email.Config.Runtime.Execution` to `runtime.Pooled()` or `runtime.PoolConfig{...}` after auditing the bundle for state retained across recipients and keeping request-dependent state request-local. Call `Validate` or `ValidateTemplates` at startup. The renderer exposes `Close()` and `Shutdown(ctx)` for cleanup.
- **Typed descriptors and test seams:** `email.Template[P]` checks Go prop types at compile time without validating arbitrary TypeScript runtime schemas inside the bundle. Applications needing a mockable interface can define one satisfied by `*email.Renderer`:

```go
type EmailRenderer interface {
	Render(ctx context.Context, name string, props any) (email.Message, error)
}

var _ EmailRenderer = (*email.Renderer)(nil)
```

- **Missing template errors:** Unknown or empty template names return `*email.TemplateNotFoundError`, wrapping `email.ErrTemplateNotFound` and carrying `Name`, `Missing`, and `Available` (when populated by `ValidateTemplates`). Custom bundles should throw an error with `code: "PBSSR_EMAIL_TEMPLATE_NOT_FOUND"` for unknown names. (Bundles built with older pre-release versions of `pbssr/email` should be rebuilt so unknown names attach that code.)
- **Delivery failure boundary:** `HTML` is always non-empty on success; `Subject` and `Text` are optional. Stop delivery if rendering fails, and let delivery errors propagate without silently re-rendering the template.

## 3. Delivery recipes

The standalone module [examples/email-delivery](../../examples/email-delivery/README.md) pins each third-party dependency and verifies every recipe offline (no core PBSSR module depends on third-party mailer SDKs):

| Recipe | Pinned dependency | Verified in `examples/email-delivery` |
| --- | --- | --- |
| Go standard library MIME | Go stdlib | `BuildStdlibMIME` + MIME round-trip and header-injection checks |
| `wneessen/go-mail` | `v0.8.2` | `NewGoMailMessage` + in-memory `Msg.WriteTo` MIME round-trip |
| PocketBase mailer | `v0.40.4` | `pbadapter.Mailer` + fake `tests.TestApp.TestMailer` and hook errors |
| Resend Go SDK | `resend-go/v3 v3.17.0` | `SendResend` + fake `http.RoundTripper` without network access |

Run the offline suite from the repository root:

```sh
go vet -C examples/email-delivery ./...
go test -C examples/email-delivery -race ./...
```

### Standard library MIME (`net/mail`, `mime/multipart`, `mime/quotedprintable`)

Use the standard library when you want dependency-free MIME composition:

- Reject `\r`, `\n`, and NUL bytes in every header value before writing headers so untrusted subject or display-name input cannot inject headers.
- Parse addresses with `net/mail.ParseAddress`, format them with `mail.Address.String()`, and encode non-ASCII subjects with `mime.QEncoding.Encode` (or `mime.BEncoding`).
- Build `multipart/alternative` with `text/plain` first and `text/html` second using `mime/quotedprintable` for UTF-8 bodies.
- Remember `net/mail` parses messages and does not serialize them, and `net/smtp` is frozen. For production SMTP, prefer a maintained mailer; if you use `net/smtp`, configure explicit `tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}` with certificate verification rather than `smtp.SendMail`.

```go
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
```

See [`compose.go`](../../examples/email-delivery/compose.go) and [`stdlib_test.go`](../../examples/email-delivery/stdlib_test.go) for the full tested function (add `Date` and `Message-ID` headers in production).

### `wneessen/go-mail` (`v0.8.2`)

Use `go-mail` for a maintained SMTP client with automatic multipart handling:

```go
msg, err := emaildelivery.NewGoMailMessage(
	"WebDavao Newsletter <newsletter@example.org>",
	"member@example.org",
	"Welcome to WebDavao Newsletter", // fallback when rendered Subject is empty
	rendered,
)
if err != nil {
	return err
}
// Production: client.DialAndSendWithContext(ctx, msg) with explicit TLS config.
// Tests: serialize msg.WriteTo(&buf) and parse MIME parts in memory.
```

The helper sets `TypeTextPlain` as the body and adds `TypeTextHTML` as an alternative (or emits HTML alone when `rendered.Text` is empty).

### PocketBase mailer (`v0.40.4`)

`pbssr/pocketbase` provides `pbadapter.NewMailer`, which maps rendered messages into `mailer.Message{Subject, HTML, Text}` (preserving a caller-supplied subject when the template omits one), defaults `From` from PocketBase app settings, sends via `app.NewMailClient()`, and shuts down on `app.OnTerminate()`. Use `Mailer.Populate` when your app owns delivery separately.

```go
m := pbadapter.NewMailer(app, pbadapter.MailerConfig{
	PublicDir: "./pb_public",
	Email:     email.Config{Runtime: runtime.Config{RenderTimeout: 15 * time.Second}},
})
if err := m.Renderer().ValidateTemplates(ctx, "welcome"); err != nil {
	return err
}
msg := &mailer.Message{To: []mail.Address{{Address: "member@example.org"}}}
err := m.Send(ctx, msg, "welcome", props)
```

In tests, use PocketBase's `tests.NewTestApp` fake `TestMailer` and an `OnMailerSend` hook to verify field mapping and delivery error propagation offline; see [`pocketbase_test.go`](../../examples/email-delivery/pocketbase_test.go).

### Resend Go SDK (`resend-go/v3 v3.17.0`)

Map `email.Message` into `resend.SendEmailRequest` while keeping sender and recipient supplied by the application:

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

In tests, construct `resend.NewCustomClient(&http.Client{Transport: fake}, "test-key")` with a non-network `BaseURL` so the fake `http.RoundTripper` records the JSON payload without opening a socket; see [`resend_test.go`](../../examples/email-delivery/resend_test.go).

## Next steps

- [Email helpers (`email/emailtest`)](../testing/go-tests.md#email-helpers-emailemailtest) for testing rendered templates, links, and HTML escaping.
- [Deploy a PBSSR application](../deployment.md) to embed `dist/` in a static binary.
