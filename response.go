package pbssr

import (
	"errors"
	"io"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/net/http/httpguts"
)

// CopyPageHeaders merges frontend headers into the host's response headers.
// Content-Length is reserved for the response writer, which knows the body size.
func CopyPageHeaders(dst, src http.Header) {
	blocked := make(map[string]bool)
	for _, headers := range []http.Header{dst, src} {
		for key, values := range headers {
			if field, ok := strings.CutPrefix(key, http.TrailerPrefix); ok {
				blocked[http.CanonicalHeaderKey(field)] = true
			}
			if !strings.EqualFold(key, "Connection") && !strings.EqualFold(key, "Trailer") {
				continue
			}
			for _, value := range values {
				for field := range strings.SplitSeq(value, ",") {
					field = strings.Trim(field, " \t")
					if httpguts.ValidHeaderFieldName(field) {
						blocked[http.CanonicalHeaderKey(field)] = true
					}
				}
			}
		}
	}

	filtered := make(http.Header)
	for _, key := range slices.Sorted(maps.Keys(src)) {
		if !httpguts.ValidHeaderFieldName(key) {
			continue
		}
		name := http.CanonicalHeaderKey(key)
		switch name {
		case "Connection", "Keep-Alive", "Proxy-Connection", "Proxy-Authenticate", "Proxy-Authorization",
			"Te", "Trailer", "Transfer-Encoding", "Upgrade", "Content-Length":
			continue
		}
		if blocked[name] {
			continue
		}
		for _, value := range src[key] {
			if httpguts.ValidHeaderFieldValue(value) {
				filtered.Add(name, value)
			}
		}
	}

	for name, values := range filtered {
		hostKeys := matchingHeaderKeys(dst, name)
		var hostValues []string
		switch name {
		case "Set-Cookie", "Vary", "Cache-Control":
			for _, key := range hostKeys {
				hostValues = append(hostValues, dst[key]...)
			}
			switch name {
			case "Set-Cookie":
				values = mergeCookies(hostValues, values)
			case "Vary":
				values = mergeVary(hostValues, values)
			case "Cache-Control":
				values = mergeCacheControl(hostValues, values)
			}
		default:
			if len(hostKeys) > 0 && isHostSecurityHeader(name) {
				continue
			}
		}
		for _, key := range hostKeys {
			delete(dst, key)
		}
		if len(values) > 0 {
			dst[name] = values
		}
	}
}

func matchingHeaderKeys(headers http.Header, name string) []string {
	var keys []string
	for key := range headers {
		if strings.EqualFold(key, name) {
			keys = append(keys, key)
		}
	}
	slices.Sort(keys)
	return keys
}

func isHostSecurityHeader(name string) bool {
	switch name {
	case "Content-Security-Policy", "Content-Security-Policy-Report-Only", "Strict-Transport-Security",
		"X-Content-Type-Options", "X-Frame-Options", "X-Xss-Protection", "Referrer-Policy",
		"Permissions-Policy", "Permissions-Policy-Report-Only", "Feature-Policy", "Document-Policy",
		"Document-Policy-Report-Only", "Origin-Agent-Cluster", "X-Permitted-Cross-Domain-Policies",
		"Integrity-Policy", "Integrity-Policy-Report-Only", "Clear-Site-Data", "Www-Authenticate",
		"Reporting-Endpoints", "Report-To", "Nel", "X-Dns-Prefetch-Control", "X-Download-Options":
		return true
	}
	return strings.HasPrefix(name, "Cross-Origin-") || strings.HasPrefix(name, "Access-Control-")
}

func mergeCookies(host, frontend []string) []string {
	seen := make(map[string]bool)
	var cookies []string
	for _, values := range [][]string{host, frontend} {
		for _, value := range values {
			if !seen[value] {
				seen[value] = true
				cookies = append(cookies, value)
			}
		}
	}
	return cookies
}

func mergeVary(host, frontend []string) []string {
	seen := make(map[string]bool)
	var merged []string
	for _, values := range [][]string{host, frontend} {
		for _, value := range values {
			var fields []string
			for field := range strings.SplitSeq(value, ",") {
				field = strings.Trim(field, " \t")
				if field == "*" {
					return []string{"*"}
				}
				if httpguts.ValidHeaderFieldName(field) {
					field = http.CanonicalHeaderKey(field)
					if !seen[field] {
						seen[field] = true
						fields = append(fields, field)
					}
				}
			}
			if len(fields) > 0 {
				merged = append(merged, strings.Join(fields, ", "))
			}
		}
	}
	return merged
}

