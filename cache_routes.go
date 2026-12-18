package pbssr

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/nedpals/playground/pbssr/fetch"
)

// AllowCacheRoutes matches exact cacheable path patterns with the same segment
// syntax as fetch.AllowRoutes. Path-only patterns such as "/events/{slug}"
// match both GET and HEAD; explicit "GET /path" and "HEAD /path" patterns match
// only that method. Requests with a query (including a trailing "?") or an
// escaped path never match.
func AllowCacheRoutes(patterns ...string) (func(*http.Request) bool, error) {
	expanded := make([]string, 0, len(patterns)*2)
	for _, pattern := range patterns {
		if strings.HasPrefix(pattern, "/") {
			expanded = append(expanded, http.MethodGet+" "+pattern, http.MethodHead+" "+pattern)
			continue
		}
		method, _, hasSpace := strings.Cut(pattern, " ")
		if !hasSpace || (method != http.MethodGet && method != http.MethodHead) {
			return nil, fmt.Errorf("pbssr: invalid cache route %q", pattern)
		}
		expanded = append(expanded, pattern)
	}
	allow, err := fetch.AllowRoutes(expanded...)
	if err != nil {
		return nil, err
	}
	return func(req *http.Request) bool {
		if req == nil || req.URL == nil || req.URL.ForceQuery || req.URL.RawQuery != "" || strings.Contains(req.URL.EscapedPath(), "%") {
			return false
		}
		// Absolute-form request targets include the scheme and host.
		if req.URL.IsAbs() && req.RequestURI == req.URL.String() {
			clone := *req
			clone.RequestURI = req.URL.RequestURI()
			return allow(&clone)
		}
		return allow(req)
	}, nil
}

// Handler serves buffered responses from c. Streaming bypasses the cache.
func (c *ResponseCache) Handler(opts HandlerOptions) http.Handler {
	opts.Cache = c
	return Handler(c.renderer, opts)
}

// ServeFetch writes a buffered response, applying mandatory sharing checks
// to the request, options, and headers already set on w.
func (c *ResponseCache) ServeFetch(w http.ResponseWriter, req *http.Request, opts FetchOptions) error {
	if w == nil {
		return fmt.Errorf("pbssr: nil ResponseWriter")
	}
	if responseCommitted(w) {
		return errResponseCommitted
	}
	prepared, err := prepareFetchOptions(opts)
	if err != nil {
		return err
	}
	res, _, err := c.fetchWithStatus(req, prepared, decide(req, prepared, w.Header()))
	if err != nil {
		return err
	}
	defer res.Body.Close()
	return WritePageResponse(w, req, res)
}

func (c *ResponseCache) streamBypass(req *http.Request) {
	c.bypasses.Add(1)
	c.emit(requestContext(req), DecisionEvent{Event: EventCacheDecision, Outcome: "bypass", Reason: "stream", Method: reqMethod(req)})
}
