// Package fetchtest provides deterministic HTTP fixtures, request recording,
// and channel-based response barriers for testing pbssr/fetch consumers with
// ordinary Go testing.TB, http.Handler, and http.RoundTripper seams.
//
// # Separation of In-Process Handlers and Outbound Transports
//
// Use New(tb) to build a *Handler (implementing http.Handler) for in-process
// same-origin Fetch (fetch.Config.Handler) or standard net/http/httptest usage.
// Use NewTransport(tb) to build a *Transport (implementing http.RoundTripper)
// for outbound Fetch (fetch.Config.Transport) or http.Client.Transport tests.
//
// Both types preserve production host authorization (fetch.Config.AllowFetch,
// fetch.Config.AllowOutboundFetch, and fetch.Config.AllowJSCredentials) and
// never fall through to the real network.
//
// # Strict Default and Goroutine-Safe Failure Reporting
//
// By default, unmatched requests are recorded and receive an explicit failure
// (HTTP 501 on Handler, ErrUnexpectedRequest on Transport). Handler.ServeHTTP
// and Transport.RoundTrip never call testing.TB failure methods from worker
// goroutines; instead, unexpected calls are asserted on the test goroutine via
// tb.Cleanup (and via explicit AssertNoUnexpected calls).
//
// # Redacted Default Diagnostics
//
// Request snapshots capture full headers and a bounded copy of the request body
// so explicit tests can assert forwarded credentials when desired. Default
// diagnostics (Request.String, UnexpectedRequestError, unmatched HTTP bodies,
// cleanup reports, and Assert* failure messages) always redact Cookie, Cookie2,
// Authorization, Proxy-Authorization, Set-Cookie, URL userinfo, and query
// string values.
package fetchtest

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
)

const (
	// DefaultMaxRecordedBodyBytes bounds how many request body bytes are copied
	// into each recorded Request snapshot (64 KiB).
	DefaultMaxRecordedBodyBytes = 64 << 10

	// DefaultUnmatchedStatus is the HTTP status written by Handler when a
	// request does not match any registered fixture.
	DefaultUnmatchedStatus = http.StatusNotImplemented
)

// ErrUnexpectedRequest is returned (wrapped in *UnexpectedRequestError) by
// Transport.RoundTrip when a request does not match any registered fixture.
var ErrUnexpectedRequest = errors.New("fetchtest: unexpected request")

// UnexpectedRequestError reports an unmatched request with a redacted message.
type UnexpectedRequestError struct {
	Request Request
}

// Error returns a redacted description of the unexpected request.
func (e *UnexpectedRequestError) Error() string {
	return "fetchtest: unexpected request " + e.Request.String()
}

// Unwrap returns ErrUnexpectedRequest.
func (e *UnexpectedRequestError) Unwrap() error {
	return ErrUnexpectedRequest
}

// Request is an immutable snapshot of an HTTP request observed by a Handler or
// Transport.
type Request struct {
	Method        string
	Scheme        string
	Host          string
	Path          string
	RawQuery      string
	URL           string
	Headers       http.Header
	Body          []byte
	BodyTruncated bool
	Matched       bool
}

// Clone returns a deep copy of r.
func (r Request) Clone() Request {
	out := r
	if r.Headers != nil {
		out.Headers = r.Headers.Clone()
	}
	if r.Body != nil {
		out.Body = bytes.Clone(r.Body)
	}
	return out
}

// RedactedHeaders returns a cloned header map with sensitive credential headers
// replaced by "[REDACTED]".
func (r Request) RedactedHeaders() http.Header {
	return RedactHeaders(r.Headers)
}

// RedactedURL returns the request target with URL userinfo and all query values
// redacted.
func (r Request) RedactedURL() string {
	if r.URL != "" {
		if u, err := url.Parse(r.URL); err == nil {
			return RedactURL(u)
		}
	}
	var b strings.Builder
	if r.Scheme != "" {
		b.WriteString(r.Scheme)
		b.WriteString("://")
	}
	if r.Host != "" && r.Scheme != "" {
		b.WriteString(r.Host)
	}
	if r.Path != "" {
		b.WriteString(r.Path)
	} else {
		b.WriteByte('/')
	}
	if r.RawQuery != "" {
		b.WriteByte('?')
		b.WriteString(RedactRawQuery(r.RawQuery))
	}
	return b.String()
}

// String returns a redacted "METHOD <redacted-url>" summary safe for default
// test diagnostics and logs.
func (r Request) String() string {
	method := r.Method
	if method == "" {
		method = http.MethodGet
	}
	return method + " " + r.RedactedURL()
}

// Option configures a Handler or Transport created by New or NewTransport.
type Option func(*options)

type options struct {
	maxBodyBytes    int
	unmatchedStatus int
	allowUnexpected bool
	pathFallback    bool
}

func defaultOptions() options {
	return options{
		maxBodyBytes:    DefaultMaxRecordedBodyBytes,
		unmatchedStatus: DefaultUnmatchedStatus,
	}
}

