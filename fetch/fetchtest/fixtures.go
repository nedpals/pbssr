package fetchtest

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
)

// Response describes a deterministic static HTTP response served by a Handler
// or Transport.
type Response struct {
	// Status is the HTTP status code. Zero defaults to http.StatusOK (200).
	Status int
	// Headers are copied onto the response before writing the status code.
	Headers http.Header
	// Body is written as the response body (omitted for HEAD, 204, and 304).
	Body []byte
	// Barrier, when non-nil, gates the response until released or the request
	// context is canceled.
	Barrier *Barrier
	// Err, when non-nil on a Transport route, fails RoundTrip with Err instead
	// of returning an HTTP response.
	Err error
}

// Clone returns a deep copy of r (retaining the same Barrier and Err references).
func (r Response) Clone() Response {
	out := r
	if r.Headers != nil {
		out.Headers = r.Headers.Clone()
	}
	if r.Body != nil {
		out.Body = bytes.Clone(r.Body)
	}
	return out
}

func (r Response) normalizedStatus() int {
	if r.Status == 0 {
		return http.StatusOK
	}
	return r.Status
}

// Fixture is a compiled route entry parsed from a JSON fixture file.
type Fixture struct {
	// Pattern is the canonical key (for example "GET /api/posts", "/api/posts",
	// or "GET https://api.example/posts").
	Pattern string
	// Method is the required uppercase HTTP method, or empty for read-only
	// GET/HEAD fixtures compatible with pbssr-check.
	Method string
	// Target is the canonical path/RequestURI or normalized absolute URL.
	Target string
	// Response is the compiled static response for this fixture.
	Response Response
}

type routeKey struct {
	method   string // "" means GET or HEAD (pbssr-check compatible)
	scheme   string // "" for path-only routes, "http"/"https" for absolute URLs
	host     string // normalized lowercase host without default port
	path     string // decoded URL path (always starts with "/")
	rawQuery string // exact raw query string
	hasQuery bool   // true when the pattern explicitly included "?"
}

func (k routeKey) canonicalTarget() string {
	var b strings.Builder
	if k.scheme != "" {
		b.WriteString(k.scheme)
		b.WriteString("://")
		b.WriteString(k.host)
	}
	b.WriteString(k.path)
	if k.hasQuery {
		b.WriteByte('?')
		b.WriteString(k.rawQuery)
	}
	return b.String()
}

func (k routeKey) canonicalPattern() string {
	target := k.canonicalTarget()
	if k.method == "" {
		return target
	}
	return k.method + " " + target
}

func parsePattern(pattern string) (routeKey, error) {
	trimmed := strings.TrimSpace(pattern)
	if trimmed == "" {
		return routeKey{}, errors.New("fetchtest: empty route pattern")
	}

	var method, rawTarget string
	if first, rest, hasSpace := strings.Cut(trimmed, " "); hasSpace {
		method = first
		rawTarget = strings.TrimSpace(rest)
		if !isValidMethod(method) {
			return routeKey{}, fmt.Errorf("fetchtest: invalid HTTP method %q in pattern %q", method, RedactPattern(pattern))
		}
		if rawTarget == "" || strings.ContainsAny(rawTarget, " \t\r\n") {
			return routeKey{}, fmt.Errorf("fetchtest: invalid target in pattern %q", RedactPattern(pattern))
		}
	} else {
		rawTarget = trimmed
	}

	return parseTarget(method, rawTarget)
}

func isValidMethod(method string) bool {
	if method == "" {
		return false
	}
	for i := 0; i < len(method); i++ {
		if method[i] < 'A' || method[i] > 'Z' {
			return false
		}
	}
	return true
}

