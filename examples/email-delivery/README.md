# Offline email delivery examples

Standalone Go module with version-pinned integration examples for mapping
`pbssr/email` rendered messages into:

- Go standard library MIME composition (`net/mail`, `mime`, `mime/multipart`,
  `mime/quotedprintable`)
- `github.com/wneessen/go-mail` `v0.8.2` (multipart/alternative, SMTP-ready)
- PocketBase `v0.40.4` mailer through `pbssr/pocketbase`
- Resend Go SDK `github.com/resend/resend-go/v3` `v3.17.0`

The tests render through a real `pbssr/email.Renderer` with an in-memory Goja
bundle and use `pbssr/email/emailtest` assertions. They run entirely offline:
no Node, browser, SMTP server, HTTP listener, API key, or real recipient is
used.

## Run

```sh
go test -C examples/email-delivery -race ./...
```

## What is covered

- `stdlib_test.go`: `BuildStdlibMIME` rejects header control characters,
  encodes addresses and subjects safely, serializes quoted-printable
  `text/plain` and `text/html` alternatives, and round-trips Unicode, links,
  escaping, fallback subject, and optional text.
- `gomail_test.go`: `NewGoMailMessage` builds a `go-mail` message; the test
  serializes it to memory with `Msg.WriteTo` and parses the MIME parts to
  verify the `text/plain` and `text/html` alternatives round-trip.
- `pocketbase_test.go`: `pbadapter.Mailer` maps rendered fields into
  PocketBase's fake `tests.TestApp.TestMailer`, preserves the caller-supplied
  recipient and fallback subject, and propagates delivery hook errors without
  rerendering. Renderer errors never reach delivery.
- `resend_test.go`: `SendResend` maps fields into the Resend SDK request and
  uses `resend.NewCustomClient` with a fake `http.RoundTripper` (no network or
  listening socket. Renderer errors, API errors, and transport errors propagate
  with one render and no implicit retry/rerender.

## Module boundaries

Third-party mailer SDKs are pinned only in this external example module. They
are not dependencies of the core `pbssr` module, `pbssr/email`,
`pbssr/email/emailtest`, `pbssr/pocketbase`, or other runtime testing helpers.
The local `replace` directives point at the in-repository `pbssr` modules until
standalone extraction; all third-party versions are pinned in `go.mod`.

See [email rendering guide](../../guides/runtime/email.md) for production delivery recipes,
including TLS/auth guidance for `net/smtp`, application-owned fallback, and
build-time Node versus runtime Goja execution.