func mergeCacheControl(host, frontend []string) []string {
	if len(host) == 0 {
		return frontend
	}
	if slices.Equal(host, frontend) {
		return host
	}
	// Keep the strongest existing privacy decision. For two different public
	// policies, any explicit age bounds both browser and shared freshness.
	// Other directive combinations may have field qualifiers or permit stale
	// reuse, so reduce those conflicts to a private, non-storable response.
	if containsCacheDirective(host, []string{"private"}) || containsCacheDirective(frontend, []string{"private"}) {
		return []string{privateCacheControl}
	}
	if containsCacheDirective(host, []string{"no-store"}) || containsCacheDirective(frontend, []string{"no-store"}) {
		return []string{"no-store"}
	}
	var age string
	var minAge uint64
	public, browserAge, sharedAge := true, false, false
	for _, values := range [][]string{host, frontend} {
		if !containsCacheDirective(values, []string{"public"}) {
			public = false
		}
		for _, value := range values {
			for directive := range strings.SplitSeq(value, ",") {
				name, rawAge, hasAge := strings.Cut(strings.TrimSpace(directive), "=")
				switch {
				case !hasAge && strings.EqualFold(name, "public"):
					continue
				case hasAge && (strings.EqualFold(name, "max-age") || strings.EqualFold(name, "s-maxage")):
					seconds, err := strconv.ParseUint(rawAge, 10, 64)
					if err == nil {
						if age == "" || seconds < minAge {
							age = strconv.FormatUint(seconds, 10)
							minAge = seconds
						}
						browserAge = browserAge || strings.EqualFold(name, "max-age")
						sharedAge = sharedAge || strings.EqualFold(name, "s-maxage")
						continue
					}
				}
				return []string{privateCacheControl}
			}
		}
	}
	var directives []string
	if public {
		directives = append(directives, "public")
	}
	if browserAge {
		directives = append(directives, "max-age="+age)
	}
	if sharedAge {
		// s-maxage also requires stale shared responses to revalidate.
		directives = append(directives, "s-maxage="+age)
	}
	return []string{strings.Join(directives, ", ")}
}

var errResponseCommitted = errors.New("pbssr: response already committed")

func statusAllowsBody(status int) bool {
	return status >= 200 && status != http.StatusNoContent && status != http.StatusResetContent && status != http.StatusNotModified
}

func writePageHeader(w http.ResponseWriter, status int, headers http.Header, length int64) {
	if status == http.StatusResetContent {
		length = 0
	}
	dst := w.Header()
	CopyPageHeaders(dst, headers)
	for _, key := range matchingHeaderKeys(dst, "Content-Length") {
		delete(dst, key)
	}
	// Middleware can own transfer framing or trailers. Go owns stream framing
	// when there is no known length.
	if (statusAllowsBody(status) || status == http.StatusResetContent) && length >= 0 &&
		!hasHeader(dst, "Transfer-Encoding") && !hasHeader(dst, "Trailer") {
		useLength := true
		for key, values := range dst {
			if strings.HasPrefix(key, http.TrailerPrefix) || (strings.EqualFold(key, "Connection") &&
				httpguts.HeaderValuesContainsToken(values, "Content-Length")) {
				useLength = false
				break
			}
		}
		if useLength {
			dst.Set("Content-Length", strconv.FormatInt(length, 10))
		}
	}
	w.WriteHeader(status)
}

// WritePageResponse writes a buffered PBSSR response. The caller closes res.Body.
// Its ContentLength is the buffered size or -1 when the size is unknown.
func WritePageResponse(w http.ResponseWriter, req *http.Request, res *http.Response) error {
	if responseCommitted(w) {
		return errResponseCommitted
	}
	writePageHeader(w, res.StatusCode, res.Header, res.ContentLength)
	if (req != nil && req.Method == http.MethodHead) || !statusAllowsBody(res.StatusCode) || res.Body == nil {
		return nil
	}
	_, err := io.Copy(w, res.Body)
	return err
}