func parseTarget(method, rawTarget string) (routeKey, error) {
	if strings.Contains(rawTarget, "#") {
		return routeKey{}, fmt.Errorf("fetchtest: route target must not contain fragment: %q", RedactPattern(rawTarget))
	}

	if strings.HasPrefix(rawTarget, "/") {
		pathPart, queryPart, hasQuery := strings.Cut(rawTarget, "?")
		u, err := url.Parse(rawTarget)
		if err != nil || u.Scheme != "" || u.Host != "" || !strings.HasPrefix(pathPart, "/") {
			return routeKey{}, fmt.Errorf("fetchtest: invalid path target %q", RedactPattern(rawTarget))
		}
		return routeKey{
			method:   method,
			path:     u.Path,
			rawQuery: queryPart,
			hasQuery: hasQuery,
		}, nil
	}

	u, err := url.Parse(rawTarget)
	if err != nil {
		return routeKey{}, fmt.Errorf("fetchtest: invalid URL target %q: %w", RedactPattern(rawTarget), err)
	}
	scheme := strings.ToLower(u.Scheme)
	if (scheme != "http" && scheme != "https") || u.Host == "" {
		return routeKey{}, fmt.Errorf("fetchtest: target must start with '/', 'http://', or 'https://': %q", RedactPattern(rawTarget))
	}
	if u.User != nil {
		return routeKey{}, fmt.Errorf("fetchtest: route target must not contain URL credentials: %q", RedactPattern(rawTarget))
	}

	path := u.Path
	if path == "" {
		path = "/"
	}
	hasQuery := u.ForceQuery || u.RawQuery != ""
	return routeKey{
		method:   method,
		scheme:   scheme,
		host:     normalizeHost(scheme, u.Host),
		path:     path,
		rawQuery: u.RawQuery,
		hasQuery: hasQuery,
	}, nil
}

func normalizeHost(scheme, host string) string {
	h := strings.ToLower(host)
	switch scheme {
	case "http":
		if strings.HasSuffix(h, ":80") && !strings.HasPrefix(h, "[") {
			return strings.TrimSuffix(h, ":80")
		}
		if strings.HasSuffix(h, "]:80") {
			return strings.TrimSuffix(h, ":80")
		}
	case "https":
		if strings.HasSuffix(h, ":443") && !strings.HasPrefix(h, "[") {
			return strings.TrimSuffix(h, ":443")
		}
		if strings.HasSuffix(h, "]:443") {
			return strings.TrimSuffix(h, ":443")
		}
	}
	return h
}

func requestMethod(r *http.Request) string {
	if r == nil || r.Method == "" {
		return http.MethodGet
	}
	return r.Method
}

func requestParts(r *http.Request) (method, scheme, host, path, rawQuery string, hasQuery bool) {
	method = requestMethod(r)
	if r == nil || r.URL == nil {
		return method, "", "", "/", "", false
	}
	scheme = strings.ToLower(r.URL.Scheme)
	rawHost := r.URL.Host
	if rawHost == "" {
		rawHost = r.Host
	}
	if scheme != "" && rawHost != "" {
		host = normalizeHost(scheme, rawHost)
	} else {
		host = strings.ToLower(rawHost)
	}
	path = r.URL.Path
	if path == "" {
		path = "/"
	}
	rawQuery = r.URL.RawQuery
	hasQuery = r.URL.ForceQuery || rawQuery != ""
	return method, scheme, host, path, rawQuery, hasQuery
}

// lookupKeys returns candidate routeKeys in descending specificity order.
func lookupKeys(r *http.Request, pathFallback bool) []routeKey {
	method, scheme, host, path, rawQuery, hasQuery := requestParts(r)
	isReadMethod := method == http.MethodGet || method == http.MethodHead

	keys := make([]routeKey, 0, 8)
	appendForMethod := func(m string) {
		if scheme != "" && host != "" {
			keys = append(keys, routeKey{
				method:   m,
				scheme:   scheme,
				host:     host,
				path:     path,
				rawQuery: rawQuery,
				hasQuery: hasQuery,
			})
			if pathFallback && hasQuery {
				keys = append(keys, routeKey{
					method: m,
					scheme: scheme,
					host:   host,
					path:   path,
				})
			}
		}
		keys = append(keys, routeKey{
			method:   m,
			path:     path,
			rawQuery: rawQuery,
			hasQuery: hasQuery,
		})
		if pathFallback && hasQuery {
			keys = append(keys, routeKey{
				method: m,
				path:   path,
			})
		}
	}

	appendForMethod(method)
	if isReadMethod {
		appendForMethod("")
	}
	return keys
}

