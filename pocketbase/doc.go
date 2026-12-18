// Package pocketbase integrates [pbssr.Site] and [email.Renderer] with PocketBase's
// router, mailer, record hooks, and Goja JSVM runtime.
//
// # Ownership & Concurrency
//
// [RegisterSite] creates a [Site] bound to the PocketBase app lifecycle and
// automatically shuts it down on app termination. [NewMailer] creates a [Mailer]
// that likewise registers graceful shutdown on app.OnTerminate. Both [Site] and
// [Mailer] are safe for concurrent use across HTTP requests and hooks.
// Borrowed accessors ([Site.Renderer], [Site.Cache], [Mailer.Renderer]) do not
// transfer ownership.
//
// # Zero-Value Behavior
//
// Zero-value [SiteConfig] and [MailerConfig] default PublicDir to "./pb_public"
// when PublicFS is nil, derive Dev from app.IsDev(), forward JS console logs
// (redacted in production) to app.Logger(), and route in-process SSR fetch()
// calls through [NewRouterHandler]. Authenticated requests bypass shared caching and
// select the private branch of [pbssr.Auto]. Explicit pooling still applies.
//
// # Failure Semantics
//
// [RegisterSite] records configuration or build errors and surfaces them on
// OnServe. [Handler] and [Site] prevent recursive SSR subrequests, never expose
// JS stack traces to HTTP clients, and support optional shell fallback on GET/HEAD
// when configured. [Mailer.Send] stops delivery if template rendering fails and
// propagates delivery errors without re-rendering.
package pocketbase
