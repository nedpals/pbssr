package pbssr

import (
	"bytes"
	"container/list"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	defaultCacheTTL        = 30 * time.Second
	defaultCacheMaxEntries = 1000
	defaultCacheMaxBytes   = int64(64 << 20) // 64 MiB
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
}

// CacheStats reports hit/miss counters and current occupancy for a ResponseCache.
type CacheStats struct {
	Hits      int64
	StaleHits int64
	Misses    int64
	Coalesced int64
	Bypasses  int64
	Entries   int
	Bytes     int64
	Evictions int64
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
	return requestCacheKey(req, resolved, EvaluateRequestPrivacy(req, opts))
}

func requestCacheKey(req *http.Request, opts resolvedFetchOptions, decision RequestPrivacyDecision) (string, bool) {
	if !decision.SharedCacheEligible || req.URL.Opaque != "" {
		return "", false
	}
	if len(opts.RequestHeaders) > 0 || len(opts.SubrequestHeaders) > 0 {
		return "", false
	}
	authority := opts.Origin
	// Preserve the default-origin invalidation prefix.
	if authority == "http://127.0.0.1" {
		authority = ""
	}
	// Keep URL prefixes usable for invalidation across all variants.
	uri := req.URL.RequestURI()
	if strings.ContainsRune(uri, '\x00') {
		return "", false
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
				return "", false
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
	return key, true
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

func (c *ResponseCache) shareable(res *http.Response) bool {
	return DefaultCacheableResponse(res) && (c.cfg.StatusCodes == nil || slices.Contains(c.cfg.StatusCodes, res.StatusCode))
}

func (c *ResponseCache) storable(res *http.Response, size int) bool {
	return int64(size) <= c.cfg.MaxBytes/4 && (c.cfg.CacheableResponse == nil || c.cfg.CacheableResponse(res))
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

type inflightCall struct {
	done   chan struct{}
	entry  *cacheEntry
	err    error
	shared bool // published only on completion, after all policy checks
}

// ResponseCache wraps a Renderer with bounded LRU/TTL caching, singleflight
// request coalescing, and optional Stale-While-Revalidate background refreshes.
type ResponseCache struct {
	renderer *Renderer
	cfg      CacheConfig

	closed    atomic.Bool
	hits      atomic.Int64
	staleHits atomic.Int64
	misses    atomic.Int64
	coalesced atomic.Int64
	bypasses  atomic.Int64
	evictions atomic.Int64

	bgCtx    context.Context
	bgCancel context.CancelFunc
	bgWg     sync.WaitGroup

	mu           sync.Mutex
	revision     int64 // namespace for entries, inflight and revalidating
	active       int
	lru          *list.List
	entries      map[string]*list.Element
	totalBytes   int64
	inflight     map[string]*inflightCall
	revalidating map[string]*inflightCall
}

// NewResponseCache creates a new ResponseCache wrapping renderer with cfg.
func NewResponseCache(renderer *Renderer, cfg CacheConfig) *ResponseCache {
	if cfg.TTL <= 0 {
		cfg.TTL = defaultCacheTTL
	}
	if cfg.StaleWhileRevalidate < 0 {
		cfg.StaleWhileRevalidate = 0
	}
	if cfg.MaxInFlight <= 0 {
		cfg.MaxInFlight = 64
	}
	if cfg.MaxEntries <= 0 {
		cfg.MaxEntries = defaultCacheMaxEntries
	}
	if cfg.MaxBytes <= 0 {
		cfg.MaxBytes = defaultCacheMaxBytes
	}
	cfg.StatusCodes = slices.Clone(cfg.StatusCodes)
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	bgCtx, bgCancel := context.WithCancel(context.Background())
	return &ResponseCache{
		renderer:     renderer,
		cfg:          cfg,
		bgCtx:        bgCtx,
		bgCancel:     bgCancel,
		lru:          list.New(),
		entries:      make(map[string]*list.Element),
		inflight:     make(map[string]*inflightCall),
		revalidating: make(map[string]*inflightCall),
	}
}

// Key returns the complete key for Invalidate, including the custom variant.
// Use prepared options for Site pages.
func (c *ResponseCache) Key(req *http.Request, opts FetchOptions) (string, bool) {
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
	return c.key(req, resolved, EvaluateRequestPrivacy(req, opts))
}

func (c *ResponseCache) key(req *http.Request, opts resolvedFetchOptions, decision RequestPrivacyDecision) (string, bool) {
	key, ok := requestCacheKey(req, opts, decision)
	if !ok || c.cfg.KeyFunc == nil {
		return key, ok
	}
	variant, ok := c.cfg.KeyFunc(req.Clone(req.Context()), opts.FetchOptions)
	if !ok || variant == "" {
		return "", false
	}
	sum := sha256.Sum256([]byte(variant))
	return key + "\x00custom=" + hex.EncodeToString(sum[:]), true
}

// Fetch serves req from cache when eligible, falling back to the underlying Renderer.
func (c *ResponseCache) Fetch(req *http.Request, opts FetchOptions) (*http.Response, error) {
	res, _, err := c.FetchWithStatus(req, opts)
	return res, err
}

// FetchWithStatus behaves like Fetch and also returns the CacheStatus for the request.
func (c *ResponseCache) FetchWithStatus(req *http.Request, opts FetchOptions) (*http.Response, CacheStatus, error) {
	return c.fetchWithStatus(req, opts, EvaluateRequestPrivacy(req, opts))
}

func (c *ResponseCache) fetchWithStatus(req *http.Request, options FetchOptions, decision RequestPrivacyDecision) (*http.Response, CacheStatus, error) {
	if c.closed.Load() {
		return nil, "", ErrClosed
	}
	if c.renderer == nil {
		return nil, "", errors.New("pbssr: response cache has nil renderer")
	}
	opts, err := c.renderer.resolveFetchOptions(req, options)
	if err != nil {
		return nil, "", err
	}
	return c.fetchResolvedWithStatus(req, opts, decision)
}

func (c *ResponseCache) fetchResolvedWithStatus(req *http.Request, opts resolvedFetchOptions, decision RequestPrivacyDecision) (*http.Response, CacheStatus, error) {
	if c.closed.Load() {
		return nil, "", ErrClosed
	}
	key, cacheable := c.key(req, opts, decision)
	if !cacheable {
		c.bypasses.Add(1)
		res, err := c.renderer.fetchResolved(req, opts, decision)
		return res, CacheBypass, err
	}

	// Background work can outlive the caller. Keep only immutable inputs
	// used by the buffered GET/HEAD renderer, never host headers or context values.
	opts.HostResponseHeaders = nil
	opts.RequestHeaders = nil
	opts.SubrequestHeaders = nil
	if opts.Context != nil {
		raw, err := json.Marshal(opts.Context)
		if err != nil {
			return nil, "", err
		}
		opts.Context = json.RawMessage(raw)
	}
	// Source checks and validation may run host code. Never hold mu here.
	revision, err := c.renderer.rt.CheckedRevision(req.Context())
	if err != nil {
		return nil, "", err
	}
	now := c.cfg.Now()
	c.mu.Lock()
	if c.closed.Load() {
		c.mu.Unlock()
		return nil, "", ErrClosed
	}
	if c.syncRevisionLocked() != revision {
		c.mu.Unlock()
		return c.renderIndependent(req, opts, decision)
	}

	if elem, ok := c.entries[key]; ok {
		entry := elem.Value.(*cacheEntry)
		if now.Before(entry.freshUntil) {
			c.lru.MoveToFront(elem)
			c.hits.Add(1)
			cloned := entry.cloneResponse(req)
			c.mu.Unlock()
			return cloned, CacheHit, nil
		}
		if c.cfg.StaleWhileRevalidate > 0 && now.Before(entry.staleUntil) {
			c.lru.MoveToFront(elem)
			c.staleHits.Add(1)
			cloned := entry.cloneResponse(req)
			if c.revalidating[key] == nil && c.inflight[key] == nil && c.active < c.cfg.MaxInFlight {
				c.startLocked(key, req, opts, decision, c.revalidating)
			}
			c.mu.Unlock()
			return cloned, CacheStale, nil
		}
		c.removeLocked(elem)
	}

	if call, ok := c.inflight[key]; ok {
		c.mu.Unlock()
		select {
		case <-call.done:
			if err := req.Context().Err(); err != nil {
				return nil, "", err
			}
			if !call.shared || c.closed.Load() || c.renderer.rt.Revision() != revision {
				// Never join another flight or publish the independent response.
				return c.renderIndependent(req, opts, decision)
			}
			c.coalesced.Add(1)
			return call.entry.cloneResponse(req), CacheCoalesced, nil
		case <-req.Context().Done():
			return nil, "", req.Context().Err()
		}
	}

	if err := req.Context().Err(); err != nil {
		c.mu.Unlock()
		return nil, "", err
	}

	if c.active >= c.cfg.MaxInFlight {
		c.mu.Unlock()
		return c.renderIndependent(req, opts, decision)
	}
	c.misses.Add(1)
	call := c.startLocked(key, req, opts, decision, c.inflight)
	c.mu.Unlock()
	select {
	case <-call.done:
		if call.err != nil {
			return nil, "", call.err
		}
		return call.entry.cloneResponse(req), CacheMiss, nil
	case <-req.Context().Done():
		return nil, "", req.Context().Err()
	}
}

func cacheRequest(req *http.Request, ctx context.Context) *http.Request {
	u := *req.URL
	return (&http.Request{Method: req.Method, URL: &u}).WithContext(ctx)
}

func (c *ResponseCache) renderIndependent(req *http.Request, opts resolvedFetchOptions, decision RequestPrivacyDecision) (*http.Response, CacheStatus, error) {
	c.mu.Lock()
	if c.closed.Load() {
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
	decision.FreshVM = true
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

func (c *ResponseCache) startLocked(key string, req *http.Request, opts resolvedFetchOptions, decision RequestPrivacyDecision, work map[string]*inflightCall) *inflightCall {
	call := &inflightCall{done: make(chan struct{})}
	work[key] = call
	c.active++
	c.bgWg.Add(1)
	go c.render(key, call, cacheRequest(req, c.bgCtx), opts, decision, work)
	return call
}

func (c *ResponseCache) render(key string, call *inflightCall, req *http.Request, opts resolvedFetchOptions, decision RequestPrivacyDecision, work map[string]*inflightCall) {
	defer c.bgWg.Done()
	defer close(call.done)
	approved := false
	defer func() {
		if recover() != nil {
			call.err = errors.New("pbssr: panic during cached render")
		}
		c.finish(key, call, work, approved)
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
	approved = c.shareable(res) && c.storable(res, len(body))
}

func (c *ResponseCache) finish(key string, call *inflightCall, work map[string]*inflightCall, approved bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.active--
	// A run may have loaded a different bundle, or a predicate may have
	// blocked across a publication. Never relabel that result.
	c.syncRevisionLocked()
	if work[key] != call {
		return // Detached by invalidation or a concurrent restriction.
	}
	delete(work, key)
	if c.closed.Load() || call.err != nil {
		return
	}
	if approved {
		c.putLocked(key, call.entry)
		call.shared = true
		return
	}
	// A refresh can overlap a new miss after expiry. Neither can publish
	// a late result after the other discovers a restriction.
	if elem := c.entries[key]; elem != nil {
		c.removeLocked(elem)
	}
	delete(c.inflight, key)
	delete(c.revalidating, key)
}

func (c *ResponseCache) removeLocked(elem *list.Element) {
	entry := elem.Value.(*cacheEntry)
	c.lru.Remove(elem)
	delete(c.entries, entry.key)
	c.totalBytes -= int64(len(entry.body))
}

func (c *ResponseCache) putLocked(key string, entry *cacheEntry) {
	if elem, ok := c.entries[key]; ok {
		old := elem.Value.(*cacheEntry)
		c.totalBytes -= int64(len(old.body))
		elem.Value = entry
		c.totalBytes += int64(len(entry.body))
		c.lru.MoveToFront(elem)
	} else {
		elem := c.lru.PushFront(entry)
		c.entries[key] = elem
		c.totalBytes += int64(len(entry.body))
	}

	for c.lru.Len() > c.cfg.MaxEntries || c.totalBytes > c.cfg.MaxBytes {
		back := c.lru.Back()
		if back == nil {
			break
		}
		c.removeLocked(back)
		c.evictions.Add(1)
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
func (c *ResponseCache) Invalidate(key string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.invalidateWorkLocked(func(candidate string) bool { return candidate == key })
	if elem, ok := c.entries[key]; ok {
		c.removeLocked(elem)
	}
}

// InvalidatePrefix removes all cached entries whose key starts with prefix.
func (c *ResponseCache) InvalidatePrefix(prefix string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.invalidateWorkLocked(func(key string) bool { return strings.HasPrefix(key, prefix) })
	for k, elem := range c.entries {
		if strings.HasPrefix(k, prefix) {
			c.removeLocked(elem)
		}
	}
}

// Purge removes all entries from the cache.
func (c *ResponseCache) Purge() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.purgeLocked()
}

// A publication number never repeats. Matching at admission and completion
// proves the render ran on that revision. Detached calls retain their capacity
// until finish, and identity checks protect replacement work under the same key.
func (c *ResponseCache) syncRevisionLocked() int64 {
	current := c.renderer.rt.Revision()
	if current != c.revision {
		c.purgeLocked()
		c.revision = current
	}
	return current
}

func (c *ResponseCache) purgeLocked() {
	clear(c.inflight)
	clear(c.revalidating)
	c.lru.Init()
	clear(c.entries)
	c.totalBytes = 0
}

// Stats returns a snapshot of the cache counters and occupancy.
func (c *ResponseCache) Stats() CacheStats {
	c.mu.Lock()
	if c.renderer != nil {
		c.syncRevisionLocked()
	}
	entries := c.lru.Len()
	totalBytes := c.totalBytes
	c.mu.Unlock()
	return CacheStats{
		Hits:      c.hits.Load(),
		StaleHits: c.staleHits.Load(),
		Misses:    c.misses.Load(),
		Coalesced: c.coalesced.Load(),
		Bypasses:  c.bypasses.Load(),
		Entries:   entries,
		Bytes:     totalBytes,
		Evictions: c.evictions.Load(),
	}
}

// Close marks the cache closed, cancels and waits for any in-flight background
// renders or revalidations, and purges all cached entries. Close is idempotent.
func (c *ResponseCache) Close() error {
	c.mu.Lock()
	if c.closed.Swap(true) {
		c.mu.Unlock()
		return nil
	}
	c.bgCancel()
	c.mu.Unlock()

	c.bgWg.Wait()
	c.Purge()
	return nil
}