// fixtureJSONEntry matches pbssr-check's JSON fixture schema:
// { "<route>": { "status": 200, "headers": { ... }, "body": ... } }.
type fixtureJSONEntry struct {
	Status  int               `json:"status"`
	Headers map[string]string `json:"headers"`
	Body    json.RawMessage   `json:"body"`
}

// FixtureSet is an immutable, compiled collection of HTTP fixtures parsed from
// JSON. It has no dependency on testing.TB and matches the pbssr-check JSON
// fixture format so CLI tools and consumer tests share identical semantics.
type FixtureSet struct {
	byKey   map[routeKey]Response
	ordered []Fixture
}

// ParseFixtures decodes a JSON object mapping route keys to fixture entries:
//
//	{
//	  "/api/posts": { "status": 200, "headers": { ... }, "body": [...] },
//	  "POST /api/items": { "status": 201, "body": { "id": 1 } }
//	}
//
// Entry semantics match pbssr-check:
//   - status 0 defaults to 200 (HTTP OK).
//   - a JSON string body is unmarshaled and served as raw UTF-8 bytes without
//     forcing Content-Type: application/json.
//   - any other JSON body value (object, array, number, boolean, null) is kept
//     as trimmed JSON bytes and sets Content-Type: application/json when no
//     Content-Type header is configured.
//   - method-less route keys (such as "/api/posts") match GET and HEAD only.
//   - method-qualified keys (such as "GET /api/posts" or "POST /api/items")
//     match that exact HTTP method.
func ParseFixtures(data []byte) (*FixtureSet, error) {
	var raw map[string]fixtureJSONEntry
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("fetchtest: decode fixtures JSON: %w", err)
	}
	if raw == nil {
		return nil, errors.New("fetchtest: fixtures JSON must be a JSON object")
	}

	byKey := make(map[routeKey]Response, len(raw))
	ordered := make([]Fixture, 0, len(raw))

	routes := make([]string, 0, len(raw))
	for route := range raw {
		routes = append(routes, route)
	}
	slices.Sort(routes)

	for _, route := range routes {
		entry := raw[route]
		key, err := parsePattern(route)
		if err != nil {
			return nil, err
		}
		if _, dup := byKey[key]; dup {
			return nil, fmt.Errorf("fetchtest: duplicate fixture route %q", RedactPattern(key.canonicalPattern()))
		}
		status := entry.Status
		if status == 0 {
			status = http.StatusOK
		}
		if status < 100 || status > 599 {
			return nil, fmt.Errorf("fetchtest: invalid HTTP status %d for %q", status, RedactPattern(route))
		}

		hdr := make(http.Header, len(entry.Headers))
		for k, v := range entry.Headers {
			hdr.Set(k, v)
		}

		var bodyBytes []byte
		trimmed := bytes.TrimSpace(entry.Body)
		if len(trimmed) > 0 {
			if trimmed[0] == '"' {
				var str string
				if err := json.Unmarshal(trimmed, &str); err != nil {
					return nil, fmt.Errorf("fetchtest: decode string body for %q: %w", RedactPattern(route), err)
				}
				bodyBytes = []byte(str)
			} else {
				bodyBytes = bytes.Clone(trimmed)
				if hdr.Get("Content-Type") == "" {
					hdr.Set("Content-Type", "application/json")
				}
			}
		}

		resp := Response{
			Status:  status,
			Headers: hdr,
			Body:    bodyBytes,
		}
		byKey[key] = resp
		ordered = append(ordered, Fixture{
			Pattern:  key.canonicalPattern(),
			Method:   key.method,
			Target:   key.canonicalTarget(),
			Response: resp,
		})
	}

	return &FixtureSet{
		byKey:   byKey,
		ordered: ordered,
	}, nil
}