// WithMaxRecordedBodyBytes sets the maximum number of request body bytes copied
// into each Request snapshot. Negative values are treated as 0 (capture no body
// bytes while still setting BodyTruncated when a non-empty body is present).
func WithMaxRecordedBodyBytes(n int) Option {
	return func(o *options) {
		if n < 0 {
			n = 0
		}
		o.maxBodyBytes = n
	}
}

// WithUnmatchedStatus overrides the HTTP status code written by Handler for
// unmatched requests (default 501 Not Implemented).
func WithUnmatchedStatus(code int) Option {
	return func(o *options) {
		if code >= 100 && code <= 599 {
			o.unmatchedStatus = code
		}
	}
}

// WithAllowUnexpected disables the automatic strict tb.Cleanup assertion when
// unmatched requests occur. Unmatched requests are still recorded in
// UnexpectedCalls and still receive explicit failure responses (never falling
// through to the real network).
func WithAllowUnexpected() Option {
	return func(o *options) {
		o.allowUnexpected = true
	}
}

// WithPathFallback enables pbssr-check-style query fallback where a fixture
// registered without a query string (such as "/api/posts") also matches
// requests carrying query parameters when no exact path+query route matches.
// By default, matching is strict on both path and query string.
func WithPathFallback() Option {
	return func(o *options) {
		o.pathFallback = true
	}
}

type routeEntry struct {
	resp      Response
	handler   http.Handler
	transport http.RoundTripper
}

type dynamicMatcher struct {
	pred      func(*http.Request) bool
	handler   http.Handler
	transport http.RoundTripper
}

// Route is a concurrency-safe handle returned by static fixture registration
// methods (JSON, Text, Bytes, Status, Respond, Error) for chaining response
// overrides such as WithStatus, WithHeader, and WithBarrier.
type Route struct {
	eng *engine
	key routeKey
}

// WithStatus updates the HTTP status code for this route.
func (r *Route) WithStatus(code int) *Route {
	if r == nil || r.eng == nil {
		return r
	}
	if code < 100 || code > 599 {
		r.eng.fatalf("fetchtest: invalid HTTP status %d", code)
		return r
	}
	r.eng.mu.Lock()
	if entry, ok := r.eng.routes[r.key]; ok {
		entry.resp.Status = code
		r.eng.routes[r.key] = entry
	}
	r.eng.mu.Unlock()
	return r
}

// WithHeader sets header key to value on this route's static response.
func (r *Route) WithHeader(key, value string) *Route {
	if r == nil || r.eng == nil {
		return r
	}
	r.eng.mu.Lock()
	if entry, ok := r.eng.routes[r.key]; ok {
		if entry.resp.Headers == nil {
			entry.resp.Headers = make(http.Header)
		}
		entry.resp.Headers.Set(key, value)
		r.eng.routes[r.key] = entry
	}
	r.eng.mu.Unlock()
	return r
}

// AddHeader appends value to header key on this route's static response.
func (r *Route) AddHeader(key, value string) *Route {
	if r == nil || r.eng == nil {
		return r
	}
	r.eng.mu.Lock()
	if entry, ok := r.eng.routes[r.key]; ok {
		if entry.resp.Headers == nil {
			entry.resp.Headers = make(http.Header)
		}
		entry.resp.Headers.Add(key, value)
		r.eng.routes[r.key] = entry
	}
	r.eng.mu.Unlock()
	return r
}

// WithBarrier attaches b to gate this route's response until b is released or
// the request context is canceled. Attached barriers are automatically released
// during tb.Cleanup so failed tests do not leak blocked worker goroutines.
func (r *Route) WithBarrier(b *Barrier) *Route {
	if r == nil || r.eng == nil {
		return r
	}
	r.eng.mu.Lock()
	if entry, ok := r.eng.routes[r.key]; ok {
		entry.resp.Barrier = b
		r.eng.routes[r.key] = entry
		if b != nil {
			r.eng.barriers = append(r.eng.barriers, b)
		}
	}
	r.eng.mu.Unlock()
	return r
}

type engine struct {
	tb   testing.TB
	opts options

	mu                 sync.Mutex
	routes             map[routeKey]routeEntry
	matchers           []dynamicMatcher
	barriers           []*Barrier
	calls              []Request
	unexpected         []Request
	reportedUnexpected int
}

func newEngine(tb testing.TB, opts ...Option) *engine {
	cfg := defaultOptions()
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	e := &engine{
		tb:     tb,
		opts:   cfg,
		routes: make(map[routeKey]routeEntry),
	}
	if tb != nil {
		tb.Cleanup(func() {
			e.cleanup()
		})
	}
	return e
}

