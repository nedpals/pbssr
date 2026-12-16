// Package emailtest provides thin, optional testing.TB helpers over real
// pbssr/email.Renderer execution without sending mail or mocking Goja.
//
// Helpers construct a real *email.Renderer from ordinary email.Config sources
// (fs.FS, fstest.MapFS, embed.FS, BundleBytes, prebuilt Dir, or Runtime.Bundle),
// validate the email bundle up front, and register deterministic tb.Cleanup
// shutdown so active renders and idle VMs drain before the test or subtest
// returns.
//
// # Scope and Boundaries
//
// Email tests render transport-independent email.Message values (Subject, HTML,
// Text) inside real fresh Goja VMs without Node, a browser, SMTP, or provider
// SDKs. Mail delivery (PocketBase mail client, Resend HTTP transport, SMTP, or
// application-owned delivery interfaces) remains in separate fake client or
// fake transport tests.
//
// Go compile-time typing via email.Template[P] and emailtest.Render[P]
// constrains Go-side props only; it does not claim arbitrary TypeScript prop
// schema validation inside the JavaScript bundle without an explicit contract.
//
// When plain testing with email.New and t.Cleanup is sufficient on its own,
// prefer it directly—emailtest is strictly optional and never imported by
// production packages.
//
// # Build Prerequisites
//
// Consumer email tests run against prebuilt bundles (for example built with
// pbssr({ email: true }) via `pnpm run build`) or in-memory fstest.MapFS/BundleBytes
// fixtures with zero Node or network dependencies during `go test`.
package emailtest

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/nedpals/playground/pbssr/email"
	"github.com/nedpals/playground/pbssr/runtime"
	"github.com/nedpals/playground/pbssr/runtime/runtimetest"
	"golang.org/x/net/html"
)

const (
	// DefaultTimeout bounds contexts created by Context and helper calls.
	DefaultTimeout = runtimetest.DefaultTimeout

	// DefaultShutdownTimeout bounds deterministic runtime drain during tb.Cleanup.
	DefaultShutdownTimeout = runtimetest.DefaultShutdownTimeout
)

// Context returns a bounded context derived from tb.Context() with
// DefaultTimeout and registers cancellation in tb.Cleanup.
func Context(tb testing.TB) context.Context {
	tb.Helper()
	return runtimetest.Context(tb)
}

// ContextWithTimeout returns a context derived from tb.Context() bounded by
// timeout (when timeout > 0) and registers cancellation in tb.Cleanup.
func ContextWithTimeout(tb testing.TB, timeout time.Duration) context.Context {
	tb.Helper()
	return runtimetest.ContextWithTimeout(tb, timeout)
}

// MapFS constructs an in-memory fstest.MapFS from relative slash-separated
// file paths and UTF-8 contents.
func MapFS(files map[string]string) fstest.MapFS {
	return runtimetest.MapFS(files)
}

// New constructs a real *email.Renderer preserving cfg's production defaults
// (fresh VMs per render, no Fetch bindings by default), registers deterministic
// shutdown cleanup on tb.Cleanup, and validates the bundle's render and list
// exports in a fresh VM.
func New(tb testing.TB, cfg email.Config) *email.Renderer {
	tb.Helper()
	r := email.New(cfg)
	tb.Cleanup(func() {
		shutdownEmailRenderer(r)
	})
	if err := r.Validate(Context(tb)); err != nil {
		tb.Fatalf("email.Renderer.Validate: %v", err)
	}
	return r
}

// RequireTemplates validates that r's bundle registers every required template
// name via ValidateTemplates in a fresh VM (without rendering messages) and
// fails tb on error.
func RequireTemplates(tb testing.TB, r *email.Renderer, names ...string) {
	tb.Helper()
	if r == nil {
		tb.Fatal("emailtest.RequireTemplates: nil renderer")
	}
	if err := r.ValidateTemplates(Context(tb), names...); err != nil {
		tb.Fatalf("email.Renderer.ValidateTemplates(%q): %v", names, err)
	}
}

// Render renders typed template descriptor tpl with props in a real fresh Goja
// VM, fails tb on error, and returns the ordinary email.Message.
//
// Type parameter P constrains Go-side props at compile time; it does not
// validate arbitrary TypeScript prop schemas inside the bundle.
func Render[P any](tb testing.TB, r *email.Renderer, tpl email.Template[P], props P) email.Message {
	tb.Helper()
	if r == nil {
		tb.Fatal("emailtest.Render: nil renderer")
	}
	msg, err := tpl.Render(Context(tb), r, props)
	if err != nil {
		tb.Fatalf("email.Template[%T](%q).Render: %v", props, tpl.Name, err)
	}
	return msg
}

// RenderByName renders the named email template with props in a real fresh Goja
// VM, fails tb on error, and returns the ordinary email.Message.
func RenderByName(tb testing.TB, r *email.Renderer, name string, props any) email.Message {
	tb.Helper()
	if r == nil {
		tb.Fatal("emailtest.RenderByName: nil renderer")
	}
	msg, err := r.Render(Context(tb), name, props)
	if err != nil {
		tb.Fatalf("email.Renderer.Render(%q): %v", name, err)
	}
	return msg
}