// LoadFixturesFS reads and parses a JSON fixture file from fsys.
func LoadFixturesFS(fsys fs.FS, name string) (*FixtureSet, error) {
	if fsys == nil {
		return nil, errors.New("fetchtest: nil fs.FS")
	}
	data, err := fs.ReadFile(fsys, name)
	if err != nil {
		return nil, fmt.Errorf("fetchtest: read fixture %q: %w", name, err)
	}
	set, err := ParseFixtures(data)
	if err != nil {
		return nil, fmt.Errorf("fetchtest: %q: %w", name, err)
	}
	return set, nil
}

// LoadFixturesFile reads and parses a JSON fixture file from disk.
func LoadFixturesFile(path string) (*FixtureSet, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("fetchtest: read fixture %q: %w", path, err)
	}
	set, err := ParseFixtures(data)
	if err != nil {
		return nil, fmt.Errorf("fetchtest: %q: %w", path, err)
	}
	return set, nil
}

// Fixtures returns a defensive copy of all compiled fixtures sorted by pattern.
func (s *FixtureSet) Fixtures() []Fixture {
	if s == nil {
		return nil
	}
	out := make([]Fixture, len(s.ordered))
	for i, f := range s.ordered {
		f.Response = f.Response.Clone()
		out[i] = f
	}
	return out
}

// Lookup looks up r using strict method, host (when specified), path, and query
// matching.
func (s *FixtureSet) Lookup(r *http.Request) (Response, bool) {
	return s.lookup(r, false)
}

// LookupWithPathFallback looks up r by exact RequestURI first, falling back to
// path-only entries when r carries a query string (matching pbssr-check).
func (s *FixtureSet) LookupWithPathFallback(r *http.Request) (Response, bool) {
	return s.lookup(r, true)
}

func (s *FixtureSet) lookup(r *http.Request, pathFallback bool) (Response, bool) {
	if s == nil || r == nil || r.URL == nil {
		return Response{}, false
	}
	for _, key := range lookupKeys(r, pathFallback) {
		if resp, ok := s.byKey[key]; ok {
			return resp.Clone(), true
		}
	}
	return Response{}, false
}

// Match reports whether r strictly matches a fixture in s.
func (s *FixtureSet) Match(r *http.Request) bool {
	_, ok := s.Lookup(r)
	return ok
}

// MatchWithPathFallback reports whether r matches a fixture in s using
// pbssr-check's RequestURI-to-path fallback semantics.
func (s *FixtureSet) MatchWithPathFallback(r *http.Request) bool {
	_, ok := s.LookupWithPathFallback(r)
	return ok
}

// Handler returns a read-only http.Handler serving s with RequestURI-to-path
// fallback (matching pbssr-check) and 404 Not Found for unmatched requests.
func (s *FixtureSet) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		resp, ok := s.LookupWithPathFallback(r)
		if !ok {
			http.NotFound(w, r)
			return
		}
		writeStaticResponse(w, r, resp)
	})
}

func writeStaticResponse(w http.ResponseWriter, r *http.Request, resp Response) {
	status := resp.normalizedStatus()
	for k, vals := range resp.Headers {
		for _, v := range vals {
			w.Header().Add(k, v)
		}
	}
	w.WriteHeader(status)
	if requestMethod(r) == http.MethodHead || !statusAllowsBody(status) || len(resp.Body) == 0 {
		return
	}
	_, _ = w.Write(resp.Body)
}

func statusAllowsBody(status int) bool {
	return (status < 100 || status >= 200) &&
		status != http.StatusNoContent &&
		status != http.StatusNotModified
}
