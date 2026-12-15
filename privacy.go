package pbssr

import (
	"net/http"
	"strconv"
	"strings"
)

// Visibility describes the host's classification of the complete render.
type Visibility uint8

const (
	// Auto treats unclassified renders as private.
	Auto Visibility = iota
	// Public asserts that the inputs and output are public, subject to mandatory checks.
	Public
	// Private requires fresh execution and forbids sharing.
	Private
)

// PrivacyReason describes a policy decision without exposing request data.
type PrivacyReason string

const (
	ReasonAuto                  PrivacyReason = "auto"
	ReasonExplicitPrivate       PrivacyReason = "explicit_private"
	ReasonInvalidVisibility     PrivacyReason = "invalid_visibility"
	ReasonInvalidRequest        PrivacyReason = "invalid_request"
	ReasonHostSensitive         PrivacyReason = "host_sensitive"
	ReasonRequestCredentials    PrivacyReason = "request_credentials"
	ReasonJSRequestCredentials  PrivacyReason = "js_request_credentials"
	ReasonSubrequestCredentials PrivacyReason = "subrequest_credentials"
	ReasonUnclassifiedContext   PrivacyReason = "unclassified_context"
	ReasonMissingCachePartition PrivacyReason = "missing_cache_partition"
	ReasonHostPrivacyHeaders    PrivacyReason = "host_privacy_headers"
	ReasonRequestCacheControl   PrivacyReason = "request_cache_control"
	ReasonUncacheableMethod     PrivacyReason = "uncacheable_method"
	ReasonHandlerOverride       PrivacyReason = "handler_override"
	ReasonFreshVM               PrivacyReason = "fresh_vm"
	ReasonBypassCache           PrivacyReason = "bypass_cache"
)

// RequestPrivacyDecision is the effective HTTP privacy policy. A public
// request can use the shared cache only if SharedCacheEligible is true and
// the cache's own checks pass. FreshVM describes execution on a cache miss.
type RequestPrivacyDecision struct {
	Visibility          Visibility
	FreshVM             bool
	SharedCacheEligible bool
	Reasons             []PrivacyReason
}

// EvaluateRequestPrivacy evaluates a request before Site adds its template.
// It reads the options and headers without changing them. The host owns the
// classification of data PBSSR cannot recognize, such as private URLs, custom
// authentication, bodies, and loader results.
func EvaluateRequestPrivacy(req *http.Request, opts FetchOptions) RequestPrivacyDecision {
	return evaluateRequestPrivacy(req, opts, nil)
}

func evaluateRequestPrivacy(req *http.Request, opts FetchOptions, writerHeaders http.Header) RequestPrivacyDecision {
	d := RequestPrivacyDecision{Visibility: Public}
	markPrivate := func(reason PrivacyReason) {
		d.Visibility = Private
		d.Reasons = append(d.Reasons, reason)
	}
	switch opts.Visibility {
	case Auto:
		markPrivate(ReasonAuto)
	case Public:
	case Private:
		markPrivate(ReasonExplicitPrivate)
	default:
		markPrivate(ReasonInvalidVisibility)
	}
	if opts.Sensitive {
		markPrivate(ReasonHostSensitive)
	}
	if req == nil || req.URL == nil {
		markPrivate(ReasonInvalidRequest)
	} else if req.URL.User != nil || (req.TLS != nil && len(req.TLS.PeerCertificates) != 0) || hasCredentialHeaders(req.Header) {
		markPrivate(ReasonRequestCredentials)
	}
	if hasCredentialHeaders(opts.RequestHeaders) {
		markPrivate(ReasonJSRequestCredentials)
	}
	if hasCredentialHeaders(opts.SubrequestHeaders) {
		markPrivate(ReasonSubrequestCredentials)
	}
	if opts.Context != nil && !opts.ContextIsPublic {
		markPrivate(ReasonUnclassifiedContext)
	}
	if hasHostPrivacyHeaders(opts.HostResponseHeaders) || hasHostPrivacyHeaders(writerHeaders) {
		markPrivate(ReasonHostPrivacyHeaders)
	}

	d.FreshVM = d.Visibility == Private || opts.FreshVM || !opts.AllowPooledVM
	d.SharedCacheEligible = d.Visibility == Public
	bypass := func(reason PrivacyReason) {
		d.SharedCacheEligible = false
		d.Reasons = append(d.Reasons, reason)
	}
	if req != nil {
		if req.Method != http.MethodGet && req.Method != http.MethodHead {
			bypass(ReasonUncacheableMethod)
		}
		if hasCacheDirective(req.Header, "no-cache", "no-store") || hasHeader(req.Header, "Pragma") {
			bypass(ReasonRequestCacheControl)
		}
	}
	if opts.Context != nil && opts.ContextIsPublic && opts.CachePartition == "" {
		bypass(ReasonMissingCachePartition)
	}
	if opts.Handler != nil {
		bypass(ReasonHandlerOverride)
	}
	if opts.FreshVM {
		bypass(ReasonFreshVM)
	}
	if opts.BypassCache {
		bypass(ReasonBypassCache)
	}
	return d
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

// ApplyResponseHeaders enforces the decision's cache restriction on a response.
func (d RequestPrivacyDecision) ApplyResponseHeaders(headers http.Header) {
	if d.Visibility != Private || headers == nil {
		return
	}
	for key := range headers {
		if strings.EqualFold(key, "Cache-Control") {
			delete(headers, key)
		}
	}
	headers.Set("Cache-Control", privateCacheControl)
}