func (e *engine) cleanup() {
	e.mu.Lock()
	barriers := make([]*Barrier, len(e.barriers))
	copy(barriers, e.barriers)
	e.mu.Unlock()

	for _, b := range barriers {
		b.Release()
	}

	if !e.opts.allowUnexpected {
		e.reportUnexpected(true)
	}
}

func (e *engine) fatalf(format string, args ...any) {
	if e.tb != nil {
		e.tb.Helper()
		e.tb.Fatalf(format, args...)
		return
	}
	panic(fmt.Sprintf(format, args...))
}

func (e *engine) errorf(format string, args ...any) {
	if e.tb != nil {
		e.tb.Helper()
		e.tb.Errorf(format, args...)
	}
}

func (e *engine) registerStatic(pattern string, resp Response) *Route {
	if e.tb != nil {
		e.tb.Helper()
	}
	key, err := parsePattern(pattern)
	if err != nil {
		e.fatalf("%v", err)
		return nil
	}
	if resp.Status != 0 && (resp.Status < 100 || resp.Status > 599) {
		e.fatalf("fetchtest: invalid HTTP status %d for %q", resp.Status, RedactPattern(pattern))
		return nil
	}
	cloned := resp.Clone()
	e.mu.Lock()
	e.routes[key] = routeEntry{resp: cloned}
	if cloned.Barrier != nil {
		e.barriers = append(e.barriers, cloned.Barrier)
	}
	e.mu.Unlock()
	return &Route{eng: e, key: key}
}

func (e *engine) registerJSON(pattern string, v any) *Route {
	if e.tb != nil {
		e.tb.Helper()
	}
	data, err := json.Marshal(v)
	if err != nil {
		e.fatalf("fetchtest: marshal JSON for %q: %v", RedactPattern(pattern), err)
		return nil
	}
	return e.registerStatic(pattern, Response{
		Status:  http.StatusOK,
		Headers: http.Header{"Content-Type": {"application/json"}},
		Body:    data,
	})
}

func (e *engine) registerText(pattern, body string) *Route {
	if e.tb != nil {
		e.tb.Helper()
	}
	return e.registerStatic(pattern, Response{
		Status:  http.StatusOK,
		Headers: http.Header{"Content-Type": {"text/plain; charset=utf-8"}},
		Body:    []byte(body),
	})
}

func (e *engine) registerBytes(pattern, contentType string, body []byte) *Route {
	if e.tb != nil {
		e.tb.Helper()
	}
	var hdr http.Header
	if contentType != "" {
		hdr = http.Header{"Content-Type": {contentType}}
	}
	return e.registerStatic(pattern, Response{
		Status:  http.StatusOK,
		Headers: hdr,
		Body:    bytes.Clone(body),
	})
}

func (e *engine) registerStatus(pattern string, code int) *Route {
	if e.tb != nil {
		e.tb.Helper()
	}
	return e.registerStatic(pattern, Response{Status: code})
}

func (e *engine) registerError(pattern string, err error) *Route {
	if e.tb != nil {
		e.tb.Helper()
	}
	if err == nil {
		e.fatalf("fetchtest: Error route %q requires a non-nil error", RedactPattern(pattern))
		return nil
	}
	return e.registerStatic(pattern, Response{Err: err})
}

func (e *engine) addFixtures(set *FixtureSet) {
	if set == nil {
		return
	}
	e.mu.Lock()
	for key, resp := range set.byKey {
		cloned := resp.Clone()
		e.routes[key] = routeEntry{resp: cloned}
		if cloned.Barrier != nil {
			e.barriers = append(e.barriers, cloned.Barrier)
		}
	}
	e.mu.Unlock()
}

func (e *engine) loadJSON(data []byte) {
	if e.tb != nil {
		e.tb.Helper()
	}
	set, err := ParseFixtures(data)
	if err != nil {
		e.fatalf("%v", err)
		return
	}
	e.addFixtures(set)
}

func (e *engine) loadFS(fsys fs.FS, name string) {
	if e.tb != nil {
		e.tb.Helper()
	}
	set, err := LoadFixturesFS(fsys, name)
	if err != nil {
		e.fatalf("%v", err)
		return
	}
	e.addFixtures(set)
}

func (e *engine) loadFile(path string) {
	if e.tb != nil {
		e.tb.Helper()
	}
	set, err := LoadFixturesFile(path)
	if err != nil {
		e.fatalf("%v", err)
		return
	}
	e.addFixtures(set)
}

func (e *engine) registerHandler(pattern string, h http.Handler) {
	if e.tb != nil {
		e.tb.Helper()
	}
	if h == nil {
		e.fatalf("fetchtest: nil handler for %q", RedactPattern(pattern))
		return
	}
	key, err := parsePattern(pattern)
	if err != nil {
		e.fatalf("%v", err)
		return
	}
	e.mu.Lock()
	e.routes[key] = routeEntry{handler: h}
	e.mu.Unlock()
}

