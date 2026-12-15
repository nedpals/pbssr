// Package emaildelivery contains external, version-pinned examples for
// mapping pbssr/email rendered messages into common delivery libraries and
// standard-library MIME without sending mail.
//
// Rendering and delivery are deliberately separate:
//
//   - Render once with a real pbssr/email.Renderer (fresh VM per render).
//   - Apply application-owned subject fallback and recipient selection.
//   - Serialize or map the email.Message into the delivery boundary.
//
// The tests in this module use in-memory bundles, in-memory MIME, PocketBase's
// fake test mailer, and a fake Resend HTTP transport. They require no Node,
// browser, SMTP server, network listener, API key, or real recipient.
package emaildelivery
