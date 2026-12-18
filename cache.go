package pbssr

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/nedpals/playground/pbssr/runtime"
)

const (
	defaultCacheTTL          = 30 * time.Second
	defaultCacheMaxEntries   = 1000
	defaultCacheMaxBytes     = int64(64 << 20) // 64 MiB
	defaultCacheStoreTimeout = 250 * time.Millisecond
	cacheScopeVersion        = "pbssr-cache-v1"
)

// CacheStatus describes how a ResponseCache served a request.
type CacheStatus string

const (
	CacheHit       CacheStatus = "HIT"
	CacheStale     CacheStatus = "STALE"
	CacheMiss      CacheStatus = "MISS"
	CacheCoalesced CacheStatus = "COALESCED"
	CacheBypass    CacheStatus = "BYPASS"
)

// CacheConfig configures a ResponseCache.
type CacheConfig struct {
	// Allow narrows cache eligibility. A nil predicate permits standalone use and
	// explicit ServeCachedPage calls. Site catch-all routes require an allowlist.
	Allow func(*http.Request) bool
	// TTL is how long a cached response stays fresh. Defaults to 30s if <= 0.
	TTL time.Duration
	// StaleWhileRevalidate is an optional grace window after TTL during which
	// stale entries are served immediately while a single background refresh
	// updates the cache. Defaults to 0 (disabled).
	StaleWhileRevalidate time.Duration
	// MaxInFlight bounds cache-owned miss and refresh goroutines, including
	// invalidated work until it exits. Defaults to 64. At capacity new misses
	// render synchronously without caching and stale hits skip refresh.
	MaxInFlight int
	// MaxEntries is the maximum number of cached entries. Defaults to 1000 if <= 0.
	MaxEntries int
	// MaxBytes is the maximum total cached response body bytes. Defaults to 64 MiB if <= 0.
	// Single responses larger than MaxBytes/4 are served without caching.
	MaxBytes int64
	// KeyFunc can reject a request or add a variant to the mandatory key.
	// Empty keys bypass the cache. opts.Origin is resolved and normalized.
	// Treat callback inputs as read-only.
	KeyFunc func(req *http.Request, opts FetchOptions) (key string, cacheable bool)
	// StatusCodes restricts sharing and storage to a subset of 200, 301 and 308.
	// Nil allows all three. An empty slice disables sharing and storage.
	StatusCodes []int
	// CacheableResponse can veto sharing and storage after mandatory checks.
	CacheableResponse func(res *http.Response) bool
	// Now provides the current time. Defaults to time.Now.
	Now func() time.Time
	// Observer receives structured cache decision events outside internal locks.
	// Defaults to the wrapped Renderer's observer when nil. Request-scoped
	// events use the request context; background refreshes and explicit
	// invalidation/close use a documented lifecycle context.
	Observer DecisionObserver
	// Store optionally configures a shared external cache backend (such as Redis).
	// When nil, ResponseCache uses its built-in bounded in-memory LRU.
	Store CacheStore
	// Namespace isolates entries for this application/environment/site in Store.
	// Required when Store is non-nil; must not be empty or contain whitespace
	// or control characters.
	Namespace string
	// StoreTimeout bounds each external Store operation. Defaults to 250ms when 0.
	// Negative values fail validation.
	StoreTimeout time.Duration
	// ArtifactIdentity optionally mixes cross-process build/template identity
	// into the computed storage scope. Site populates this automatically from
	// template, shell, manifest requires, clientDir, and site policy.
	ArtifactIdentity string
}

// ValidateConfig rejects negative cache limits and invalid external store
// settings. Zero selects the documented safe default (TTL 30s, MaxInFlight 64,
// MaxEntries 1000, MaxBytes 64 MiB, StoreTimeout 250ms, StaleWhileRevalidate
// disabled); positive values set explicit bounds.
// Errors wrap runtime.ErrInvalidConfig (aliased as ErrInvalidConfig).
func (cfg CacheConfig) ValidateConfig() error {
	if cfg.TTL < 0 {
		return fmt.Errorf("%w: CacheConfig.TTL must be zero or positive (got %v)", ErrInvalidConfig, cfg.TTL)
	}
	if cfg.StaleWhileRevalidate < 0 {
		return fmt.Errorf("%w: CacheConfig.StaleWhileRevalidate must be zero or positive (got %v)", ErrInvalidConfig, cfg.StaleWhileRevalidate)
	}
	if cfg.StoreTimeout < 0 {
		return fmt.Errorf("%w: CacheConfig.StoreTimeout must be zero or positive (got %v)", ErrInvalidConfig, cfg.StoreTimeout)
	}
	for _, limit := range []struct {
		name  string
		value int64
	}{
		{"MaxInFlight", int64(cfg.MaxInFlight)},
		{"MaxEntries", int64(cfg.MaxEntries)},
		{"MaxBytes", cfg.MaxBytes},
	} {
		if limit.value < 0 {
			return fmt.Errorf("%w: CacheConfig.%s must be zero or positive (got %d)", ErrInvalidConfig, limit.name, limit.value)
		}
	}
	if cfg.Store != nil {
		if cfg.Namespace == "" {
			return fmt.Errorf("%w: CacheConfig.Namespace is required when CacheConfig.Store is set", ErrInvalidConfig)
		}
		for _, r := range cfg.Namespace {
			if unicode.IsSpace(r) || unicode.IsControl(r) || r == '{' || r == '}' {
				return fmt.Errorf("%w: CacheConfig.Namespace must not contain whitespace, control characters, or '{'/'}'", ErrInvalidConfig)
			}
		}
	}
	return nil
}

// CacheStats reports hit/miss counters and current occupancy for a ResponseCache.
type CacheStats struct {
	Hits      int64 // Fresh entries served.
	StaleHits int64 // Stale entries served during stale-while-revalidate.
	Misses    int64 // Lookups that started a render, including late rejections.
	Coalesced int64 // Requests served from a shared result of an in-flight render.
	Bypasses  int64 // Requests served independently, including rejected responses.
	Entries   int   // Current cached entry count.
	Bytes     int64 // Current cached response body bytes.
	Evictions int64 // Entries removed to enforce MaxEntries or MaxBytes.
}

