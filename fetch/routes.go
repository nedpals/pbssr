package fetch

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

type routePattern struct {
	method   string
	segments []string
}

// AllowRoutes constructs an in-process Fetch policy from "METHOD /path" patterns.
// Methods are uppercase ASCII letters and match exactly (GET does not grant HEAD).
// A {name} segment matches one nonempty segment; names are ASCII identifiers.
// Paths are exact, including trailing slashes. Queries are ignored: compose the
// returned predicate with a query check when needed. RawPath and percent signs
// in decoded paths are rejected, as are inconsistent RequestURI values. This
// intentionally accepts fewer paths than Fetch itself. The host handler remains
// responsible for authentication and authorization.
func AllowRoutes(patterns ...string) (func(*http.Request) bool, error) {
	routes := make([]routePattern, 0, len(patterns))
	for _, pattern := range patterns {
		method, path, ok := strings.Cut(pattern, " ")
		if !ok || method == "" || strings.Trim(method, "ABCDEFGHIJKLMNOPQRSTUVWXYZ") != "" || !validRoutePath(path) {
			return nil, fmt.Errorf("fetch: invalid route pattern %q", pattern)
		}
		segments := strings.Split(path, "/")
		names := map[string]bool{}
		for _, segment := range segments {
			if strings.ContainsAny(segment, "{}") {
				if len(segment) < 3 || segment[0] != '{' || segment[len(segment)-1] != '}' {
					return nil, fmt.Errorf("fetch: invalid route pattern %q", pattern)
				}
				name := segment[1 : len(segment)-1]
				for i, c := range name {
					if !(c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || i > 0 && c >= '0' && c <= '9') {
						return nil, fmt.Errorf("fetch: invalid route pattern %q", pattern)
					}
				}
				if names[name] {
					return nil, fmt.Errorf("fetch: duplicate segment name in %q", pattern)
				}
				names[name] = true
			}
		}
		routes = append(routes, routePattern{method, segments})
	}
	return func(req *http.Request) bool {
		if req == nil || req.URL == nil || req.URL.RawPath != "" || req.URL.Opaque != "" || !validRoutePath(req.URL.Path) ||
			(req.RequestURI != "" && req.RequestURI != req.URL.RequestURI()) {
			return false
		}
		segments := strings.Split(req.URL.Path, "/")
		for _, route := range routes {
			if req.Method != route.method || len(segments) != len(route.segments) {
				continue
			}
			match := true
			for i, part := range route.segments {
				if strings.HasPrefix(part, "{") {
					if segments[i] == "" {
						match = false
						break
					}
				} else if part != segments[i] {
					match = false
					break
				}
			}
			if match {
				return true
			}
		}
		return false
	}, nil
}

func validRoutePath(path string) bool {
	if path == "" || strings.ContainsAny(path, "%?#") {
		return false
	}
	// Reuse Fetch's canonical path validation without requiring callers to
	// supply an origin or imposing its unrelated query validation here.
	u := &url.URL{Scheme: "http", Host: "example.com", Path: path}
	return normalizeFetchURL(u) == nil
}
