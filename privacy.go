package pbssr

import (
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/nedpals/playground/pbssr/internal/httpcontract"
)

// requestDecision is captured before detaching a cache miss from its caller.
type requestDecision struct {
	bypass       string
	second       bool
	hostControl  []string
	explicitPage bool
	forStore     bool
}

func privateReason(req *http.Request, opts FetchOptions) string {
	switch {
	case req == nil || req.URL == nil:
		return "invalid_request"
	case httpcontract.Authenticated.IsSet(req):
		return "authenticated"
	case req.URL.User != nil || req.TLS != nil && len(req.TLS.PeerCertificates) > 0 || hasCredentialHeaders(req.Header):
		return "request_credentials"
	case hasCredentialHeaders(opts.RequestHeaders):
		return "js_request_credentials"
	case hasCredentialHeaders(opts.SubrequestHeaders):
		return "subrequest_credentials"
	case req.Method != http.MethodGet && req.Method != http.MethodHead:
		return "method"
	}
	return ""
}

func decide(req *http.Request, opts FetchOptions, writer http.Header) requestDecision {
	d := requestDecision{bypass: privateReason(req, opts)}
	for _, h := range []http.Header{writer, opts.HostResponseHeaders} {
		for k, v := range h {
			if strings.EqualFold(k, "Cache-Control") && len(v) > 0 {
				d.hostControl = append([]string(nil), v...)
				break
			}
		}
		if len(d.hostControl) > 0 {
			break
		}
	}
	if d.bypass != "" {
		return d
	}
	switch {
	case hasHostPrivacyHeaders(writer) || hasHostPrivacyHeaders(opts.HostResponseHeaders):
		d.bypass = "host_privacy_headers"
	case hasCacheDirective(req.Header, "no-cache", "no-store") || hasHeader(req.Header, "Pragma"):
		d.bypass = "cache_control"
	case opts.Context != nil && opts.CachePartition == "":
		d.bypass = "missing_cache_partition"
	case opts.Handler != nil:
		d.bypass = "handler_override"
	}
	return d
}

func (d requestDecision) defaultControl(h http.Header) {
	if h == nil || hasHeader(h, "Cache-Control") {
		return
	}
	if len(d.hostControl) > 0 {
		h["Cache-Control"] = slices.Clone(d.hostControl)
		return
	}
	h.Set("Cache-Control", privateCacheControl)
}

func hasHeader(headers http.Header, name string) bool {
	for key := range headers {
		if strings.EqualFold(key, name) {
			return true
		}
	}
	return false
}

func hasCredentialHeaders(headers http.Header) bool {
	return hasHeader(headers, "Cookie") || hasHeader(headers, "Cookie2") || hasHeader(headers, "Authorization") || hasHeader(headers, "Proxy-Authorization")
}

func hasHostPrivacyHeaders(headers http.Header) bool {
	return hasResponsePrivacyHeaders(headers, false)
}

func hasResponsePrivacyHeaders(headers http.Header, allowAbsentCredentials bool) bool {
	return responsePrivacyHeaderReason(headers, allowAbsentCredentials) != ""
}

func responsePrivacyHeaderReason(headers http.Header, allowAbsentCredentials bool) string {
	for name, values := range headers {
		switch strings.ToLower(name) {
		case "set-cookie":
			return "set_cookie"
		case "pragma":
			return "cache_control"
		case "vary":
			for _, value := range values {
				for _, field := range strings.Split(value, ",") {
					field = strings.TrimSpace(field)
					if allowAbsentCredentials && (strings.EqualFold(field, "Cookie") || strings.EqualFold(field, "Authorization")) {
						continue
					}
					if !strings.EqualFold(field, "Accept-Encoding") {
						return "vary"
					}
				}
			}
		case "cache-control":
			for _, value := range values {
				for _, directive := range strings.Split(value, ",") {
					if !isPublicCacheDirective(directive) {
						return "cache_control"
					}
				}
			}
		}
	}
	return ""
}

func isPublicCacheDirective(directive string) bool {
	name, value, hasValue := strings.Cut(strings.TrimSpace(directive), "=")
	switch strings.ToLower(name) {
	case "public", "immutable":
		return !hasValue
	case "max-age", "s-maxage", "stale-while-revalidate", "stale-if-error":
		seconds, err := strconv.ParseUint(value, 10, 64)
		return err == nil && seconds > 0
	default:
		return false
	}
}

const privateCacheControl = "private, no-store"