// DefaultCacheKey returns the mandatory key within one renderer/site cache.
// The host owns the classification and partition of public application data.
// It uses opts.Origin or the local default. Use ResponseCache.Key to apply
// the renderer's trusted proxy policy.
func DefaultCacheKey(req *http.Request, opts FetchOptions) (string, bool) {
	resolved, err := resolveFetchOptions(req, opts, nil)
	if err != nil {
		return "", false
	}
	resolved, err = prepareResolvedFetchOptions(resolved)
	if err != nil {
		return "", false
	}
	key, ok := requestCacheKey(req, resolved, decide(req, resolved.callbackOptions(), nil))
	return key, ok
}

func requestCacheKey(req *http.Request, opts resolvedFetchOptions, decision requestDecision) (string, bool) {
	key, ok, _ := requestCacheKeyWithReason(req, opts, decision)
	return key, ok
}

func requestCacheKeyWithReason(req *http.Request, opts resolvedFetchOptions, decision requestDecision) (string, bool, string) {
	if decision.bypass != "" {
		return "", false, decision.bypass
	}
	if req.URL.Opaque != "" {
		return "", false, "opaque_url"
	}
	if len(opts.RequestHeaders) > 0 || len(opts.SubrequestHeaders) > 0 {
		return "", false, "forwarded_headers"
	}
	authority := opts.Origin
	// Preserve the default-origin invalidation prefix.
	if authority == "http://127.0.0.1" {
		authority = ""
	}
	// Keep URL prefixes usable for invalidation across all variants.
	uri := req.URL.RequestURI()
	if strings.ContainsRune(uri, '\x00') {
		return "", false, "invalid_uri"
	}
	key := req.Method + "|" + authority + "|" + uri
	if opts.CachePartition != "" {
		key = "partition=" + url.QueryEscape(opts.CachePartition) + "|" + key
	}
	// Cookie and Authorization are absent by policy. Vary: Accept-Encoding
	// requires a real variant, including repeated values and absent vs empty.
	var encodings []string
	for name, values := range req.Header {
		if strings.EqualFold(name, "Accept-Encoding") {
			if encodings != nil || len(values) == 0 {
				return "", false, "invalid_accept_encoding"
			}
			encodings = values
		}
	}
	if encodings != nil {
		var variant strings.Builder
		for _, value := range encodings {
			variant.WriteString("\x00encoding=")
			variant.WriteString(url.QueryEscape(value))
		}
		key += variant.String()
	}
	return key, true, ""
}

// DefaultCacheableResponse reports mandatory response eligibility. A cache
// may further restrict statuses, reject a response or decline oversized bodies.
func DefaultCacheableResponse(res *http.Response) bool {
	if res == nil {
		return false
	}
	switch res.StatusCode {
	case http.StatusOK, http.StatusMovedPermanently, http.StatusPermanentRedirect:
		return !hasResponsePrivacyHeaders(res.Header, true)
	default:
		return false
	}
}

func (c *ResponseCache) evaluateStore(res *http.Response, size int) (bool, string) {
	if res == nil {
		return false, "nil_response"
	}
	switch res.StatusCode {
	case http.StatusOK, http.StatusMovedPermanently, http.StatusPermanentRedirect:
	default:
		return false, "status"
	}
	if c.cfg.StatusCodes != nil && !slices.Contains(c.cfg.StatusCodes, res.StatusCode) {
		return false, "status"
	}
	if reason := responsePrivacyHeaderReason(res.Header, true); reason != "" {
		return false, reason
	}
	if int64(size) > c.cfg.MaxBytes/4 {
		return false, "response_too_large"
	}
	if c.cfg.CacheableResponse != nil && !c.cfg.CacheableResponse(res) {
		return false, "predicate_rejected"
	}
	return true, ""
}

func hasCacheDirective(header http.Header, names ...string) bool {
	for key, values := range header {
		if strings.EqualFold(key, "Cache-Control") && containsCacheDirective(values, names) {
			return true
		}
	}
	return false
}

func containsCacheDirective(values, names []string) bool {
	for _, value := range values {
		for part := range strings.SplitSeq(value, ",") {
			token, _, _ := strings.Cut(part, "=")
			for _, name := range names {
				if strings.EqualFold(strings.TrimSpace(token), name) {
					return true
				}
			}
		}
	}
	return false
}

type cacheEntry struct {
	key           string
	statusCode    int
	status        string
	header        http.Header
	body          []byte
	contentLength int64
	freshUntil    time.Time
	staleUntil    time.Time
}

// cacheEntryState is the implicit freshness lifecycle of a stored response.
type cacheEntryState uint8

const (
	cacheEntryFresh cacheEntryState = iota
	cacheEntryStale
	cacheEntryExpired
)

// stateAt classifies the entry at now. freshUntil is exclusive: once now
// reaches it the entry is no longer fresh. Without stale-while-revalidate,
// staleUntil equals freshUntil, so the entry becomes expired immediately.
func (e *cacheEntry) stateAt(now time.Time) cacheEntryState {
	if now.Before(e.freshUntil) {
		return cacheEntryFresh
	}
	if now.Before(e.staleUntil) {
		return cacheEntryStale
	}
	return cacheEntryExpired
}

func newCacheEntry(key string, res *http.Response, body []byte, now time.Time, ttl, swr time.Duration) *cacheEntry {
	freshUntil := now.Add(ttl)
	staleUntil := freshUntil
	if swr > 0 {
		staleUntil = freshUntil.Add(swr)
	}
	var hdr http.Header
	if res.Header != nil {
		hdr = res.Header.Clone()
	}
	return &cacheEntry{
		key:           key,
		statusCode:    res.StatusCode,
		status:        res.Status,
		header:        hdr,
		body:          body,
		contentLength: res.ContentLength,
		freshUntil:    freshUntil,
		staleUntil:    staleUntil,
	}
}

