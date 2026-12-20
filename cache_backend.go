package pbssr

import (
	"bytes"
	"container/list"
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// backendToken pairs a local invalidation generation snapshot with an optional
// external CacheStore token so both local and external backends enforce atomic
// conditional publication without holding ResponseCache.mu across Put.
type backendToken struct {
	localGlobal uint64
	localKey    uint64
	external    CacheToken
}

type backendLookupKind uint8

const (
	backendLookupMiss backendLookupKind = iota
	backendLookupHit
	backendLookupBypass
)

type backendLookupResult struct {
	kind      backendLookupKind
	entry     *cacheEntry
	freshness cacheEntryState
	token     backendToken
	reason    string // "not_found"/"expired" on miss; bypass reason on bypass
}

type backendPutOutcome uint8

const (
	backendPutStored backendPutOutcome = iota
	backendPutRejected
	backendPutError
)

type backendPutResult struct {
	outcome backendPutOutcome
	reason  string
}

// cacheStorageBackend is the unexported internal storage seam for ResponseCache.
// It lets ResponseCache run a single unified state machine for lookups,
// singleflight coalescing, SWR, and invalidation while keeping the default
// in-memory LRU free of external-store timeouts and defensive re-cloning.
type cacheStorageBackend interface {
	get(ctx context.Context, scope, key string, req *http.Request) (backendLookupResult, error)
	put(ctx context.Context, scope, key string, token backendToken, entry *cacheEntry) backendPutResult
	reject(ctx context.Context, scope, key string) error
	invalidateKey(ctx context.Context, scope, key string) error
	invalidatePrefix(ctx context.Context, scope, prefix string) error
	purge(ctx context.Context) error
	onRevisionChange()
	closeLocal()
	needsScope() bool
	stats() (entries int, totalBytes int64, evictions int64)
}

type localCacheBackend struct {
	maxEntries int
	maxBytes   int64
	maxKeyGens int
	now        func() time.Time
	evictions  atomic.Int64

	mu         sync.Mutex
	globalGen  uint64
	seq        uint64
	keyGens    map[string]uint64
	lru        *list.List
	entries    map[string]*list.Element
	totalBytes int64
}

func newLocalCacheBackend(maxEntries int, maxBytes int64, now func() time.Time) *localCacheBackend {
	maxKeyGens := max(maxEntries*2, 1024)
	return &localCacheBackend{
		maxEntries: maxEntries,
		maxBytes:   maxBytes,
		maxKeyGens: maxKeyGens,
		now:        now,
		globalGen:  1,
		keyGens:    make(map[string]uint64),
		lru:        list.New(),
		entries:    make(map[string]*list.Element),
	}
}

func (b *localCacheBackend) needsScope() bool { return false }

func (b *localCacheBackend) get(_ context.Context, _, key string, _ *http.Request) (backendLookupResult, error) {
	now := b.now()
	b.mu.Lock()
	tok := backendToken{
		localGlobal: b.globalGen,
		localKey:    b.keyGens[key],
	}
	elem, ok := b.entries[key]
	if !ok {
		b.mu.Unlock()
		return backendLookupResult{
			kind:   backendLookupMiss,
			token:  tok,
			reason: "not_found",
		}, nil
	}
	entry := elem.Value.(*cacheEntry)
	freshness := entry.stateAt(now)
	if freshness == cacheEntryExpired {
		b.removeLocked(elem)
		b.mu.Unlock()
		return backendLookupResult{
			kind:   backendLookupMiss,
			token:  tok,
			reason: "expired",
		}, nil
	}
	b.lru.MoveToFront(elem)
	b.mu.Unlock()
	return backendLookupResult{
		kind:      backendLookupHit,
		entry:     entry,
		freshness: freshness,
		token:     tok,
	}, nil
}

func (b *localCacheBackend) put(_ context.Context, _, key string, token backendToken, entry *cacheEntry) backendPutResult {
	b.mu.Lock()
	if b.globalGen != token.localGlobal || b.keyGens[key] != token.localKey {
		b.mu.Unlock()
		return backendPutResult{
			outcome: backendPutRejected,
			reason:  "invalidated",
		}
	}
	b.putLocked(key, entry)
	b.mu.Unlock()
	return backendPutResult{outcome: backendPutStored}
}

func (b *localCacheBackend) bumpKeyLocked(key string) {
	b.seq++
	if len(b.keyGens) >= b.maxKeyGens {
		b.globalGen++
		clear(b.keyGens)
		return
	}
	b.keyGens[key] = b.seq
}

func (b *localCacheBackend) reject(_ context.Context, _, key string) error {
	b.mu.Lock()
	if elem := b.entries[key]; elem != nil {
		b.removeLocked(elem)
	}
	b.bumpKeyLocked(key)
	b.mu.Unlock()
	return nil
}

func (b *localCacheBackend) invalidateKey(_ context.Context, _, key string) error {
	return b.reject(context.Background(), "", key)
}

func (b *localCacheBackend) invalidatePrefix(_ context.Context, _, prefix string) error {
	b.mu.Lock()
	for k, elem := range b.entries {
		if strings.HasPrefix(k, prefix) {
			b.removeLocked(elem)
		}
	}
	b.globalGen++
	clear(b.keyGens)
	b.mu.Unlock()
	return nil
}

func (b *localCacheBackend) purge(_ context.Context) error {
	b.clearAll()
	return nil
}

func (b *localCacheBackend) onRevisionChange() { b.clearAll() }
func (b *localCacheBackend) closeLocal()       { b.clearAll() }

func (b *localCacheBackend) clearAll() {
	b.mu.Lock()
	b.globalGen++
	clear(b.keyGens)
	b.lru.Init()
	clear(b.entries)
	b.totalBytes = 0
	b.mu.Unlock()
}

func (b *localCacheBackend) stats() (int, int64, int64) {
	b.mu.Lock()
	entries := b.lru.Len()
	totalBytes := b.totalBytes
	b.mu.Unlock()
	return entries, totalBytes, b.evictions.Load()
}

func (b *localCacheBackend) removeLocked(elem *list.Element) {
	entry := elem.Value.(*cacheEntry)
	b.lru.Remove(elem)
	delete(b.entries, entry.key)
	b.totalBytes -= int64(len(entry.body))
}

func (b *localCacheBackend) putLocked(key string, entry *cacheEntry) {
	if elem, ok := b.entries[key]; ok {
		old := elem.Value.(*cacheEntry)
		b.totalBytes -= int64(len(old.body))
		elem.Value = entry
		b.totalBytes += int64(len(entry.body))
		b.lru.MoveToFront(elem)
	} else {
		elem := b.lru.PushFront(entry)
		b.entries[key] = elem
		b.totalBytes += int64(len(entry.body))
	}

	for b.lru.Len() > b.maxEntries || b.totalBytes > b.maxBytes {
		back := b.lru.Back()
		if back == nil {
			break
		}
		b.removeLocked(back)
		b.evictions.Add(1)
	}
}

type externalCacheBackend struct {
	store     CacheStore
	namespace string
	timeout   time.Duration
	maxBytes  int64
	now       func() time.Time
	evaluate  func(res *http.Response, size int) (bool, string)
}

func (b *externalCacheBackend) needsScope() bool { return true }

func (b *externalCacheBackend) get(ctx context.Context, scope, key string, req *http.Request) (backendLookupResult, error) {
	storeCtx, cancel := context.WithTimeout(ctx, b.timeout)
	res, err := b.store.Get(storeCtx, b.namespace, scope, key)
	cancel()
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return backendLookupResult{}, ctxErr
		}
		return backendLookupResult{
			kind:   backendLookupBypass,
			reason: storeErrorReason(err),
		}, nil
	}
	tok := backendToken{external: res.Token}
	if res.Outcome != CacheLookupHit {
		return backendLookupResult{
			kind:   backendLookupMiss,
			token:  tok,
			reason: "not_found",
		}, nil
	}
	entry, invalidReason := b.validateRecord(key, res.Record, req)
	if invalidReason != "" {
		return backendLookupResult{
			kind:   backendLookupBypass,
			token:  tok,
			reason: invalidReason,
		}, nil
	}
	// Classify freshness after store I/O completes so network latency cannot
	// extend an entry past its FreshUntil or StaleUntil deadline.
	freshness := entry.stateAt(b.now())
	if freshness == cacheEntryExpired {
		return backendLookupResult{
			kind:   backendLookupMiss,
			token:  tok,
			reason: "expired",
		}, nil
	}
	return backendLookupResult{
		kind:      backendLookupHit,
		entry:     entry,
		freshness: freshness,
		token:     tok,
	}, nil
}