func (e *engine) registerRoundTripper(pattern string, rt http.RoundTripper) {
	if e.tb != nil {
		e.tb.Helper()
	}
	if rt == nil {
		e.fatalf("fetchtest: nil RoundTripper for %q", RedactPattern(pattern))
		return
	}
	key, err := parsePattern(pattern)
	if err != nil {
		e.fatalf("%v", err)
		return
	}
	e.mu.Lock()
	e.routes[key] = routeEntry{transport: rt}
	e.mu.Unlock()
}

func (e *engine) registerMatcher(pred func(*http.Request) bool, h http.Handler, rt http.RoundTripper) {
	if e.tb != nil {
		e.tb.Helper()
	}
	if pred == nil {
		e.fatalf("fetchtest: nil matcher predicate")
		return
	}
	if h == nil && rt == nil {
		e.fatalf("fetchtest: nil matcher target")
		return
	}
	e.mu.Lock()
	e.matchers = append(e.matchers, dynamicMatcher{pred: pred, handler: h, transport: rt})
	e.mu.Unlock()
}

// resolve looks up a matching routeEntry without holding e.mu while running
// dynamic predicates.
func (e *engine) resolve(r *http.Request) (routeEntry, bool) {
	if r == nil {
		return routeEntry{}, false
	}
	keys := lookupKeys(r, e.opts.pathFallback)

	e.mu.Lock()
	for _, key := range keys {
		if entry, ok := e.routes[key]; ok {
			if entry.handler == nil && entry.transport == nil {
				entry.resp = entry.resp.Clone()
			}
			e.mu.Unlock()
			return entry, true
		}
	}
	matchers := make([]dynamicMatcher, len(e.matchers))
	copy(matchers, e.matchers)
	e.mu.Unlock()

	for _, m := range matchers {
		if m.pred(r) {
			return routeEntry{handler: m.handler, transport: m.transport}, true
		}
	}
	return routeEntry{}, false
}

func (e *engine) record(r *http.Request, matched, restoreBody bool) Request {
	snap := snapshotRequest(r, e.opts.maxBodyBytes, restoreBody)
	snap.Matched = matched
	e.mu.Lock()
	e.calls = append(e.calls, snap)
	if !matched {
		e.unexpected = append(e.unexpected, snap)
	}
	e.mu.Unlock()
	return snap
}

func (e *engine) callsSnapshot() []Request {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]Request, len(e.calls))
	for i, c := range e.calls {
		out[i] = c.Clone()
	}
	return out
}

func (e *engine) unexpectedSnapshot() []Request {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]Request, len(e.unexpected))
	for i, c := range e.unexpected {
		out[i] = c.Clone()
	}
	return out
}

func (e *engine) reset() {
	e.mu.Lock()
	e.calls = nil
	e.unexpected = nil
	e.reportedUnexpected = 0
	e.mu.Unlock()
}

func (e *engine) count(method, target string) int {
	method = strings.ToUpper(strings.TrimSpace(method))
	target = strings.TrimSpace(target)
	if target == "" {
		return 0
	}

	var wantScheme, wantHost, wantPath, wantQuery string
	var hasQuery bool

	if strings.HasPrefix(target, "/") {
		var err error
		var key routeKey
		key, err = parseTarget("", target)
		if err != nil {
			return 0
		}
		wantPath = key.path
		wantQuery = key.rawQuery
		hasQuery = key.hasQuery
	} else {
		key, err := parseTarget("", target)
		if err != nil {
			return 0
		}
		wantScheme = key.scheme
		wantHost = key.host
		wantPath = key.path
		wantQuery = key.rawQuery
		hasQuery = key.hasQuery
	}

	e.mu.Lock()
	defer e.mu.Unlock()
	n := 0
	for _, c := range e.calls {
		if method != "" && !strings.EqualFold(c.Method, method) {
			continue
		}
		if wantScheme != "" {
			if !strings.EqualFold(c.Scheme, wantScheme) {
				continue
			}
			if normalizeHost(wantScheme, c.Host) != wantHost {
				continue
			}
		}
		gotPath := c.Path
		if gotPath == "" {
			gotPath = "/"
		}
		if gotPath != wantPath {
			continue
		}
		if hasQuery && c.RawQuery != wantQuery {
			continue
		}
		n++
	}
	return n
}

func (e *engine) countPattern(pattern string) int {
	trimmed := strings.TrimSpace(pattern)
	if trimmed == "" {
		return 0
	}
	if first, rest, hasSpace := strings.Cut(trimmed, " "); hasSpace {
		return e.count(first, strings.TrimSpace(rest))
	}
	return e.count("", trimmed)
}

func (e *engine) assertCalled(pattern string, want int) {
	if e.tb != nil {
		e.tb.Helper()
	}
	got := e.countPattern(pattern)
	if got != want {
		e.errorf("fetchtest: expected %d call(s) matching %q, got %d (recorded: %s)",
			want, RedactPattern(pattern), got, formatRecordedCalls(e.callsSnapshot()))
	}
}