func (e *cacheEntry) cloneResponse(req *http.Request) *http.Response {
	var hdr http.Header
	if e.header != nil {
		hdr = e.header.Clone()
	} else {
		hdr = make(http.Header)
	}
	return &http.Response{
		StatusCode:    e.statusCode,
		Status:        e.status,
		Header:        hdr,
		Body:          io.NopCloser(bytes.NewReader(e.body)),
		ContentLength: e.contentLength,
		Request:       req,
	}
}

func (e *cacheEntry) toRecord() CacheRecord {
	var hdr http.Header
	if e.header != nil {
		hdr = e.header.Clone()
	}
	return CacheRecord{
		StatusCode:    e.statusCode,
		Status:        e.status,
		Header:        hdr,
		Body:          bytes.Clone(e.body),
		ContentLength: e.contentLength,
		FreshUntil:    e.freshUntil,
		StaleUntil:    e.staleUntil,
	}
}

type inflightCall struct {
	done      chan struct{}
	entry     *cacheEntry
	err       error
	rejection string
	shared    bool // published only on completion, after all policy checks
	method    string
	revision  int64
	scope     string
	token     backendToken
}

// cacheLifecycleState is the explicit cache shutdown state machine:
// open admits lookups and background work; closing rejects new work and waits
// for cache-owned goroutines after cancellation; closed has drained and purged.
type cacheLifecycleState int32

const (
	cacheStateOpen cacheLifecycleState = iota
	cacheStateClosing
	cacheStateClosed
)

// ResponseCache wraps a Renderer with bounded LRU/TTL caching, singleflight
// request coalescing, and optional Stale-While-Revalidate background refreshes.
type ResponseCache struct {
	renderer *Renderer
	cfg      CacheConfig
	cfgErr   error
	backend  cacheStorageBackend

	state     atomic.Int32 // cacheLifecycleState
	hits      atomic.Int64
	staleHits atomic.Int64
	misses    atomic.Int64
	coalesced atomic.Int64
	bypasses  atomic.Int64

	bgCtx    context.Context
	bgCancel context.CancelFunc
	bgWg     sync.WaitGroup

	closeOnce sync.Once
	closeDone chan struct{}

	mu           sync.Mutex
	revision     int64 // namespace for entries, inflight and revalidating
	lastDigest   string
	lastScope    string
	active       int
	inflight     map[string]*inflightCall
	revalidating map[string]*inflightCall
}

func (c *ResponseCache) lifecycle() cacheLifecycleState {
	return cacheLifecycleState(c.state.Load())
}

func (c *ResponseCache) isClosed() bool {
	return c.lifecycle() != cacheStateOpen
}

// NewResponseCache opts all eligible requests into shared caching. Mount it
// only on shareable routes or set CacheConfig.Allow to restrict them.
// The cache checks JS response headers before applying the private default
// to the copy returned to each caller.
// Invalid negative limits are retained as a configuration error reported by
// Fetch, Close, and Shutdown instead of being silently replaced.
func NewResponseCache(renderer *Renderer, cfg CacheConfig) *ResponseCache {
	cfgErr := cfg.ValidateConfig()
	if cfg.TTL == 0 {
		cfg.TTL = defaultCacheTTL
	}
	if cfg.MaxInFlight == 0 {
		cfg.MaxInFlight = 64
	}
	if cfg.MaxEntries == 0 {
		cfg.MaxEntries = defaultCacheMaxEntries
	}
	if cfg.MaxBytes == 0 {
		cfg.MaxBytes = defaultCacheMaxBytes
	}
	if cfg.StoreTimeout == 0 {
		cfg.StoreTimeout = defaultCacheStoreTimeout
	}
	cfg.StatusCodes = slices.Clone(cfg.StatusCodes)
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Observer == nil && renderer != nil {
		cfg.Observer = renderer.Observer()
	}
	bgCtx, bgCancel := context.WithCancel(context.Background())
	c := &ResponseCache{
		renderer:     renderer,
		cfg:          cfg,
		cfgErr:       cfgErr,
		bgCtx:        bgCtx,
		bgCancel:     bgCancel,
		closeDone:    make(chan struct{}),
		inflight:     make(map[string]*inflightCall),
		revalidating: make(map[string]*inflightCall),
	}
	if cfg.Store != nil {
		c.backend = &externalCacheBackend{
			store:     cfg.Store,
			namespace: cfg.Namespace,
			timeout:   cfg.StoreTimeout,
			maxBytes:  cfg.MaxBytes,
			now:       cfg.Now,
			evaluate:  c.evaluateStore,
		}
	} else {
		c.backend = newLocalCacheBackend(cfg.MaxEntries, cfg.MaxBytes, cfg.Now)
	}
	return c
}

// Key returns the complete key for Invalidate, including the custom variant.
// Use prepared options for Site pages.
func (c *ResponseCache) Key(req *http.Request, opts FetchOptions) (string, bool) {
	prepared, err := prepareFetchOptions(opts)
	if err != nil {
		return "", false
	}
	opts = prepared
	var proxy *TrustedProxyPolicy
	if c.renderer != nil {
		if c.renderer.checkFetchHeaders(req, opts) != nil {
			return "", false
		}
		proxy = c.renderer.cfg.TrustedProxy
	}
	resolved, err := resolveFetchOptions(req, opts, proxy)
	if err != nil {
		return "", false
	}
	resolved, err = prepareResolvedFetchOptions(resolved)
	if err != nil {
		return "", false
	}
	return c.key(req, resolved, decide(req, resolved.callbackOptions(), nil))
}

// Observer returns the configured cache decision observer, if any.
func (c *ResponseCache) Observer() DecisionObserver {
	if c == nil {
		return nil
	}
	return c.cfg.Observer
}

