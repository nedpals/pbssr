package pbssr

import (
	"context"
	"net/http"
	"time"
)

// CacheToken is an opaque store-issued invalidation token captured on Get and
// verified atomically on Put to prevent stale renders from resurrecting
// invalidated or superseded entries.
type CacheToken string

// CacheRecord is an immutable public response snapshot stored in a CacheStore.
type CacheRecord struct {
	StatusCode    int
	Status        string
	Header        http.Header
	Body          []byte
	ContentLength int64
	FreshUntil    time.Time
	StaleUntil    time.Time
}

// CacheLookupOutcome identifies whether a CacheStore lookup found a record.
type CacheLookupOutcome uint8

const (
	CacheLookupMiss CacheLookupOutcome = iota
	CacheLookupHit
)

// CacheLookupResult is the result of a CacheStore.Get call.
type CacheLookupResult struct {
	Outcome CacheLookupOutcome
	Record  CacheRecord
	Token   CacheToken
}

// CachePutOutcome identifies whether a conditional CacheStore.Put succeeded.
type CachePutOutcome uint8

const (
	CachePutStored CachePutOutcome = iota
	CachePutStaleToken
)

// CacheStore is a minimal, concurrency-safe, token-aware external storage
// backend for ResponseCache. Mandatory request privacy and response
// shareability policies always remain in ResponseCache.
type CacheStore interface {
	Get(ctx context.Context, namespace, scope, key string) (CacheLookupResult, error)
	Put(ctx context.Context, namespace, scope, key string, token CacheToken, record CacheRecord) (CachePutOutcome, error)
	Invalidate(ctx context.Context, namespace, scope, key string) error
	InvalidatePrefix(ctx context.Context, namespace, scope, prefix string) error
	Purge(ctx context.Context, namespace string) error
}