func (e *engine) assertNotCalled(pattern string) {
	if e.tb != nil {
		e.tb.Helper()
	}
	got := e.countPattern(pattern)
	if got != 0 {
		e.errorf("fetchtest: expected 0 calls matching %q, got %d (recorded: %s)",
			RedactPattern(pattern), got, formatRecordedCalls(e.callsSnapshot()))
	}
}

func (e *engine) reportUnexpected(onlyNew bool) {
	if e.tb != nil {
		e.tb.Helper()
	}
	e.mu.Lock()
	total := len(e.unexpected)
	if total == 0 || (onlyNew && total <= e.reportedUnexpected) {
		e.mu.Unlock()
		return
	}
	unexp := make([]Request, total)
	for i, c := range e.unexpected {
		unexp[i] = c.Clone()
	}
	e.reportedUnexpected = total
	e.mu.Unlock()

	e.errorf("fetchtest: %d unexpected HTTP request(s): %s", len(unexp), formatRecordedCalls(unexp))
}

func formatRecordedCalls(calls []Request) string {
	if len(calls) == 0 {
		return "none"
	}
	const maxListed = 20
	limit := min(len(calls), maxListed)
	parts := make([]string, limit)
	for i := range limit {
		parts[i] = calls[i].String()
	}
	summary := strings.Join(parts, ", ")
	if len(calls) > maxListed {
		summary += fmt.Sprintf(" ... (+%d more)", len(calls)-maxListed)
	}
	return summary
}

type restoredReadCloser struct {
	io.Reader
	io.Closer
}

func snapshotRequest(r *http.Request, maxBodyBytes int, restoreBody bool) Request {
	if r == nil {
		return Request{Method: http.MethodGet, Path: "/"}
	}
	method, scheme, host, path, rawQuery, _ := requestParts(r)
	rawURL := ""
	if r.URL != nil {
		rawURL = r.URL.String()
	}
	var hdr http.Header
	if r.Header != nil {
		hdr = r.Header.Clone()
	} else {
		hdr = make(http.Header)
	}

	var bodyCopy []byte
	var truncated bool

	if r.Body != nil && r.Body != http.NoBody {
		limit := int64(maxBodyBytes) + 1
		buf, _ := io.ReadAll(io.LimitReader(r.Body, limit))
		if len(buf) > maxBodyBytes {
			truncated = true
			if maxBodyBytes > 0 {
				bodyCopy = bytes.Clone(buf[:maxBodyBytes])
			}
		} else if len(buf) > 0 {
			bodyCopy = bytes.Clone(buf)
		}
		if restoreBody {
			orig := r.Body
			r.Body = &restoredReadCloser{
				Reader: io.MultiReader(bytes.NewReader(buf), orig),
				Closer: orig,
			}
		}
	}

	return Request{
		Method:        method,
		Scheme:        scheme,
		Host:          host,
		Path:          path,
		RawQuery:      rawQuery,
		URL:           rawURL,
		Headers:       hdr,
		Body:          bodyCopy,
		BodyTruncated: truncated,
	}
}

// Handler is a deterministic, thread-safe fixture http.Handler and request
// recorder suitable for fetch.Config.Handler and net/http/httptest.
//
// ServeHTTP never calls testing.TB failure methods from worker goroutines.
// Unmatched requests receive an explicit HTTP error response (501 by default)
// and are reported on the test goroutine during tb.Cleanup unless
// WithAllowUnexpected is configured.
type Handler struct {
	eng *engine
}

var _ http.Handler = (*Handler)(nil)

// New creates a strict Handler bound to tb. Unexpected requests are reported on
// the test goroutine via tb.Cleanup.
func New(tb testing.TB, opts ...Option) *Handler {
	if tb != nil {
		tb.Helper()
	}
	return &Handler{eng: newEngine(tb, opts...)}
}

// ServeHTTP implements http.Handler. Safe for concurrent calls from worker
// goroutines; never invokes testing.TB methods.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	entry, matched := h.eng.resolve(r)
	snap := h.eng.record(r, matched, entry.handler != nil)

	if !matched {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(h.eng.opts.unmatchedStatus)
		if requestMethod(r) != http.MethodHead && statusAllowsBody(h.eng.opts.unmatchedStatus) {
			_, _ = io.WriteString(w, "fetchtest: unexpected request "+snap.String()+"\n")
		}
		return
	}

	if entry.handler != nil {
		entry.handler.ServeHTTP(w, r)
		return
	}

	if entry.resp.Barrier != nil {
		if err := entry.resp.Barrier.Wait(r.Context()); err != nil {
			return
		}
	}
	writeStaticResponse(w, r, entry.resp)
}

// JSON registers a 200 OK JSON fixture for pattern (for example "GET /api/posts").
func (h *Handler) JSON(pattern string, v any) *Route {
	if h.eng.tb != nil {
		h.eng.tb.Helper()
	}
	return h.eng.registerJSON(pattern, v)
}