func (c *ResponseCache) emit(ctx context.Context, ev DecisionEvent) {
	if c == nil {
		return
	}
	runtime.EmitDecision(ctx, c.cfg.Observer, ev)
}

func (c *ResponseCache) key(req *http.Request, opts resolvedFetchOptions, decision requestDecision) (string, bool) {
	key, ok, _ := c.keyWithReason(req, opts, decision)
	return key, ok
}

func (c *ResponseCache) keyWithReason(req *http.Request, opts resolvedFetchOptions, decision requestDecision) (string, bool, string) {
	key, ok, reason := requestCacheKeyWithReason(req, opts, decision)
	if ok && !decision.explicitPage && c.cfg.Allow != nil && !c.cfg.Allow(req.Clone(req.Context())) {
		return "", false, "route_denied"
	}
	if !ok || c.cfg.KeyFunc == nil {
		return key, ok, reason
	}
	variant, ok := c.cfg.KeyFunc(req.Clone(req.Context()), opts.callbackOptions())
	if !ok || variant == "" {
		return "", false, "key_func_rejected"
	}
	sum := sha256.Sum256([]byte(variant))
	return key + "\x00custom=" + hex.EncodeToString(sum[:]), true, ""
}

// Fetch serves req from cache when eligible, falling back to the underlying Renderer.
func (c *ResponseCache) Fetch(req *http.Request, opts FetchOptions) (*http.Response, error) {
	res, _, err := c.FetchWithStatus(req, opts)
	return res, err
}

// FetchWithStatus also returns CacheBypass when a safety check rejects the
// request or the rendered response. Only the initiating caller sees a rejected
// response. Waiters render independently.
func (c *ResponseCache) FetchWithStatus(req *http.Request, opts FetchOptions) (*http.Response, CacheStatus, error) {
	prepared, err := prepareFetchOptions(opts)
	if err != nil {
		return nil, "", err
	}
	return c.fetchWithStatus(req, prepared, decide(req, prepared, nil))
}

func (c *ResponseCache) fetchWithStatus(req *http.Request, options FetchOptions, decision requestDecision) (*http.Response, CacheStatus, error) {
	if c.cfgErr != nil {
		return nil, "", c.cfgErr
	}
	if c.isClosed() {
		return nil, "", ErrClosed
	}
	if c.renderer == nil {
		return nil, "", errors.New("pbssr: response cache has nil renderer")
	}
	opts, err := c.renderer.resolveFetchOptions(req, options)
	if err != nil {
		return nil, "", err
	}
	if canProceedToFetch(req) {
		c.renderer.selectExecution(req, opts, &decision)
	}
	return c.fetchResolvedWithStatus(req, opts, decision)
}

func (c *ResponseCache) fetchResolvedWithStatus(req *http.Request, opts resolvedFetchOptions, decision requestDecision) (*http.Response, CacheStatus, error) {
	res, status, err := c.lookup(req, opts, decision)
	if res != nil {
		decision.defaultControl(res.Header)
	}
	return res, status, err
}
func computeCacheScope(bundleDigest, artifactIdentity string, statusCodes []int, maxBytes int64) string {
	h := sha256.New()
	writeScopeField(h, cacheScopeVersion)
	writeScopeField(h, bundleDigest)
	writeScopeField(h, artifactIdentity)

	normalized := statusCodes
	if normalized == nil {
		normalized = []int{http.StatusOK, http.StatusMovedPermanently, http.StatusPermanentRedirect}
	} else {
		normalized = slices.Clone(normalized)
		slices.Sort(normalized)
		normalized = slices.Compact(normalized)
	}
	var buf [8]byte
	binary.BigEndian.PutUint64(buf[:], uint64(len(normalized)))
	h.Write(buf[:])
	for _, code := range normalized {
		binary.BigEndian.PutUint64(buf[:], uint64(code))
		h.Write(buf[:])
	}
	binary.BigEndian.PutUint64(buf[:], uint64(maxBytes))
	h.Write(buf[:])
	return hex.EncodeToString(h.Sum(nil))
}

func writeScopeField(h io.Writer, s string) {
	var lenBuf [8]byte
	binary.BigEndian.PutUint64(lenBuf[:], uint64(len(s)))
	_, _ = h.Write(lenBuf[:])
	_, _ = io.WriteString(h, s)
}

func (c *ResponseCache) scopeForDigest(digest string) string {
	c.mu.Lock()
	if c.lastScope != "" && c.lastDigest == digest {
		scope := c.lastScope
		c.mu.Unlock()
		return scope
	}
	c.mu.Unlock()

	scope := computeCacheScope(digest, c.cfg.ArtifactIdentity, c.cfg.StatusCodes, c.cfg.MaxBytes)
	c.mu.Lock()
	c.lastDigest = digest
	c.lastScope = scope
	c.mu.Unlock()
	return scope
}

func (c *ResponseCache) resolveScope(ctx context.Context) (string, error) {
	if !c.backend.needsScope() {
		return "", nil
	}
	if c.renderer == nil || c.renderer.rt == nil {
		return c.scopeForDigest(""), nil
	}
	rev, err := c.renderer.rt.CheckedBundle(ctx)
	if err != nil {
		return "", err
	}
	return c.scopeForDigest(rev.Digest), nil
}

