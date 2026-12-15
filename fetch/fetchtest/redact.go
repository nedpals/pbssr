package fetchtest

import (
	"net/http"
	"net/url"

	"github.com/nedpals/playground/pbssr/internal/fixture"
)

// RedactHeaders returns a cloned http.Header with sensitive credential headers
// (Cookie, Cookie2, Authorization, Proxy-Authorization, Set-Cookie) replaced by
// "[REDACTED]".
func RedactHeaders(h http.Header) http.Header { return fixture.RedactHeaders(h) }

// RedactRawQuery redacts all query parameter values in rawQuery while keeping
// parameter keys recognizable. Bare query tokens without "=" are replaced with
// "[REDACTED]".
func RedactRawQuery(rawQuery string) string { return fixture.RedactRawQuery(rawQuery) }

// RedactURL formats u with URL userinfo and all query values redacted.
func RedactURL(u *url.URL) string { return fixture.RedactURL(u) }

// RedactPattern redacts query string values and URL userinfo in a route or
// assertion pattern so failure diagnostics never leak secrets.
func RedactPattern(pattern string) string { return fixture.RedactPattern(pattern) }