// RequireParts fails tb unless msg includes both non-empty HTML and a non-empty
// plain-text alternative (after trimming whitespace).
func RequireParts(tb testing.TB, msg email.Message) {
	tb.Helper()
	if strings.TrimSpace(msg.HTML) == "" {
		tb.Fatal("email message has empty HTML body")
	}
	if strings.TrimSpace(msg.Text) == "" {
		tb.Fatal("email message has empty plain-text alternative")
	}
}

// RequireSubject fails tb when msg.Subject != want.
func RequireSubject(tb testing.TB, msg email.Message, want string) {
	tb.Helper()
	if msg.Subject != want {
		tb.Fatalf("email subject = %q, want %q", msg.Subject, want)
	}
}

// Links parses htmlDoc with an HTML5 parser and returns all non-empty
// <a href="..."> attribute values in document order.
func Links(htmlDoc string) []string {
	doc, err := html.Parse(strings.NewReader(htmlDoc))
	if err != nil {
		return nil
	}
	var links []string
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && n.Data == "a" {
			for _, a := range n.Attr {
				if strings.EqualFold(a.Key, "href") {
					if href := strings.TrimSpace(a.Val); href != "" {
						links = append(links, href)
					}
					break
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)
	return links
}

// HasLink reports whether targetURL appears as an <a href="..."> link in htmlDoc.
func HasLink(htmlDoc, targetURL string) bool {
	if targetURL == "" {
		return false
	}
	return slices.Contains(Links(htmlDoc), targetURL)
}

// RequireLink fails tb unless targetURL appears as an <a href="..."> in
// msg.HTML and, when msg.Text is non-empty, also appears in msg.Text.
func RequireLink(tb testing.TB, msg email.Message, targetURL string) {
	tb.Helper()
	if targetURL == "" {
		tb.Fatal("emailtest.RequireLink: targetURL must be non-empty")
	}
	if !HasLink(msg.HTML, targetURL) {
		tb.Fatalf("email HTML missing <a href=%q> (found links: %q)", targetURL, Links(msg.HTML))
	}
	if strings.TrimSpace(msg.Text) != "" && !strings.Contains(msg.Text, targetURL) {
		tb.Fatalf("email plain-text alternative missing link %q", targetURL)
	}
}

// RequireEscaped fails tb unless rawToken (which must contain at least one
// HTML-significant character such as <, >, &, ", or ') does NOT appear verbatim
// unescaped in htmlDoc AND DOES appear safely decoded in rendered HTML text
// nodes (outside <script>/<style>) or decoded element attribute values.
//
// Parsing with golang.org/x/net/html handles valid entity encodings uniformly
// (for example React's &#x27; and Go's &#39;).
func RequireEscaped(tb testing.TB, htmlDoc, rawToken string) {
	tb.Helper()
	if rawToken == "" {
		tb.Fatal("emailtest.RequireEscaped: rawToken must be non-empty")
	}
	if !strings.ContainsAny(rawToken, `<>&"'`) {
		tb.Fatalf("emailtest.RequireEscaped: rawToken %q contains no HTML-significant characters (<>&\"')", rawToken)
	}
	if strings.Contains(htmlDoc, rawToken) {
		tb.Fatalf("email HTML contains unescaped raw token %q", rawToken)
	}
	doc, err := html.Parse(strings.NewReader(htmlDoc))
	if err != nil {
		tb.Fatalf("emailtest.RequireEscaped: parse HTML: %v", err)
	}
	if !containsDecodedToken(doc, rawToken) {
		tb.Fatalf("email HTML did not render escaped representation of %q", rawToken)
	}
}

// RequireNoUnescaped fails tb if rawToken appears verbatim in htmlDoc.
// Useful when verifying that a stripped or sanitized token is absent from raw HTML.
func RequireNoUnescaped(tb testing.TB, htmlDoc, rawToken string) {
	tb.Helper()
	if rawToken == "" {
		tb.Fatal("emailtest.RequireNoUnescaped: rawToken must be non-empty")
	}
	if strings.Contains(htmlDoc, rawToken) {
		tb.Fatalf("email HTML contains forbidden raw token %q", rawToken)
	}
}

func containsDecodedToken(doc *html.Node, token string) bool {
	var textBuf strings.Builder
	foundAttr := false

	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if foundAttr {
			return
		}
		if n.Type == html.ElementNode {
			if n.Data == "script" || n.Data == "style" {
				return
			}
			for _, a := range n.Attr {
				if strings.Contains(a.Val, token) {
					foundAttr = true
					return
				}
			}
		} else if n.Type == html.TextNode {
			textBuf.WriteString(n.Data)
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)

	return foundAttr || strings.Contains(textBuf.String(), token)
}

func shutdownEmailRenderer(r *email.Renderer) {
	if r == nil {
		return
	}
	shutdownRuntime(r.Runtime())
}

func shutdownRuntime(rt *runtime.Runtime) {
	if rt == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), DefaultShutdownTimeout)
	defer cancel()
	if errors.Is(rt.Shutdown(ctx), context.DeadlineExceeded) {
		drainCtx, drainCancel := context.WithTimeout(context.Background(), time.Second)
		defer drainCancel()
		_ = rt.Shutdown(drainCtx)
	}
}