func (c *ResponseCache) lookup(req *http.Request, opts resolvedFetchOptions, decision requestDecision) (*http.Response, CacheStatus, error) {
	ctx := requestContext(req)
	if c.cfgErr != nil {
		return nil, "", c.cfgErr
	}
	if c.isClosed() {
		return nil, "", ErrClosed
	}
	var err error
	opts, err = prepareResolvedFetchOptions(opts)
	if err != nil {
		return nil, "", err
	}
	key, cacheable, bypassReason := c.keyWithReason(req, opts, decision)
	if !cacheable {
		c.bypasses.Add(1)
		c.emit(ctx, DecisionEvent{
			Event:   EventCacheDecision,
			Outcome: "bypass",
			Reason:  bypassReason,
			Method:  reqMethod(req),
		})
		res, err := c.renderer.fetchResolved(req, opts, decision)
		return res, CacheBypass, err
	}

	// Background work can outlive the caller. Keep only immutable inputs
	// used by the buffered GET/HEAD renderer, never host headers or context values.
	// The prepared Context snapshot already happened once in
	// prepareResolvedFetchOptions, before key selection or stale return.
	opts.HostResponseHeaders = nil
	opts.RequestHeaders = nil
	opts.SubrequestHeaders = nil
	// Source checks and validation may run host code. Never hold mu here.
	bundleRev, err := c.renderer.rt.CheckedBundle(req.Context())
	if err != nil {
		return nil, "", err
	}
	revision := bundleRev.Number
	var scope string
	if c.backend.needsScope() {
		scope = c.scopeForDigest(bundleRev.Digest)
	}

	c.mu.Lock()
	if c.lifecycle() != cacheStateOpen {
		c.mu.Unlock()
		return nil, "", ErrClosed
	}
	syncedRev, revInvalidated := c.syncRevisionLocked()
	if syncedRev != revision {
		c.mu.Unlock()
		if revInvalidated {
			c.emit(ctx, DecisionEvent{Event: EventCacheDecision, Outcome: "invalidated", Reason: "revision_changed", Revision: syncedRev})
		}
		c.emit(ctx, DecisionEvent{
			Event:    EventCacheDecision,
			Outcome:  "bypass",
			Reason:   "revision_mismatch",
			Revision: revision,
			Method:   reqMethod(req),
		})
		return c.renderIndependent(req, opts, decision)
	}
	if call, ok := c.inflight[key]; ok {
		c.mu.Unlock()
		return c.waitInflight(req, opts, decision, call, revision, revInvalidated, syncedRev)
	}
	c.mu.Unlock()
	if revInvalidated {
		c.emit(ctx, DecisionEvent{Event: EventCacheDecision, Outcome: "invalidated", Reason: "revision_changed", Revision: syncedRev})
	}

	lookupRes, err := c.backend.get(req.Context(), scope, key, req)
	if err != nil {
		return nil, "", err
	}
	switch lookupRes.kind {
	case backendLookupBypass:
		c.emit(ctx, DecisionEvent{
			Event:    EventCacheDecision,
			Outcome:  "bypass",
			Reason:   lookupRes.reason,
			Revision: revision,
			Method:   reqMethod(req),
		})
		return c.renderIndependent(req, opts, decision)
	case backendLookupHit:
		if c.renderer.rt.Revision() != revision {
			c.emit(ctx, DecisionEvent{
				Event:    EventCacheDecision,
				Outcome:  "bypass",
				Reason:   "revision_mismatch",
				Revision: revision,
				Method:   reqMethod(req),
			})
			return c.renderIndependent(req, opts, decision)
		}
		switch lookupRes.freshness {
		case cacheEntryFresh:
			c.hits.Add(1)
			c.emit(ctx, DecisionEvent{
				Event:      EventCacheDecision,
				Outcome:    "hit",
				Reason:     "fresh",
				Revision:   revision,
				StatusCode: lookupRes.entry.statusCode,
				Method:     reqMethod(req),
			})
			return lookupRes.entry.cloneResponse(req), CacheHit, nil
		case cacheEntryStale:
			c.staleHits.Add(1)
			c.mu.Lock()
			if c.lifecycle() == cacheStateOpen && c.revision == revision && c.revalidating[key] == nil && c.inflight[key] == nil && c.active < c.cfg.MaxInFlight {
				c.startLocked(key, req, opts, decision, revision, scope, lookupRes.token, c.revalidating)
			}
			c.mu.Unlock()
			c.emit(ctx, DecisionEvent{
				Event:      EventCacheDecision,
				Outcome:    "stale",
				Reason:     "stale_while_revalidate",
				Revision:   revision,
				StatusCode: lookupRes.entry.statusCode,
				Method:     reqMethod(req),
			})
			return lookupRes.entry.cloneResponse(req), CacheStale, nil
		}
	}
	missReason := lookupRes.reason
	token := lookupRes.token

	c.mu.Lock()
	if c.lifecycle() != cacheStateOpen {
		c.mu.Unlock()
		return nil, "", ErrClosed
	}
	syncedRev, revInv2 := c.syncRevisionLocked()
	if syncedRev != revision {
		c.mu.Unlock()
		if revInv2 {
			c.emit(ctx, DecisionEvent{Event: EventCacheDecision, Outcome: "invalidated", Reason: "revision_changed", Revision: syncedRev})
		}
		c.emit(ctx, DecisionEvent{
			Event:    EventCacheDecision,
			Outcome:  "bypass",
			Reason:   "revision_mismatch",
			Revision: revision,
			Method:   reqMethod(req),
		})
		return c.renderIndependent(req, opts, decision)
	}
	if call, ok := c.inflight[key]; ok {
		c.mu.Unlock()
		return c.waitInflight(req, opts, decision, call, revision, revInv2, syncedRev)
	}
	if err := req.Context().Err(); err != nil {
		c.mu.Unlock()
		if revInv2 {
			c.emit(ctx, DecisionEvent{Event: EventCacheDecision, Outcome: "invalidated", Reason: "revision_changed", Revision: syncedRev})
		}
		return nil, "", err
	}
	if c.active >= c.cfg.MaxInFlight {
		c.mu.Unlock()
		if revInv2 {
			c.emit(ctx, DecisionEvent{Event: EventCacheDecision, Outcome: "invalidated", Reason: "revision_changed", Revision: syncedRev})
		}
		c.emit(ctx, DecisionEvent{
			Event:    EventCacheDecision,
			Outcome:  "bypass",
			Reason:   "max_inflight",
			Revision: revision,
			Method:   reqMethod(req),
		})
		return c.renderIndependent(req, opts, decision)
	}
	c.misses.Add(1)
	call := c.startLocked(key, req, opts, decision, revision, scope, token, c.inflight)
	c.mu.Unlock()
	if revInv2 {
		c.emit(ctx, DecisionEvent{Event: EventCacheDecision, Outcome: "invalidated", Reason: "revision_changed", Revision: syncedRev})
	}
	return c.waitMissCall(req, call, revision, missReason)
}