// validateRecord separates structurally invalid stored records from records
// rejected by request/response sharing policy. Both fail closed with an
// independent render; adapters own corrupt-storage recovery, and core never
// rewrites a policy-rejected entry.
func (b *externalCacheBackend) validateRecord(key string, rec CacheRecord, req *http.Request) (*cacheEntry, string) {
	if rec.FreshUntil.IsZero() || rec.StaleUntil.Before(rec.FreshUntil) {
		return nil, "store_invalid_record"
	}
	if int64(len(rec.Body)) > b.maxBytes/4 || int64(len(rec.Body)) > b.maxBytes {
		return nil, "store_invalid_record"
	}
	var hdr http.Header
	if rec.Header != nil {
		hdr = rec.Header.Clone()
	}
	entry := &cacheEntry{
		key:           key,
		statusCode:    rec.StatusCode,
		status:        rec.Status,
		header:        hdr,
		body:          bytes.Clone(rec.Body),
		contentLength: rec.ContentLength,
		freshUntil:    rec.FreshUntil,
		staleUntil:    rec.StaleUntil,
	}
	approved, _ := b.evaluate(entry.cloneResponse(req), len(entry.body))
	if !approved {
		return nil, "store_policy_rejected"
	}
	return entry, ""
}

func (b *externalCacheBackend) put(ctx context.Context, scope, key string, token backendToken, entry *cacheEntry) backendPutResult {
	rec := entry.toRecord()
	putCtx, cancel := context.WithTimeout(ctx, b.timeout)
	outcome, err := b.store.Put(putCtx, b.namespace, scope, key, token.external, rec)
	cancel()
	if err != nil {
		return backendPutResult{
			outcome: backendPutError,
			reason:  storeErrorReason(err),
		}
	}
	if outcome == CachePutStaleToken {
		return backendPutResult{
			outcome: backendPutRejected,
			reason:  "stale_token",
		}
	}
	return backendPutResult{outcome: backendPutStored}
}