// Text registers a 200 OK UTF-8 text/plain fixture for pattern.
func (h *Handler) Text(pattern, body string) *Route {
	if h.eng.tb != nil {
		h.eng.tb.Helper()
	}
	return h.eng.registerText(pattern, body)
}

// Bytes registers a 200 OK raw body fixture for pattern with optional contentType.
func (h *Handler) Bytes(pattern, contentType string, body []byte) *Route {
	if h.eng.tb != nil {
		h.eng.tb.Helper()
	}
	return h.eng.registerBytes(pattern, contentType, body)
}

// Status registers an empty-body response with the given HTTP status code.
func (h *Handler) Status(pattern string, code int) *Route {
	if h.eng.tb != nil {
		h.eng.tb.Helper()
	}
	return h.eng.registerStatus(pattern, code)
}

// Respond registers a static Response for pattern.
func (h *Handler) Respond(pattern string, resp Response) *Route {
	if h.eng.tb != nil {
		h.eng.tb.Helper()
	}
	return h.eng.registerStatic(pattern, resp)
}

// Handle registers a custom http.Handler for requests matching pattern.
func (h *Handler) Handle(pattern string, handler http.Handler) {
	if h.eng.tb != nil {
		h.eng.tb.Helper()
	}
	h.eng.registerHandler(pattern, handler)
}

// HandleFunc registers a custom handler function for requests matching pattern.
func (h *Handler) HandleFunc(pattern string, fn func(http.ResponseWriter, *http.Request)) {
	if h.eng.tb != nil {
		h.eng.tb.Helper()
	}
	if fn == nil {
		h.eng.fatalf("fetchtest: nil handler func for %q", RedactPattern(pattern))
		return
	}
	h.eng.registerHandler(pattern, http.HandlerFunc(fn))
}

// Match registers a fallback predicate matcher checked in registration order
// when no exact route key matches.
func (h *Handler) Match(pred func(*http.Request) bool, handler http.Handler) {
	if h.eng.tb != nil {
		h.eng.tb.Helper()
	}
	h.eng.registerMatcher(pred, handler, nil)
}

// MatchFunc registers a fallback predicate matcher function checked in
// registration order when no exact route key matches.
func (h *Handler) MatchFunc(pred func(*http.Request) bool, fn func(http.ResponseWriter, *http.Request)) {
	if h.eng.tb != nil {
		h.eng.tb.Helper()
	}
	if fn == nil {
		h.eng.fatalf("fetchtest: nil matcher handler func")
		return
	}
	h.eng.registerMatcher(pred, http.HandlerFunc(fn), nil)
}

// LoadJSON parses pbssr-check-compatible JSON fixture bytes and registers all
// entries on h.
func (h *Handler) LoadJSON(data []byte) {
	if h.eng.tb != nil {
		h.eng.tb.Helper()
	}
	h.eng.loadJSON(data)
}

// LoadFS loads a pbssr-check-compatible JSON fixture file from fsys and
// registers all entries on h.
func (h *Handler) LoadFS(fsys fs.FS, name string) {
	if h.eng.tb != nil {
		h.eng.tb.Helper()
	}
	h.eng.loadFS(fsys, name)
}

// LoadFile loads a pbssr-check-compatible JSON fixture file from disk and
// registers all entries on h.
func (h *Handler) LoadFile(path string) {
	if h.eng.tb != nil {
		h.eng.tb.Helper()
	}
	h.eng.loadFile(path)
}

// AddFixtures registers all compiled fixtures from set on h.
func (h *Handler) AddFixtures(set *FixtureSet) {
	h.eng.addFixtures(set)
}

// Calls returns a thread-safe defensive copy of all recorded requests in
// arrival order.
func (h *Handler) Calls() []Request { return h.eng.callsSnapshot() }

// UnexpectedCalls returns a thread-safe defensive copy of all recorded
// unmatched requests in arrival order.
func (h *Handler) UnexpectedCalls() []Request { return h.eng.unexpectedSnapshot() }

// Count returns the number of recorded requests matching method (empty matches
// any method) and path (a path, path?query, or absolute URL).
func (h *Handler) Count(method, path string) int { return h.eng.count(method, path) }

// CountPattern returns the number of recorded requests matching pattern
// ("METHOD /path", "/path", or "METHOD https://host/path").
func (h *Handler) CountPattern(pattern string) int { return h.eng.countPattern(pattern) }

// AssertCalled fails the test (via tb.Errorf on the test goroutine) if the
// number of recorded requests matching pattern does not equal want.
func (h *Handler) AssertCalled(pattern string, want int) {
	if h.eng.tb != nil {
		h.eng.tb.Helper()
	}
	h.eng.assertCalled(pattern, want)
}

// AssertNotCalled fails the test (via tb.Errorf on the test goroutine) if any
// recorded request matches pattern.
func (h *Handler) AssertNotCalled(pattern string) {
	if h.eng.tb != nil {
		h.eng.tb.Helper()
	}
	h.eng.assertNotCalled(pattern)
}