func (c *ResponseCache) waitInflight(req *http.Request, opts resolvedFetchOptions, decision requestDecision, call *inflightCall, revision int64, revInvalidated bool, syncedRev int64) (*http.Response, CacheStatus, error) {
	ctx := requestContext(req)
	c.emit(ctx, DecisionEvent{Event: EventCacheDecision, Outcome: "waiting", Reason: "inflight", Revision: revision, Method: reqMethod(req)})
	if revInvalidated {
		c.emit(ctx, DecisionEvent{Event: EventCacheDecision, Outcome: "invalidated", Reason: "revision_changed", Revision: syncedRev})
	}
	select {
	case <-call.done:
		if err := req.Context().Err(); err != nil {
			return nil, "", err
		}
		if !call.shared || c.isClosed() || c.renderer.rt.Revision() != revision {
			reason := "not_shared"
			if c.isClosed() {
				reason = "closed"
			} else if c.renderer.rt.Revision() != revision {
				reason = "revision_mismatch"
			}
			c.emit(ctx, DecisionEvent{
				Event:    EventCacheDecision,
				Outcome:  "bypass",
				Reason:   reason,
				Revision: revision,
				Method:   reqMethod(req),
			})
			// Never join another flight or publish the independent response.
			return c.renderIndependent(req, opts, decision)
		}
		c.coalesced.Add(1)
		c.emit(ctx, DecisionEvent{
			Event:      EventCacheDecision,
			Outcome:    "coalesced",
			Reason:     "inflight_shared",
			Revision:   revision,
			StatusCode: call.entry.statusCode,
			Method:     reqMethod(req),
		})
		return call.entry.cloneResponse(req), CacheCoalesced, nil
	case <-req.Context().Done():
		return nil, "", req.Context().Err()
	}
}

func (c *ResponseCache) waitMissCall(req *http.Request, call *inflightCall, revision int64, missReason string) (*http.Response, CacheStatus, error) {
	ctx := requestContext(req)
	select {
	case <-call.done:
		if call.err != nil {
			c.emit(ctx, DecisionEvent{
				Event:    EventCacheDecision,
				Outcome:  "miss",
				Reason:   "render_error",
				Revision: revision,
				Method:   reqMethod(req),
			})
			return nil, "", call.err
		}
		if call.rejection != "" {
			c.bypasses.Add(1)
			c.emit(ctx, DecisionEvent{Event: EventCacheDecision, Outcome: "bypass", Reason: call.rejection, Revision: revision, StatusCode: call.entry.statusCode, Method: reqMethod(req)})
			return call.entry.cloneResponse(req), CacheBypass, nil
		}
		c.emit(ctx, DecisionEvent{
			Event:      EventCacheDecision,
			Outcome:    "miss",
			Reason:     missReason,
			Revision:   revision,
			StatusCode: call.entry.statusCode,
			Method:     reqMethod(req),
		})
		return call.entry.cloneResponse(req), CacheMiss, nil
	case <-req.Context().Done():
		return nil, "", req.Context().Err()
	}
}

func cacheRequest(req *http.Request, ctx context.Context) *http.Request {
	u := *req.URL
	return (&http.Request{Method: req.Method, URL: &u}).WithContext(ctx)
}

func (c *ResponseCache) renderIndependent(req *http.Request, opts resolvedFetchOptions, decision requestDecision) (*http.Response, CacheStatus, error) {
	c.mu.Lock()
	if c.lifecycle() != cacheStateOpen {
		c.mu.Unlock()
		return nil, "", ErrClosed
	}
	c.bgWg.Add(1)
	c.mu.Unlock()
	defer c.bgWg.Done()
	ctx, cancel := context.WithCancel(c.bgCtx)
	defer cancel()
	stop := context.AfterFunc(req.Context(), cancel)
	defer stop()
	c.bypasses.Add(1)

	res, err := c.renderer.fetchResolved(cacheRequest(req, ctx), opts, decision)
	if res != nil {
		res.Request = req
	}
	return res, CacheBypass, err
}

func readAndCloseBody(res *http.Response) ([]byte, error) {
	if res.Body == nil || res.Body == http.NoBody {
		return nil, nil
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		return nil, err
	}
	return body, nil
}

func (c *ResponseCache) startLocked(key string, req *http.Request, opts resolvedFetchOptions, decision requestDecision, revision int64, scope string, token backendToken, work map[string]*inflightCall) *inflightCall {
	call := &inflightCall{
		done:     make(chan struct{}),
		method:   reqMethod(req),
		revision: revision,
		scope:    scope,
		token:    token,
	}
	work[key] = call
	c.active++
	c.bgWg.Add(1)
	decision.forStore = true
	decision.hostControl = nil
	go c.render(key, call, cacheRequest(req, c.bgCtx), opts, decision, work)
	return call
}

func (c *ResponseCache) render(key string, call *inflightCall, req *http.Request, opts resolvedFetchOptions, decision requestDecision, work map[string]*inflightCall) {
	ctx := requestContext(req)
	defer c.bgWg.Done()
	defer close(call.done)
	approved := false
	rejectReason := ""
	defer func() {
		if recover() != nil {
			call.err = errors.New("pbssr: panic during cached render")
		}
		c.finish(ctx, key, call, work, approved, rejectReason)
	}()
	res, err := c.renderer.fetchResolved(req, opts, decision)
	if err != nil {
		call.err = err
		return
	}
	body, err := readAndCloseBody(res)
	if err != nil {
		call.err = err
		return
	}
	// Snapshot before the optional predicate so it cannot alter the result.
	call.entry = newCacheEntry(key, res, body, c.cfg.Now(), c.cfg.TTL, c.cfg.StaleWhileRevalidate)
	approved, rejectReason = c.evaluateStore(res, len(body))
	call.rejection = rejectReason
}

