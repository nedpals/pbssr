package fetchtest

import (
	"net/http"
	"net/url"
	"strings"
)

const redactedPlaceholder = "[REDACTED]"

// isSensitiveHeader reports whether name is a credential-bearing HTTP header
// that must be redacted in default diagnostics.
func isSensitiveHeader(name string) bool {
	switch strings.ToLower(name) {
	case "cookie", "cookie2", "authorization", "proxy-authorization", "set-cookie":
		return true
	default:
		return false
	}
}

// RedactHeaders returns a cloned http.Header with sensitive credential headers
// (Cookie, Cookie2, Authorization, Proxy-Authorization, Set-Cookie) replaced by
// "[REDACTED]".
func RedactHeaders(h http.Header) http.Header {
	if h == nil {
		return nil
	}
	out := make(http.Header, len(h))
	for k, vals := range h {
		if isSensitiveHeader(k) {
			out[k] = []string{redactedPlaceholder}
			continue
		}
		cp := make([]string, len(vals))
		copy(cp, vals)
		out[k] = cp
	}
	return out
}

// RedactRawQuery redacts all query parameter values in rawQuery while keeping
// parameter keys recognizable. Bare query tokens without "=" are replaced with
// "[REDACTED]".
func RedactRawQuery(rawQuery string) string {
	if rawQuery == "" {
		return ""
	}
	parts := strings.FieldsFunc(rawQuery, func(r rune) bool {
		return r == '&' || r == ';'
	})
	if len(parts) == 0 {
		return redactedPlaceholder
	}
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		key, _, hasEq := strings.Cut(part, "=")
		if !hasEq || key == "" {
			out = append(out, redactedPlaceholder)
			continue
		}
		out = append(out, key+"="+redactedPlaceholder)
	}
	return strings.Join(out, "&")
}

// RedactURL formats u with URL userinfo and all query values redacted.
func RedactURL(u *url.URL) string {
	if u == nil {
		return ""
	}
	var b strings.Builder
	if u.Scheme != "" {
		b.WriteString(u.Scheme)
		b.WriteString("://")
	}
	if u.User != nil {
		b.WriteString(redactedPlaceholder)
		b.WriteByte('@')
	}
	if u.Host != "" {
		b.WriteString(u.Host)
	}
	if u.Path != "" {
		b.WriteString(u.Path)
	} else if u.Scheme != "" || u.Host != "" {
		b.WriteByte('/')
	}
	if u.ForceQuery || u.RawQuery != "" {
		b.WriteByte('?')
		if u.RawQuery != "" {
			b.WriteString(RedactRawQuery(u.RawQuery))
		}
	}
	return b.String()
}

// RedactPattern redacts query string values and URL userinfo in a route or
// assertion pattern so failure diagnostics never leak secrets.
func RedactPattern(pattern string) string {
	trimmed := strings.TrimSpace(pattern)
	if trimmed == "" {
		return ""
	}
	method, target, hasMethod := strings.Cut(trimmed, " ")
	if hasMethod {
		target = strings.TrimSpace(target)
	} else {
		target = method
		method = ""
	}
	redacted := redactTargetString(target)
	if method != "" {
		return method + " " + redacted
	}
	return redacted
}

func redactTargetString(target string) string {
	if target == "" {
		return ""
	}
	if strings.HasPrefix(target, "/") {
		pathPart, queryPart, hasQuery := strings.Cut(target, "?")
		if !hasQuery {
			return pathPart
		}
		if queryPart == "" {
			return pathPart + "?"
		}
		return pathPart + "?" + RedactRawQuery(queryPart)
	}
	if u, err := url.Parse(target); err == nil && (u.Scheme != "" || u.Host != "") {
		return RedactURL(u)
	}
	before, after, hasQuery := strings.Cut(target, "?")
	if !hasQuery {
		return before
	}
	if after == "" {
		return before + "?"
	}
	return before + "?" + RedactRawQuery(after)
}