// AssertNoUnexpected fails the test (via tb.Errorf on the test goroutine) if
// any unmatched requests were recorded.
func (h *Handler) AssertNoUnexpected() {
	if h.eng.tb != nil {
		h.eng.tb.Helper()
	}
	h.eng.reportUnexpected(false)
}

// Reset clears all recorded calls and unexpected requests while keeping
// registered fixtures intact.
func (h *Handler) Reset() { h.eng.reset() }

// Transport is a deterministic, thread-safe fake http.RoundTripper and request
// recorder suitable for outbound fetch.Config.Transport and http.Client tests.
//
// Transport is intentionally separate from Handler so in-process handlers and
// outbound network transports cannot be conflated. RoundTrip never falls
// through to the real network and never calls testing.TB failure methods from
// worker goroutines.
type Transport struct {
	eng *engine
}

var _ http.RoundTripper = (*Transport)(nil)

// NewTransport creates a strict Transport bound to tb. Unexpected requests
// return *UnexpectedRequestError (wrapping ErrUnexpectedRequest) and are
// reported on the test goroutine via tb.Cleanup.
func NewTransport(tb testing.TB, opts ...Option) *Transport {
	if tb != nil {
		tb.Helper()
	}
	return &Transport{eng: newEngine(tb, opts...)}
}

// RoundTripFunc adapts a function to http.RoundTripper.
type RoundTripFunc func(*http.Request) (*http.Response, error)