func (c *ResponseCache) finish(ctx context.Context, key string, call *inflightCall, work map[string]*inflightCall, approved bool, rejectReason string) {
	c.mu.Lock()
	// A run may have loaded a different bundle, or a predicate may have
	// blocked across a publication. Never relabel that result.
	syncedRev, revInvalidated := c.syncRevisionLocked()
	var rejectEvent *DecisionEvent
	if work[key] != call {
		c.active--
		// Detached by invalidation or a concurrent restriction.
		if !c.isClosed() && call.err == nil && call.entry != nil {
			reason := "invalidated"
			if syncedRev != call.revision {
				reason = "revision_mismatch"
			}
			rejectEvent = &DecisionEvent{
				Event:      EventCacheDecision,
				Outcome:    "store_rejected",
				Reason:     reason,
				Revision:   syncedRev,
				StatusCode: call.entry.statusCode,
				Method:     call.method,
			}
		}
		c.mu.Unlock()
		if revInvalidated {
			c.emit(ctx, DecisionEvent{Event: EventCacheDecision, Outcome: "invalidated", Reason: "revision_changed", Revision: syncedRev})
		}
		if rejectEvent != nil {
			c.emit(ctx, *rejectEvent)
		}
		return
	}
	if c.isClosed() || call.err != nil {
		c.active--
		delete(work, key)
		c.mu.Unlock()
		if revInvalidated {
			c.emit(ctx, DecisionEvent{Event: EventCacheDecision, Outcome: "invalidated", Reason: "revision_changed", Revision: syncedRev})
		}
		return
	}

	if approved {
		c.mu.Unlock()
		putRes := c.backend.put(c.bgCtx, call.scope, key, call.token, call.entry)

		c.mu.Lock()
		c.active--
		stillAttached := work[key] == call
		if stillAttached {
			delete(work, key)
		}
		syncedRev2, revInv2 := c.syncRevisionLocked()
		if stillAttached && !c.isClosed() && syncedRev2 == call.revision && putRes.outcome == backendPutStored {
			call.shared = true
		} else if !c.isClosed() && call.entry != nil {
			switch putRes.outcome {
			case backendPutError:
				rejectEvent = &DecisionEvent{
					Event:      EventCacheDecision,
					Outcome:    "store_error",
					Reason:     putRes.reason,
					Revision:   syncedRev2,
					StatusCode: call.entry.statusCode,
					Method:     call.method,
				}
			case backendPutRejected:
				reason := putRes.reason
				if syncedRev2 != call.revision {
					reason = "revision_mismatch"
				}
				rejectEvent = &DecisionEvent{
					Event:      EventCacheDecision,
					Outcome:    "store_rejected",
					Reason:     reason,
					Revision:   syncedRev2,
					StatusCode: call.entry.statusCode,
					Method:     call.method,
				}
			default:
				if !stillAttached || syncedRev2 != call.revision {
					reason := "invalidated"
					if syncedRev2 != call.revision {
						reason = "revision_mismatch"
					}
					rejectEvent = &DecisionEvent{
						Event:      EventCacheDecision,
						Outcome:    "store_rejected",
						Reason:     reason,
						Revision:   syncedRev2,
						StatusCode: call.entry.statusCode,
						Method:     call.method,
					}
				}
			}
		}
		c.mu.Unlock()
		if revInvalidated {
			c.emit(ctx, DecisionEvent{Event: EventCacheDecision, Outcome: "invalidated", Reason: "revision_changed", Revision: syncedRev})
		}
		if revInv2 {
			c.emit(ctx, DecisionEvent{Event: EventCacheDecision, Outcome: "invalidated", Reason: "revision_changed", Revision: syncedRev2})
		}
		if rejectEvent != nil {
			c.emit(ctx, *rejectEvent)
		}
		return
	}

	// A refresh can overlap a new miss after expiry. Neither can publish
	// a late result after the other discovers a restriction.
	delete(work, key)
	delete(c.inflight, key)
	delete(c.revalidating, key)
	c.mu.Unlock()

	invErr := c.backend.reject(c.bgCtx, call.scope, key)

	c.mu.Lock()
	c.active--
	c.mu.Unlock()

	if revInvalidated {
		c.emit(ctx, DecisionEvent{Event: EventCacheDecision, Outcome: "invalidated", Reason: "revision_changed", Revision: syncedRev})
	}
	if invErr != nil {
		statusCode := 0
		if call.entry != nil {
			statusCode = call.entry.statusCode
		}
		c.emit(ctx, DecisionEvent{
			Event:      EventCacheDecision,
			Outcome:    "invalidation_error",
			Reason:     storeErrorReason(invErr),
			Revision:   syncedRev,
			StatusCode: statusCode,
			Method:     call.method,
		})
	}
	if call.entry != nil {
		c.emit(ctx, DecisionEvent{
			Event:      EventCacheDecision,
			Outcome:    "store_rejected",
			Reason:     rejectReason,
			Revision:   syncedRev,
			StatusCode: call.entry.statusCode,
			Method:     call.method,
		})
	}
}

// Detached work may finish for its initiator but cannot publish to waiters or storage.
func (c *ResponseCache) invalidateWorkLocked(matches func(string) bool) {
	for _, work := range []map[string]*inflightCall{c.inflight, c.revalidating} {
		for key := range work {
			if matches(key) {
				delete(work, key)
			}
		}
	}
}

