package pbssr

import (
	"bytes"
	"container/list"
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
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
	// MaxEntries is the maximum number of cached entries. Defaults to 1000 if <= 0.
	MaxEntries int
	// MaxBytes is the maximum total cached response body bytes. Defaults to 64 MiB if <= 0.
	// Single responses larger than MaxBytes/4 are served without caching.
	MaxBytes int64
	// KeyFunc computes the cache key and eligibility for a request.
	// Defaults to DefaultCacheKey.
	KeyFunc func(req *http.Request, opts FetchOptions) (key string, cacheable bool)
	// CacheableResponse determines whether a rendered response may be cached.
	// Defaults to DefaultCacheableResponse.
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

// DefaultCacheKey keys eligible public GET and HEAD requests by method, origin,
// URL, and partition. It excludes explicit per-request headers because the key
// does not vary on them.
func DefaultCacheKey(req *http.Request, opts FetchOptions) (string, bool) {
	if !EvaluateRequestPrivacy(req, opts).SharedCacheEligible {
		return "", false
	}
	if len(opts.RequestHeaders) > 0 || len(opts.SubrequestHeaders) > 0 {
		return "", false
	}
	key := req.Method + "|" + opts.Origin + "|" + req.URL.RequestURI()
	if opts.CachePartition != "" {
		key = "partition=" + url.QueryEscape(opts.CachePartition) + "|" + key
	}
	return key, true
}

// DefaultCacheableResponse caches 200, 301, 308, and 404 responses that do not
// set cookies, require revalidation, specify no-store/private, or carry Vary
// headers outside the safe set (Accept-Encoding, Cookie, Authorization).
// DefaultCacheKey already bypasses requests with Cookie or Authorization and
// does not vary on other request headers, so any other Vary token is rejected
// to prevent cross-variant cache poisoning.
func DefaultCacheableResponse(res *http.Response) bool {
	if res == nil {
		return false
	}
	switch res.StatusCode {
	case http.StatusOK, http.StatusMovedPermanently, http.StatusPermanentRedirect, http.StatusNotFound:
	default:
		return false
	}
	if len(res.Header.Values("Set-Cookie")) > 0 {
		return false
	}
	if hasCacheDirective(res.Header, "no-cache", "no-store", "private") {
		return false
	}
	for _, value := range res.Header.Values("Vary") {
		for _, rawField := range strings.Split(value, ",") {
			field := strings.TrimSpace(rawField)
			if field == "" {
				continue
			}
			if !strings.EqualFold(field, "Accept-Encoding") &&
				!strings.EqualFold(field, "Cookie") &&
				!strings.EqualFold(field, "Authorization") {
				return false
			}
		}
	}
	return true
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
		for _, part := range strings.Split(value, ",") {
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
	done        chan struct{}
	entry       *cacheEntry
	err         error
	invalidated bool // guarded by ResponseCache.mu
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
	if cfg.MaxEntries <= 0 {
		cfg.MaxEntries = defaultCacheMaxEntries
	}
	if cfg.MaxBytes <= 0 {
		cfg.MaxBytes = defaultCacheMaxBytes
	}
	if cfg.KeyFunc == nil {
		cfg.KeyFunc = DefaultCacheKey
	}
	if cfg.CacheableResponse == nil {
		cfg.CacheableResponse = DefaultCacheableResponse
	}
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

// Fetch serves req from cache when eligible, falling back to the underlying Renderer.
func (c *ResponseCache) Fetch(req *http.Request, opts FetchOptions) (*http.Response, error) {
	res, _, err := c.FetchWithStatus(req, opts)
	return res, err
}

// FetchWithStatus behaves like Fetch and also returns the CacheStatus for the request.
func (c *ResponseCache) FetchWithStatus(req *http.Request, opts FetchOptions) (*http.Response, CacheStatus, error) {
	return c.fetchWithStatus(req, opts, EvaluateRequestPrivacy(req, opts))
}

func (c *ResponseCache) fetchWithStatus(req *http.Request, opts FetchOptions, decision RequestPrivacyDecision) (*http.Response, CacheStatus, error) {
	if c.closed.Load() {
		return nil, "", ErrClosed
	}
	if c.renderer == nil {
		return nil, "", errors.New("pbssr: response cache has nil renderer")
	}
	if !decision.SharedCacheEligible {
		c.bypasses.Add(1)
		res, err := c.renderer.fetch(req, opts, decision)
		return res, CacheBypass, err
	}

	key, cacheable := c.cfg.KeyFunc(req, opts)
	if !cacheable || key == "" {
		c.bypasses.Add(1)
		res, err := c.renderer.fetch(req, opts, decision)
		return res, CacheBypass, err
	}

	// Host writer headers are only needed for synchronous policy and key selection.
	opts.HostResponseHeaders = nil
	c.mu.Lock()
	if c.closed.Load() {
		c.mu.Unlock()
		return nil, "", ErrClosed
	}

	if elem, ok := c.entries[key]; ok {
		entry := elem.Value.(*cacheEntry)
		now := c.cfg.Now()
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
			if _, busy := c.revalidating[key]; !busy {
				if _, inflight := c.inflight[key]; !inflight {
					refresh := &inflightCall{}
					c.revalidating[key] = refresh
					c.bgWg.Add(1)
					bgReq := req.Clone(c.bgCtx)
					go c.revalidate(key, refresh, bgReq, opts, decision)
				}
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
			if call.err != nil {
				return nil, "", call.err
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

	call := &inflightCall{done: make(chan struct{})}
	c.inflight[key] = call
	c.misses.Add(1)
	c.bgWg.Add(1)
	bgReq := req.Clone(c.bgCtx)
	c.mu.Unlock()

	go func() {
		defer c.bgWg.Done()
		c.executeAndFinish(key, call, bgReq, opts, decision)
	}()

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

func (c *ResponseCache) executeAndFinish(key string, call *inflightCall, bgReq *http.Request, opts FetchOptions, decision RequestPrivacyDecision) {
	completed := false
	defer func() {
		if !completed {
			if rec := recover(); rec != nil {
				call.err = errors.New("pbssr: panic during cached render")
			}
			c.mu.Lock()
			if c.inflight[key] == call {
				delete(c.inflight, key)
			}
			c.mu.Unlock()
			close(call.done)
		}
	}()

	res, err := c.renderer.fetch(bgReq, opts, decision)
	if err != nil {
		call.err = err
		return
	}

	body, err := readAndCloseBody(res)
	if err != nil {
		call.err = err
		return
	}

	entry := newCacheEntry(key, res, body, c.cfg.Now(), c.cfg.TTL, c.cfg.StaleWhileRevalidate)
	call.entry = entry

	shouldCache := c.cfg.CacheableResponse(res) && int64(len(body)) <= c.cfg.MaxBytes/4

	c.mu.Lock()
	if shouldCache && !call.invalidated && !c.closed.Load() {
		c.putLocked(key, entry)
	}
	if c.inflight[key] == call {
		delete(c.inflight, key)
	}
	c.mu.Unlock()
	completed = true
	close(call.done)
}

func (c *ResponseCache) revalidate(key string, call *inflightCall, bgReq *http.Request, opts FetchOptions, decision RequestPrivacyDecision) {
	defer c.bgWg.Done()
	defer func() {
		c.mu.Lock()
		if c.revalidating[key] == call {
			delete(c.revalidating, key)
		}
		c.mu.Unlock()
	}()

	res, err := c.renderer.fetch(bgReq, opts, decision)
	if err != nil {
		return
	}
	body, err := readAndCloseBody(res)
	if err != nil {
		return
	}
	shouldCache := c.cfg.CacheableResponse(res) && int64(len(body)) <= c.cfg.MaxBytes/4

	entry := newCacheEntry(key, res, body, c.cfg.Now(), c.cfg.TTL, c.cfg.StaleWhileRevalidate)
	c.mu.Lock()
	if !call.invalidated && !c.closed.Load() {
		if shouldCache {
			c.putLocked(key, entry)
		} else if elem := c.entries[key]; elem != nil {
			c.removeLocked(elem)
		}
	}
	c.mu.Unlock()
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

// invalidateWorkLocked detaches old work so new callers cannot join it. Existing
// callers may receive its result, but it can no longer populate the cache.
func (c *ResponseCache) invalidateWorkLocked(matches func(string) bool) {
	for _, work := range []map[string]*inflightCall{c.inflight, c.revalidating} {
		for key, call := range work {
			if matches(key) {
				call.invalidated = true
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
	c.invalidateWorkLocked(func(string) bool { return true })
	c.lru.Init()
	clear(c.entries)
	c.totalBytes = 0
}

// Stats returns a snapshot of the cache counters and occupancy.
func (c *ResponseCache) Stats() CacheStats {
	c.mu.Lock()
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