// RoundTrip implements http.RoundTripper.
func (f RoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

// RoundTrip implements http.RoundTripper. Safe for concurrent calls from worker
// goroutines; never invokes testing.TB methods and never dials the network.
func (t *Transport) RoundTrip(r *http.Request) (*http.Response, error) {
	entry, matched := t.eng.resolve(r)
	snap := t.eng.record(r, matched, entry.transport != nil)

	if !matched {
		closeRequestBody(r)
		return nil, &UnexpectedRequestError{Request: snap.Clone()}
	}

	if entry.transport != nil {
		return entry.transport.RoundTrip(r)
	}

	defer closeRequestBody(r)

	if entry.resp.Barrier != nil {
		ctx := r.Context()
		if err := entry.resp.Barrier.Wait(ctx); err != nil {
			return nil, err
		}
	}

	if entry.resp.Err != nil {
		return nil, entry.resp.Err
	}

	return buildHTTPResponse(r, entry.resp), nil
}

func closeRequestBody(r *http.Request) {
	if r != nil && r.Body != nil {
		_ = r.Body.Close()
	}
}

func buildHTTPResponse(r *http.Request, resp Response) *http.Response {
	status := resp.normalizedStatus()
	hdr := resp.Headers.Clone()
	if hdr == nil {
		hdr = make(http.Header)
	}

	var body io.ReadCloser = http.NoBody
	var contentLength int64
	if requestMethod(r) != http.MethodHead && statusAllowsBody(status) && len(resp.Body) > 0 {
		bodyCopy := bytes.Clone(resp.Body)
		body = io.NopCloser(bytes.NewReader(bodyCopy))
		contentLength = int64(len(bodyCopy))
	} else if requestMethod(r) == http.MethodHead && len(resp.Body) > 0 {
		contentLength = int64(len(resp.Body))
	}

	return &http.Response{
		Status:        fmt.Sprintf("%d %s", status, http.StatusText(status)),
		StatusCode:    status,
		Proto:         "HTTP/1.1",
		ProtoMajor:    1,
		ProtoMinor:    1,
		Header:        hdr,
		Body:          body,
		ContentLength: contentLength,
		Request:       r,
	}
}

// JSON registers a 200 OK JSON fixture for pattern (for example
// "GET https://api.example/posts").
func (t *Transport) JSON(pattern string, v any) *Route {
	if t.eng.tb != nil {
		t.eng.tb.Helper()
	}
	return t.eng.registerJSON(pattern, v)
}

// Text registers a 200 OK UTF-8 text/plain fixture for pattern.
func (t *Transport) Text(pattern, body string) *Route {
	if t.eng.tb != nil {
		t.eng.tb.Helper()
	}
	return t.eng.registerText(pattern, body)
}

// Bytes registers a 200 OK raw body fixture for pattern with optional contentType.
func (t *Transport) Bytes(pattern, contentType string, body []byte) *Route {
	if t.eng.tb != nil {
		t.eng.tb.Helper()
	}
	return t.eng.registerBytes(pattern, contentType, body)
}

// Status registers an empty-body response with the given HTTP status code.
func (t *Transport) Status(pattern string, code int) *Route {
	if t.eng.tb != nil {
		t.eng.tb.Helper()
	}
	return t.eng.registerStatus(pattern, code)
}

// Respond registers a static Response for pattern.
func (t *Transport) Respond(pattern string, resp Response) *Route {
	if t.eng.tb != nil {
		t.eng.tb.Helper()
	}
	return t.eng.registerStatic(pattern, resp)
}

// Error registers a deterministic transport error for requests matching pattern.
func (t *Transport) Error(pattern string, err error) *Route {
	if t.eng.tb != nil {
		t.eng.tb.Helper()
	}
	return t.eng.registerError(pattern, err)
}

// Handle registers a custom http.RoundTripper for requests matching pattern.
func (t *Transport) Handle(pattern string, rt http.RoundTripper) {
	if t.eng.tb != nil {
		t.eng.tb.Helper()
	}
	t.eng.registerRoundTripper(pattern, rt)
}

// HandleFunc registers a custom RoundTrip function for requests matching pattern.
func (t *Transport) HandleFunc(pattern string, fn func(*http.Request) (*http.Response, error)) {
	if t.eng.tb != nil {
		t.eng.tb.Helper()
	}
	if fn == nil {
		t.eng.fatalf("fetchtest: nil RoundTrip func for %q", RedactPattern(pattern))
		return
	}
	t.eng.registerRoundTripper(pattern, RoundTripFunc(fn))
}

// Match registers a fallback predicate matcher checked in registration order
// when no exact route key matches.
func (t *Transport) Match(pred func(*http.Request) bool, rt http.RoundTripper) {
	if t.eng.tb != nil {
		t.eng.tb.Helper()
	}
	t.eng.registerMatcher(pred, nil, rt)
}

// MatchFunc registers a fallback predicate matcher function checked in
// registration order when no exact route key matches.
func (t *Transport) MatchFunc(pred func(*http.Request) bool, fn func(*http.Request) (*http.Response, error)) {
	if t.eng.tb != nil {
		t.eng.tb.Helper()
	}
	if fn == nil {
		t.eng.fatalf("fetchtest: nil matcher RoundTrip func")
		return
	}
	t.eng.registerMatcher(pred, nil, RoundTripFunc(fn))
}

// LoadJSON parses pbssr-check-compatible JSON fixture bytes and registers all
// entries on t.
func (t *Transport) LoadJSON(data []byte) {
	if t.eng.tb != nil {
		t.eng.tb.Helper()
	}
	t.eng.loadJSON(data)
}

// LoadFS loads a pbssr-check-compatible JSON fixture file from fsys and
// registers all entries on t.
func (t *Transport) LoadFS(fsys fs.FS, name string) {
	if t.eng.tb != nil {
		t.eng.tb.Helper()
	}
	t.eng.loadFS(fsys, name)
}

// LoadFile loads a pbssr-check-compatible JSON fixture file from disk and
// registers all entries on t.
func (t *Transport) LoadFile(path string) {
	if t.eng.tb != nil {
		t.eng.tb.Helper()
	}
	t.eng.loadFile(path)
}

// AddFixtures registers all compiled fixtures from set on t.
func (t *Transport) AddFixtures(set *FixtureSet) {
	t.eng.addFixtures(set)
}

// Calls returns a thread-safe defensive copy of all recorded requests in
// arrival order.
func (t *Transport) Calls() []Request { return t.eng.callsSnapshot() }

// UnexpectedCalls returns a thread-safe defensive copy of all recorded
// unmatched requests in arrival order.
func (t *Transport) UnexpectedCalls() []Request { return t.eng.unexpectedSnapshot() }

// Count returns the number of recorded requests matching method (empty matches
// any method) and target (a path, path?query, or absolute URL).
func (t *Transport) Count(method, target string) int { return t.eng.count(method, target) }

// CountPattern returns the number of recorded requests matching pattern
// ("METHOD https://host/path", "https://host/path", or "METHOD /path").
func (t *Transport) CountPattern(pattern string) int { return t.eng.countPattern(pattern) }

// AssertCalled fails the test (via tb.Errorf on the test goroutine) if the
// number of recorded requests matching pattern does not equal want.
func (t *Transport) AssertCalled(pattern string, want int) {
	if t.eng.tb != nil {
		t.eng.tb.Helper()
	}
	t.eng.assertCalled(pattern, want)
}

// AssertNotCalled fails the test (via tb.Errorf on the test goroutine) if any
// recorded request matches pattern.
func (t *Transport) AssertNotCalled(pattern string) {
	if t.eng.tb != nil {
		t.eng.tb.Helper()
	}
	t.eng.assertNotCalled(pattern)
}

// AssertNoUnexpected fails the test (via tb.Errorf on the test goroutine) if
// any unmatched requests were recorded.
func (t *Transport) AssertNoUnexpected() {
	if t.eng.tb != nil {
		t.eng.tb.Helper()
	}
	t.eng.reportUnexpected(false)
}

// Reset clears all recorded calls and unexpected requests while keeping
// registered fixtures intact.
func (t *Transport) Reset() { t.eng.reset() }