// Invalidate removes a key and prevents its in-flight renders from caching results.
func (c *ResponseCache) Invalidate(ctx context.Context, key string) error {
	if c == nil {
		return nil
	}
	if c.cfgErr != nil {
		return c.cfgErr
	}
	if ctx == nil {
		ctx = context.Background()
	}
	c.mu.Lock()
	c.invalidateWorkLocked(func(candidate string) bool { return candidate == key })
	rev := c.revision
	c.mu.Unlock()

	scope, err := c.resolveScope(ctx)
	if err == nil {
		err = c.backend.invalidateKey(ctx, scope, key)
	}
	if err != nil {
		c.emit(ctx, DecisionEvent{
			Event:    EventCacheDecision,
			Outcome:  "invalidation_error",
			Reason:   "key",
			Revision: rev,
		})
		return err
	}
	c.emit(ctx, DecisionEvent{
		Event:    EventCacheDecision,
		Outcome:  "invalidated",
		Reason:   "key",
		Revision: rev,
	})
	return nil
}

// InvalidatePrefix removes all cached entries whose key starts with prefix.
func (c *ResponseCache) InvalidatePrefix(ctx context.Context, prefix string) error {
	if c == nil {
		return nil
	}
	if c.cfgErr != nil {
		return c.cfgErr
	}
	if ctx == nil {
		ctx = context.Background()
	}
	c.mu.Lock()
	c.invalidateWorkLocked(func(key string) bool { return strings.HasPrefix(key, prefix) })
	rev := c.revision
	c.mu.Unlock()

	scope, err := c.resolveScope(ctx)
	if err == nil {
		err = c.backend.invalidatePrefix(ctx, scope, prefix)
	}
	if err != nil {
		c.emit(ctx, DecisionEvent{
			Event:    EventCacheDecision,
			Outcome:  "invalidation_error",
			Reason:   "prefix",
			Revision: rev,
		})
		return err
	}
	c.emit(ctx, DecisionEvent{
		Event:    EventCacheDecision,
		Outcome:  "invalidated",
		Reason:   "prefix",
		Revision: rev,
	})
	return nil
}

// Purge removes all entries from the cache.
func (c *ResponseCache) Purge(ctx context.Context) error {
	if c == nil {
		return nil
	}
	if c.cfgErr != nil {
		return c.cfgErr
	}
	if ctx == nil {
		ctx = context.Background()
	}
	c.mu.Lock()
	c.purgeLocked()
	rev := c.revision
	c.mu.Unlock()

	if err := c.backend.purge(ctx); err != nil {
		c.emit(ctx, DecisionEvent{
			Event:    EventCacheDecision,
			Outcome:  "invalidation_error",
			Reason:   "purge",
			Revision: rev,
		})
		return err
	}
	c.emit(ctx, DecisionEvent{
		Event:    EventCacheDecision,
		Outcome:  "invalidated",
		Reason:   "purge",
		Revision: rev,
	})
	return nil
}

func (c *ResponseCache) purgeLocal(reason string) {
	ctx := context.Background()
	c.mu.Lock()
	c.purgeLocked()
	rev := c.revision
	c.mu.Unlock()
	c.backend.closeLocal()
	c.emit(ctx, DecisionEvent{
		Event:    EventCacheDecision,
		Outcome:  "invalidated",
		Reason:   reason,
		Revision: rev,
	})
}

// A publication number never repeats. Matching at admission and completion
// proves the render ran on that revision. Detached calls retain their capacity
// until finish, and identity checks protect replacement work under the same key.
func (c *ResponseCache) syncRevisionLocked() (int64, bool) {
	current := c.renderer.rt.Revision()
	if current != c.revision {
		invalidated := c.revision != 0
		c.purgeLocked()
		c.backend.onRevisionChange()
		c.revision = current
		return current, invalidated
	}
	return current, false
}

func (c *ResponseCache) purgeLocked() {
	clear(c.inflight)
	clear(c.revalidating)
}

// Stats returns a snapshot of the cache counters and occupancy.
func (c *ResponseCache) Stats() CacheStats {
	c.mu.Lock()
	if c.renderer != nil {
		_, _ = c.syncRevisionLocked()
	}
	c.mu.Unlock()
	entries, totalBytes, evictions := c.backend.stats()
	return CacheStats{
		Hits:      c.hits.Load(),
		StaleHits: c.staleHits.Load(),
		Misses:    c.misses.Load(),
		Coalesced: c.coalesced.Load(),
		Bypasses:  c.bypasses.Load(),
		Entries:   entries,
		Bytes:     totalBytes,
		Evictions: evictions,
	}
}

// beginClose transitions the cache to closing once, cancels background SWR and
// miss work, and completes purge/state transition after goroutines drain.
func (c *ResponseCache) beginClose() {
	if c == nil {
		return
	}
	c.closeOnce.Do(func() {
		c.mu.Lock()
		c.state.Store(int32(cacheStateClosing))
		c.bgCancel()
		c.mu.Unlock()
		go func() {
			c.bgWg.Wait()
			c.purgeLocal("close")
			c.state.Store(int32(cacheStateClosed))
			close(c.closeDone)
		}()
	})
}

// Close marks the cache closed, cancels and waits for any in-flight background
// renders or revalidations, and purges all cached entries. Close is idempotent
// and safe under concurrent/repeated calls.
func (c *ResponseCache) Close() error {
	if c == nil {
		return nil
	}
	c.beginClose()
	<-c.closeDone
	return c.cfgErr
}

// Shutdown cancels background work and waits for cache-owned goroutines to
// drain and purge, respecting ctx's deadline. On expiry it returns ctx.Err()
// while cancellation remains in effect; call Shutdown again to wait for
// completion. Shutdown is idempotent and safe under concurrent/repeated calls.
func (c *ResponseCache) Shutdown(ctx context.Context) error {
	if c == nil {
		return nil
	}
	c.beginClose()
	if ctx == nil {
		ctx = context.Background()
	}
	select {
	case <-c.closeDone:
		return c.cfgErr
	case <-ctx.Done():
		return ctx.Err()
	}
}
