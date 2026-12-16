package pbssr

import (
	"net/http"
	"slices"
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

// IsolationPolicy selects VM execution isolation on a cache miss.
type IsolationPolicy uint8

const (
	// IsolationFresh is the zero value: a single-use fresh VM on a cache miss.
	IsolationFresh IsolationPolicy = iota
	// IsolationAllowPooled opts an audited, stateless Public render into VM reuse.
	IsolationAllowPooled
)

// CachePolicy selects shared response cache behavior independently of isolation.
type CachePolicy uint8

const (
	// CachePolicyAuto is the zero value: the cache is eligible iff the render is Public,
	// a cache is configured and all mandatory sharing checks pass.
	CachePolicyAuto CachePolicy = iota
	// CachePolicyBypass skips shared lookup, storage and request coalescing without
	// granting VM pooling.
	CachePolicyBypass
)

// RenderPolicy is the canonical render policy nested as FetchOptions.Policy.
// Its zero value evaluates as private, fresh and cache-denied.
type RenderPolicy struct {
	Visibility Visibility
	Isolation  IsolationPolicy
	Cache      CachePolicy
}

// PrivacyReason describes a policy decision without exposing request data.
type PrivacyReason string

const (
	ReasonAuto                  PrivacyReason = "auto"
	ReasonExplicitPrivate       PrivacyReason = "explicit_private"
	ReasonInvalidVisibility     PrivacyReason = "invalid_visibility"
	ReasonInvalidIsolation      PrivacyReason = "invalid_isolation"
	ReasonInvalidCache          PrivacyReason = "invalid_cache"
	ReasonInvalidRequest        PrivacyReason = "invalid_request"
	ReasonRequestCredentials    PrivacyReason = "request_credentials"
	ReasonJSRequestCredentials  PrivacyReason = "js_request_credentials"
	ReasonSubrequestCredentials PrivacyReason = "subrequest_credentials"
	ReasonUnclassifiedContext   PrivacyReason = "unclassified_context"
	ReasonMissingCachePartition PrivacyReason = "missing_cache_partition"
	ReasonHostPrivacyHeaders    PrivacyReason = "host_privacy_headers"
	ReasonRequestCacheControl   PrivacyReason = "request_cache_control"
	ReasonUncacheableMethod     PrivacyReason = "uncacheable_method"
	ReasonHandlerOverride       PrivacyReason = "handler_override"
	ReasonBypassCache           PrivacyReason = "bypass_cache"
)

// RequestPrivacyDecision is the effective HTTP privacy policy. A Public render
// can use the shared cache only if SharedCacheEligible is true and the cache's
// own checks pass. FreshVM describes execution on a cache miss; it is
// independent of cache eligibility.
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
	addReason := func(reason PrivacyReason) {
		if !slices.Contains(d.Reasons, reason) {
			d.Reasons = append(d.Reasons, reason)
		}
	}
	markPrivate := func(reason PrivacyReason) {
		d.Visibility = Private
		addReason(reason)
	}
	policy := opts.Policy
	switch policy.Visibility {
	case Auto:
		markPrivate(ReasonAuto)
	case Public:
	case Private:
		markPrivate(ReasonExplicitPrivate)
	default:
		markPrivate(ReasonInvalidVisibility)
	}
	if req == nil || req.URL == nil {
		markPrivate(ReasonInvalidRequest)
	} else {
		if req.URL.User != nil || (req.TLS != nil && len(req.TLS.PeerCertificates) != 0) || hasCredentialHeaders(req.Header) {
			markPrivate(ReasonRequestCredentials)
		}
		if req.Method != http.MethodGet && req.Method != http.MethodHead {
			markPrivate(ReasonUncacheableMethod)
		}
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

	allowPooled := false
	switch policy.Isolation {
	case IsolationFresh:
	case IsolationAllowPooled:
		allowPooled = true
	default:
		addReason(ReasonInvalidIsolation)
	}
	d.FreshVM = d.Visibility == Private || !allowPooled
	d.SharedCacheEligible = d.Visibility == Public
	bypass := func(reason PrivacyReason) {
		d.SharedCacheEligible = false
		addReason(reason)
	}
	switch policy.Cache {
	case CachePolicyAuto:
	case CachePolicyBypass:
		bypass(ReasonBypassCache)
	default:
		bypass(ReasonInvalidCache)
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

// forcePrivatePolicy narrows a host-supplied policy so callers cannot widen a
// private request back to Public.
func forcePrivatePolicy(opts *FetchOptions) {
	if opts == nil {
		return
	}
	opts.Policy.Visibility = Private
}