func (b *externalCacheBackend) reject(ctx context.Context, scope, key string) error {
	invCtx, cancel := context.WithTimeout(ctx, b.timeout)
	err := b.store.Invalidate(invCtx, b.namespace, scope, key)
	cancel()
	return err
}

func (b *externalCacheBackend) invalidateKey(ctx context.Context, scope, key string) error {
	storeCtx, cancel := context.WithTimeout(ctx, b.timeout)
	err := b.store.Invalidate(storeCtx, b.namespace, scope, key)
	cancel()
	return err
}

func (b *externalCacheBackend) invalidatePrefix(ctx context.Context, scope, prefix string) error {
	storeCtx, cancel := context.WithTimeout(ctx, b.timeout)
	err := b.store.InvalidatePrefix(storeCtx, b.namespace, scope, prefix)
	cancel()
	return err
}

func (b *externalCacheBackend) purge(ctx context.Context) error {
	storeCtx, cancel := context.WithTimeout(ctx, b.timeout)
	err := b.store.Purge(storeCtx, b.namespace)
	cancel()
	return err
}

func (b *externalCacheBackend) onRevisionChange() {}
func (b *externalCacheBackend) closeLocal()       {}

func (b *externalCacheBackend) stats() (int, int64, int64) { return 0, 0, 0 }

func storeErrorReason(err error) string {
	if errors.Is(err, context.DeadlineExceeded) {
		return "store_timeout"
	}
	return "store_error"
}
