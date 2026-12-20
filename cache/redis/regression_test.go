package redis_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nedpals/playground/pbssr"
	pbredis "github.com/nedpals/playground/pbssr/cache/redis"
	goredis "github.com/redis/go-redis/v9"
)

func redisKeyHash(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])
}

func metadataKey(namespace, kind, keyHash string) string {
	if kind == "kgen" {
		return fmt.Sprintf("pbssr:cache:{%s}:kgen:%s", namespace, keyHash)
	}
	return fmt.Sprintf("pbssr:cache:{%s}:%s", namespace, kind)
}

func entryKeys(t *testing.T, client goredis.UniversalClient, namespace, keyHash string) []string {
	t.Helper()
	keys, err := client.Keys(t.Context(), fmt.Sprintf("pbssr:cache:{%s}:entry:*:%s", namespace, keyHash)).Result()
	if err != nil {
		t.Fatal(err)
	}
	return keys
}

func singleEntryKey(t *testing.T, client goredis.UniversalClient, namespace, keyHash string) string {
	t.Helper()
	keys := entryKeys(t, client, namespace, keyHash)
	if len(keys) != 1 {
		t.Fatalf("expected 1 entry key for namespace %q keyHash %s, got %v", namespace, keyHash, keys)
	}
	return keys[0]
}

func entryScope(t *testing.T, entryKey string) string {
	t.Helper()
	parts := strings.Split(entryKey, ":")
	if len(parts) != 6 || parts[3] != "entry" {
		t.Fatalf("unexpected entry key format %q", entryKey)
	}
	return parts[4]
}

func testCacheRecord(now time.Time, body string, ttl time.Duration) pbssr.CacheRecord {
	return pbssr.CacheRecord{
		StatusCode:    http.StatusOK,
		Status:        "200 OK",
		Header:        http.Header{"Content-Type": {"text/plain; charset=utf-8"}},
		Body:          []byte(body),
		ContentLength: int64(len(body)),
		FreshUntil:    now.Add(ttl),
		StaleUntil:    now.Add(ttl),
	}
}

func TestRedisCrossScopeInvalidationAndMetadataDeletion(t *testing.T) {
	rh := startRedis(t)
	store := newRedisStore(t, rh.client, nil)

	var version atomic.Int32
	version.Store(1)
	api := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprintf(w, "v%d", version.Load())
	})
	bundle := `globalThis.__PB_SSR__ = {
		async fetch() {
			const res = await fetch("/api/item");
			return new Response(await res.text());
		}
	};`

	rA := newTestRenderer(t, bundle, api)
	rB := newTestRenderer(t, bundle, api)
	cA := pbssr.NewResponseCache(rA, pbssr.CacheConfig{
		Store: store, Namespace: "cross-scope", TTL: time.Minute, ArtifactIdentity: "scope-a",
	})
	defer cA.Close()
	cB := pbssr.NewResponseCache(rB, pbssr.CacheConfig{
		Store: store, Namespace: "cross-scope", TTL: time.Minute, ArtifactIdentity: "scope-b",
	})
	defer cB.Close()

	req := httptest.NewRequest(http.MethodGet, "https://example.com/item", nil)
	opts := pbssr.FetchOptions{Origin: "https://example.com"}
	key, ok := cA.Key(req, opts)
	if !ok {
		t.Fatal("missing cache key")
	}
	keyHash := redisKeyHash(key)

	res1, st1, err := cA.FetchWithStatus(req, opts)
	if err != nil || st1 != pbssr.CacheMiss || readBody(t, res1) != "v1" {
		t.Fatalf("seed fetch: st=%q err=%v", st1, err)
	}

	// Invalidate from another deployment scope: kgen rotates but scope-a's entry
	// remains in Redis and must never become valid again if metadata disappears.
	if err := cB.Invalidate(t.Context(), key); err != nil {
		t.Fatal(err)
	}
	if keys := entryKeys(t, rh.client, "cross-scope", keyHash); len(keys) != 1 {
		t.Fatalf("expected scope-a entry to remain after scope-b invalidation, got %v", keys)
	}
	if err := rh.client.Del(t.Context(), metadataKey("cross-scope", "kgen", keyHash)).Err(); err != nil {
		t.Fatal(err)
	}

	version.Store(2)
	res2, st2, err := cA.FetchWithStatus(req, opts)
	if err != nil || st2 != pbssr.CacheMiss || readBody(t, res2) != "v2" {
		t.Fatalf("after kgen deletion: st=%q err=%v", st2, err)
	}
	res3, st3, err := cA.FetchWithStatus(req, opts)
	if err != nil || st3 != pbssr.CacheHit || readBody(t, res3) != "v2" {
		t.Fatalf("repaired hit: st=%q err=%v", st3, err)
	}
}

func TestRedisPurgeAndEpochMetadataDeletion(t *testing.T) {
	rh := startRedis(t)
	store := newRedisStore(t, rh.client, nil)

	var version atomic.Int32
	version.Store(1)
	api := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprintf(w, "v%d", version.Load())
	})
	bundle := `globalThis.__PB_SSR__ = {
		async fetch() {
			const res = await fetch("/api/item");
			return new Response(await res.text());
		}
	};`

	r := newTestRenderer(t, bundle, api)
	c := pbssr.NewResponseCache(r, pbssr.CacheConfig{Store: store, Namespace: "purge-meta", TTL: time.Minute})
	defer c.Close()

	req := httptest.NewRequest(http.MethodGet, "https://example.com/item", nil)
	opts := pbssr.FetchOptions{Origin: "https://example.com"}

	res1, st1, err := c.FetchWithStatus(req, opts)
	if err != nil || st1 != pbssr.CacheMiss || readBody(t, res1) != "v1" {
		t.Fatalf("seed fetch: st=%q err=%v", st1, err)
	}

	// Purge rotates the namespace identifier. Losing it must not make the old
	// namespace generation (or a token captured from it) valid again.
	if err := c.Purge(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := rh.client.Del(t.Context(), metadataKey("purge-meta", "nsgen", "")).Err(); err != nil {
		t.Fatal(err)
	}
	version.Store(2)
	res2, st2, err := c.FetchWithStatus(req, opts)
	if err != nil || st2 != pbssr.CacheMiss || readBody(t, res2) != "v2" {
		t.Fatalf("after nsgen deletion: st=%q err=%v", st2, err)
	}

	// Losing the epoch must reinitialize it with a fresh identifier so old
	// records are misses rather than hits.
	if err := rh.client.Del(t.Context(), metadataKey("purge-meta", "epoch", "")).Err(); err != nil {
		t.Fatal(err)
	}
	version.Store(3)
	res3, st3, err := c.FetchWithStatus(req, opts)
	if err != nil || st3 != pbssr.CacheMiss || readBody(t, res3) != "v3" {
		t.Fatalf("after epoch deletion: st=%q err=%v", st3, err)
	}
	res4, st4, err := c.FetchWithStatus(req, opts)
	if err != nil || st4 != pbssr.CacheHit || readBody(t, res4) != "v3" {
		t.Fatalf("after epoch reinitialization hit: st=%q err=%v", st4, err)
	}
}

func TestRedisStaleTokenRejectedWhenMetadataMissing(t *testing.T) {
	rh := startRedis(t)
	ctx := t.Context()
	now := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)

	for _, kind := range []string{"epoch", "nsgen", "kgen"} {
		t.Run(kind, func(t *testing.T) {
			store := newRedisStore(t, rh.client, func() time.Time { return now })
			namespace := "missing-" + kind
			scope := "scope-a"
			key := "GET|https://example.com|/item"
			keyHash := redisKeyHash(key)

			lookup, err := store.Get(ctx, namespace, scope, key)
			if err != nil || lookup.Outcome != pbssr.CacheLookupMiss {
				t.Fatalf("initial Get: outcome=%v err=%v", lookup.Outcome, err)
			}
			if lookup.Token == "" {
				t.Fatal("initial Get returned empty token")
			}
			out, err := store.Put(ctx, namespace, scope, key, lookup.Token, testCacheRecord(now, "v1", time.Minute))
			if err != nil || out != pbssr.CachePutStored {
				t.Fatalf("initial Put: outcome=%v err=%v", out, err)
			}

			if err := rh.client.Del(ctx, metadataKey(namespace, kind, keyHash)).Err(); err != nil {
				t.Fatal(err)
			}
			out, err = store.Put(ctx, namespace, scope, key, lookup.Token, testCacheRecord(now, "stale-write", time.Minute))
			if err != nil {
				t.Fatalf("stale Put error: %v", err)
			}
			if out != pbssr.CachePutStaleToken {
				t.Fatalf("stale Put after %s deletion = %v, want CachePutStaleToken", kind, out)
			}

			lookup2, err := store.Get(ctx, namespace, scope, key)
			if err != nil {
				t.Fatalf("Get after deletion: %v", err)
			}
			if lookup2.Outcome != pbssr.CacheLookupMiss {
				t.Fatalf("Get after %s deletion = Hit, want Miss (stale record resurrected)", kind)
			}
			if lookup2.Token == lookup.Token {
				t.Fatalf("token did not rotate after %s deletion: %q", kind, lookup2.Token)
			}
			out, err = store.Put(ctx, namespace, scope, key, lookup2.Token, testCacheRecord(now, "v3", time.Minute))
			if err != nil || out != pbssr.CachePutStored {
				t.Fatalf("fresh Put: outcome=%v err=%v", out, err)
			}
			hit, err := store.Get(ctx, namespace, scope, key)
			if err != nil || hit.Outcome != pbssr.CacheLookupHit || string(hit.Record.Body) != "v3" {
				t.Fatalf("fresh Get: outcome=%v body=%q err=%v", hit.Outcome, hit.Record.Body, err)
			}
		})
	}

	t.Run("all_metadata", func(t *testing.T) {
		store := newRedisStore(t, rh.client, func() time.Time { return now })
		namespace := "missing-all"
		scope := "scope-a"
		key := "GET|https://example.com|/item"
		lookup, err := store.Get(ctx, namespace, scope, key)
		if err != nil || lookup.Outcome != pbssr.CacheLookupMiss {
			t.Fatalf("initial Get: outcome=%v err=%v", lookup.Outcome, err)
		}
		out, err := store.Put(ctx, namespace, scope, key, lookup.Token, testCacheRecord(now, "v1", time.Minute))
		if err != nil || out != pbssr.CachePutStored {
			t.Fatalf("initial Put: outcome=%v err=%v", out, err)
		}
		metaKeys := []string{
			metadataKey(namespace, "epoch", ""),
			metadataKey(namespace, "nsgen", ""),
			metadataKey(namespace, "kgen", redisKeyHash(key)),
		}
		before := make([]string, len(metaKeys))
		for i, mk := range metaKeys {
			before[i], err = rh.client.Get(ctx, mk).Result()
			if err != nil {
				t.Fatal(err)
			}
		}
		if err := rh.client.Del(ctx, metaKeys...).Err(); err != nil {
			t.Fatal(err)
		}
		out, err = store.Put(ctx, namespace, scope, key, lookup.Token, testCacheRecord(now, "stale-write", time.Minute))
		if err != nil || out != pbssr.CachePutStaleToken {
			t.Fatalf("stale Put after all metadata deletion: outcome=%v err=%v", out, err)
		}
		fresh, err := store.Get(ctx, namespace, scope, key)
		if err != nil || fresh.Outcome != pbssr.CacheLookupMiss {
			t.Fatalf("Get after all metadata deletion: outcome=%v err=%v", fresh.Outcome, err)
		}
		if fresh.Token == lookup.Token {
			t.Fatalf("token did not rotate after all metadata deletion: %q", fresh.Token)
		}
		for i, mk := range metaKeys {
			after, err := rh.client.Get(ctx, mk).Result()
			if err != nil {
				t.Fatal(err)
			}
			if after == before[i] {
				t.Fatalf("%s identifier did not rotate after metadata deletion", mk)
			}
		}
		out, err = store.Put(ctx, namespace, scope, key, fresh.Token, testCacheRecord(now, "v3", time.Minute))
		if err != nil || out != pbssr.CachePutStored {
			t.Fatalf("fresh Put: outcome=%v err=%v", out, err)
		}
		hit, err := store.Get(ctx, namespace, scope, key)
		if err != nil || hit.Outcome != pbssr.CacheLookupHit || string(hit.Record.Body) != "v3" {
			t.Fatalf("fresh Get: outcome=%v body=%q err=%v", hit.Outcome, hit.Record.Body, err)
		}
	})
}

func TestRedisPurgeAndPrefixRotateGenerationTokens(t *testing.T) {
	rh := startRedis(t)
	ctx := t.Context()
	now := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)

	operations := []struct {
		name string
		run  func(store *pbredis.Store, namespace, scope, key string) error
	}{
		{
			name: "purge",
			run: func(store *pbredis.Store, namespace, scope, key string) error {
				return store.Purge(ctx, namespace)
			},
		},
		{
			name: "invalidate_prefix",
			run: func(store *pbredis.Store, namespace, scope, key string) error {
				return store.InvalidatePrefix(ctx, namespace, scope, "GET|https://example.com|/")
			},
		},
	}
	for _, op := range operations {
		t.Run(op.name, func(t *testing.T) {
			store := newRedisStore(t, rh.client, func() time.Time { return now })
			namespace := "rotate-" + op.name
			scope := "scope-a"
			key := "GET|https://example.com|/item"
			lookup, err := store.Get(ctx, namespace, scope, key)
			if err != nil || lookup.Outcome != pbssr.CacheLookupMiss {
				t.Fatalf("Get: outcome=%v err=%v", lookup.Outcome, err)
			}
			out, err := store.Put(ctx, namespace, scope, key, lookup.Token, testCacheRecord(now, "v1", time.Minute))
			if err != nil || out != pbssr.CachePutStored {
				t.Fatalf("Put: outcome=%v err=%v", out, err)
			}

			if err := op.run(store, namespace, scope, key); err != nil {
				t.Fatal(err)
			}
			out, err = store.Put(ctx, namespace, scope, key, lookup.Token, testCacheRecord(now, "stale", time.Minute))
			if err != nil || out != pbssr.CachePutStaleToken {
				t.Fatalf("stale Put after %s: outcome=%v err=%v", op.name, out, err)
			}
			if err := rh.client.Del(ctx, metadataKey(namespace, "nsgen", "")).Err(); err != nil {
				t.Fatal(err)
			}
			out, err = store.Put(ctx, namespace, scope, key, lookup.Token, testCacheRecord(now, "stale2", time.Minute))
			if err != nil || out != pbssr.CachePutStaleToken {
				t.Fatalf("stale Put after %s + metadata deletion: outcome=%v err=%v", op.name, out, err)
			}
			next, err := store.Get(ctx, namespace, scope, key)
			if err != nil || next.Outcome != pbssr.CacheLookupMiss {
				t.Fatalf("Get after %s + metadata deletion: outcome=%v err=%v", op.name, next.Outcome, err)
			}
			if next.Token == lookup.Token {
				t.Fatalf("token did not rotate after %s", op.name)
			}
			out, err = store.Put(ctx, namespace, scope, key, next.Token, testCacheRecord(now, "v2", time.Minute))
			if err != nil || out != pbssr.CachePutStored {
				t.Fatalf("fresh Put: outcome=%v err=%v", out, err)
			}
			hit, err := store.Get(ctx, namespace, scope, key)
			if err != nil || hit.Outcome != pbssr.CacheLookupHit || string(hit.Record.Body) != "v2" {
				t.Fatalf("fresh Get: outcome=%v body=%q err=%v", hit.Outcome, hit.Record.Body, err)
			}
		})
	}
}

func TestRedisMetadataExpiryReinitializesIdentifiers(t *testing.T) {
	rh := startRedis(t)
	ctx := t.Context()
	store, err := pbredis.New(pbredis.Config{
		Client:           rh.client,
		KeyGenerationTTL: 50 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	namespace := "meta-expiry"
	scope := "scope-a"
	key := "GET|https://example.com|/item"
	keyHash := redisKeyHash(key)
	lookup, err := store.Get(ctx, namespace, scope, key)
	if err != nil || lookup.Outcome != pbssr.CacheLookupMiss {
		t.Fatalf("Get: outcome=%v err=%v", lookup.Outcome, err)
	}
	now := time.Now()
	out, err := store.Put(ctx, namespace, scope, key, lookup.Token, testCacheRecord(now, "v1", time.Minute))
	if err != nil || out != pbssr.CachePutStored {
		t.Fatalf("Put: outcome=%v err=%v", out, err)
	}
	metaKeys := []string{
		metadataKey(namespace, "epoch", ""),
		metadataKey(namespace, "nsgen", ""),
		metadataKey(namespace, "kgen", keyHash),
	}
	before := make([]string, len(metaKeys))
	for i, mk := range metaKeys {
		before[i], err = rh.client.Get(ctx, mk).Result()
		if err != nil {
			t.Fatal(err)
		}
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		allGone := true
		for _, mk := range metaKeys {
			ttl, err := rh.client.PTTL(ctx, mk).Result()
			if err != nil {
				t.Fatal(err)
			}
			if ttl >= 0 {
				allGone = false
				break
			}
		}
		if allGone {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("metadata keys did not expire within %v", time.Second)
		}
		time.Sleep(5 * time.Millisecond)
	}
	if exists, err := rh.client.Exists(ctx, singleEntryKey(t, rh.client, namespace, keyHash)).Result(); err != nil || exists != 1 {
		t.Fatalf("entry should still exist before metadata reinit: exists=%d err=%v", exists, err)
	}

	fresh, err := store.Get(ctx, namespace, scope, key)
	if err != nil || fresh.Outcome != pbssr.CacheLookupMiss {
		t.Fatalf("Get after metadata expiry: outcome=%v err=%v", fresh.Outcome, err)
	}
	if fresh.Token == lookup.Token {
		t.Fatalf("token did not change after metadata expiry: %q", fresh.Token)
	}
	for i, mk := range metaKeys {
		after, err := rh.client.Get(ctx, mk).Result()
		if err != nil {
			t.Fatal(err)
		}
		if after == before[i] {
			t.Fatalf("%s identifier did not rotate after metadata expiry", mk)
		}
	}
	out, err = store.Put(ctx, namespace, scope, key, fresh.Token, testCacheRecord(now, "v2", time.Minute))
	if err != nil || out != pbssr.CachePutStored {
		t.Fatalf("fresh Put: outcome=%v err=%v", out, err)
	}
	hit, err := store.Get(ctx, namespace, scope, key)
	if err != nil || hit.Outcome != pbssr.CacheLookupHit || string(hit.Record.Body) != "v2" {
		t.Fatalf("fresh Get: outcome=%v body=%q err=%v", hit.Outcome, hit.Record.Body, err)
	}
}

func TestRedisMetadataTTLBoundedAndTTLValidation(t *testing.T) {
	rh := startRedis(t)
	ctx := t.Context()
	now := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)

	if _, err := pbredis.New(pbredis.Config{Client: rh.client, KeyGenerationTTL: 500 * time.Microsecond}); !errors.Is(err, pbredis.ErrInvalidConfig) {
		t.Fatalf("sub-millisecond KeyGenerationTTL error = %v, want ErrInvalidConfig", err)
	}
	if _, err := pbredis.New(pbredis.Config{Client: rh.client, KeyGenerationTTL: 999 * time.Microsecond}); !errors.Is(err, pbredis.ErrInvalidConfig) {
		t.Fatalf("999us KeyGenerationTTL error = %v, want ErrInvalidConfig", err)
	}
	if _, err := pbredis.New(pbredis.Config{Client: rh.client, KeyGenerationTTL: time.Millisecond}); err != nil {
		t.Fatalf("1ms KeyGenerationTTL = %v, want valid", err)
	}

	store, err := pbredis.New(pbredis.Config{
		Client:           rh.client,
		Now:              func() time.Time { return now },
		KeyGenerationTTL: 30 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	namespace := "ttl"
	key := "GET|https://example.com|/ttl"
	keyHash := redisKeyHash(key)
	lookup, err := store.Get(ctx, namespace, "scope", key)
	if err != nil || lookup.Outcome != pbssr.CacheLookupMiss {
		t.Fatalf("Get: outcome=%v err=%v", lookup.Outcome, err)
	}
	for _, metaKey := range []string{
		metadataKey(namespace, "epoch", ""),
		metadataKey(namespace, "nsgen", ""),
		metadataKey(namespace, "kgen", keyHash),
		fmt.Sprintf("pbssr:cache:{%s}:seq", namespace),
	} {
		ttl, err := rh.client.PTTL(ctx, metaKey).Result()
		if err != nil {
			t.Fatal(err)
		}
		if ttl <= 0 || ttl > 30*time.Second {
			t.Fatalf("%s PTTL = %v, want bounded in (0, 30s]", metaKey, ttl)
		}
	}

	// A valid current write expires normally and never leaves a stale hit.
	out, err := store.Put(ctx, namespace, "scope", key, lookup.Token, testCacheRecord(now, "short-lived", 60*time.Millisecond))
	if err != nil || out != pbssr.CachePutStored {
		t.Fatalf("short Put: outcome=%v err=%v", out, err)
	}
	if hit, err := store.Get(ctx, namespace, "scope", key); err != nil || hit.Outcome != pbssr.CacheLookupHit {
		t.Fatalf("short Get before expiry: outcome=%v err=%v", hit.Outcome, err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		hit, err := store.Get(ctx, namespace, "scope", key)
		if err != nil {
			t.Fatal(err)
		}
		if hit.Outcome == pbssr.CacheLookupMiss {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("entry did not expire after its Redis TTL")
		}
		time.Sleep(10 * time.Millisecond)
	}

	// A sub-millisecond entry deadline is refused rather than written with a
	// zero PX TTL.
	fresh, err := store.Get(ctx, namespace, "scope", key)
	if err != nil {
		t.Fatal(err)
	}
	out, err = store.Put(ctx, namespace, "scope", key, fresh.Token, testCacheRecord(now, "subms", 500*time.Microsecond))
	if err != nil {
		t.Fatal(err)
	}
	if out != pbssr.CachePutStaleToken {
		t.Fatalf("sub-millisecond entry TTL Put = %v, want CachePutStaleToken", out)
	}
}

func TestRedisCorruptEntryRecoveryWithoutRestart(t *testing.T) {
	rh := startRedis(t)
	store := newRedisStore(t, rh.client, nil)

	var version atomic.Int32
	version.Store(1)
	api := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprintf(w, "v%d", version.Load())
	})
	bundle := `globalThis.__PB_SSR__ = {
		async fetch() {
			const res = await fetch("/api/item");
			return new Response(await res.text());
		}
	};`

	r := newTestRenderer(t, bundle, api)
	c := pbssr.NewResponseCache(r, pbssr.CacheConfig{Store: store, Namespace: "corrupt", TTL: time.Minute})
	defer c.Close()

	req := httptest.NewRequest(http.MethodGet, "https://example.com/item", nil)
	opts := pbssr.FetchOptions{Origin: "https://example.com"}
	key, _ := c.Key(req, opts)
	keyHash := redisKeyHash(key)

	res1, st1, err := c.FetchWithStatus(req, opts)
	if err != nil || st1 != pbssr.CacheMiss || readBody(t, res1) != "v1" {
		t.Fatalf("seed fetch: st=%q err=%v", st1, err)
	}
	entryKey := singleEntryKey(t, rh.client, "corrupt", keyHash)
	rendersBefore := r.Stats().TotalRenders

	cases := []struct {
		name  string
		level string
		setup func(t *testing.T)
	}{
		{
			name:  "malformed_payload",
			level: "v2",
			setup: func(t *testing.T) {
				if err := rh.client.HSet(t.Context(), entryKey, "p", "corrupt-bytes").Err(); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name:  "wrong_type",
			level: "v3",
			setup: func(t *testing.T) {
				if err := rh.client.Set(t.Context(), entryKey, "wrong-type-string", time.Minute).Err(); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name:  "missing_payload_field",
			level: "v4",
			setup: func(t *testing.T) {
				if err := rh.client.HDel(t.Context(), entryKey, "p").Err(); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name:  "missing_generation_field",
			level: "v5",
			setup: func(t *testing.T) {
				if err := rh.client.HDel(t.Context(), entryKey, "n").Err(); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name:  "malformed_generation_field",
			level: "v6",
			setup: func(t *testing.T) {
				if err := rh.client.HSet(t.Context(), entryKey, "k", "not-a-generation").Err(); err != nil {
					t.Fatal(err)
				}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			version.Store(int32(tc.level[1] - '0'))
			tc.setup(t)
			res, st, err := c.FetchWithStatus(req, opts)
			if err != nil || st != pbssr.CacheMiss || readBody(t, res) != tc.level {
				t.Fatalf("corrupt fetch: st=%q err=%v", st, err)
			}
			res2, st2, err := c.FetchWithStatus(req, opts)
			if err != nil || st2 != pbssr.CacheHit || readBody(t, res2) != tc.level {
				t.Fatalf("repaired fetch: st=%q err=%v", st2, err)
			}
		})
	}
	if got := r.Stats().TotalRenders; got != rendersBefore+int64(len(cases)) {
		t.Fatalf("TotalRenders = %d, want %d (repaired records should hit)", got, rendersBefore+int64(len(cases)))
	}
}

func TestRedisOversizedCorruptPayloadRecoversWithoutDump(t *testing.T) {
	rh := startRedis(t)
	store, err := pbredis.New(pbredis.Config{Client: rh.client, MaxEntryBytes: 1024})
	if err != nil {
		t.Fatal(err)
	}
	var version atomic.Int32
	version.Store(1)
	api := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprintf(w, "v%d", version.Load())
	})
	bundle := `globalThis.__PB_SSR__ = {
		async fetch() {
			const res = await fetch("/api/item");
			return new Response(await res.text());
		}
	};`
	r := newTestRenderer(t, bundle, api)
	c := pbssr.NewResponseCache(r, pbssr.CacheConfig{Store: store, Namespace: "oversized", TTL: time.Minute})
	defer c.Close()

	req := httptest.NewRequest(http.MethodGet, "https://example.com/item", nil)
	opts := pbssr.FetchOptions{Origin: "https://example.com"}
	key, _ := c.Key(req, opts)
	keyHash := redisKeyHash(key)
	res1, st1, err := c.FetchWithStatus(req, opts)
	if err != nil || st1 != pbssr.CacheMiss || readBody(t, res1) != "v1" {
		t.Fatalf("seed fetch: st=%q err=%v", st1, err)
	}
	entryKey := singleEntryKey(t, rh.client, "oversized", keyHash)
	if err := rh.client.HSet(t.Context(), entryKey, "p", strings.Repeat("x", 2048)).Err(); err != nil {
		t.Fatal(err)
	}
	version.Store(2)
	res2, st2, err := c.FetchWithStatus(req, opts)
	if err != nil || st2 != pbssr.CacheMiss || readBody(t, res2) != "v2" {
		t.Fatalf("oversized corrupt fetch: st=%q err=%v", st2, err)
	}
	res3, st3, err := c.FetchWithStatus(req, opts)
	if err != nil || st3 != pbssr.CacheHit || readBody(t, res3) != "v2" {
		t.Fatalf("oversized repaired fetch: st=%q err=%v", st3, err)
	}
}

func TestRedisCorruptRecoveryPreservesConcurrentWrite(t *testing.T) {
	for _, corruptKind := range []string{
		"malformed_payload",
		"wrong_type",
		"missing_generation_field",
		"malformed_generation_field",
	} {
		t.Run(corruptKind, func(t *testing.T) {
			rh := startRedis(t)
			store := newRedisStore(t, rh.client, nil)
			bundle := `globalThis.__PB_SSR__ = {
				async fetch() {
					const res = await fetch("/api/item");
					return new Response(await res.text());
				}
			};`
			seedAPI := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = fmt.Fprint(w, "seed")
			})
			rSeed := newTestRenderer(t, bundle, seedAPI)
			cSeed := pbssr.NewResponseCache(rSeed, pbssr.CacheConfig{Store: store, Namespace: "repair-race", TTL: time.Minute})
			defer cSeed.Close()

			req := httptest.NewRequest(http.MethodGet, "https://example.com/item", nil)
			opts := pbssr.FetchOptions{Origin: "https://example.com"}
			key, _ := cSeed.Key(req, opts)
			keyHash := redisKeyHash(key)
			resSeed, stSeed, err := cSeed.FetchWithStatus(req, opts)
			if err != nil || stSeed != pbssr.CacheMiss || readBody(t, resSeed) != "seed" {
				t.Fatalf("seed fetch: st=%q err=%v", stSeed, err)
			}
			entryKey := singleEntryKey(t, rh.client, "repair-race", keyHash)
			switch corruptKind {
			case "malformed_payload":
				if err := rh.client.HSet(t.Context(), entryKey, "p", "corrupt-bytes").Err(); err != nil {
					t.Fatal(err)
				}
			case "wrong_type":
				if err := rh.client.Set(t.Context(), entryKey, "wrong-type-string", time.Minute).Err(); err != nil {
					t.Fatal(err)
				}
			case "missing_generation_field":
				if err := rh.client.HDel(t.Context(), entryKey, "n").Err(); err != nil {
					t.Fatal(err)
				}
			case "malformed_generation_field":
				if err := rh.client.HSet(t.Context(), entryKey, "k", "not-a-generation").Err(); err != nil {
					t.Fatal(err)
				}
			}

			started := make(chan struct{})
			release := make(chan struct{})
			var startedOnce, releaseOnce sync.Once
			releaseSlow := func() { releaseOnce.Do(func() { close(release) }) }
			slowAPI := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				startedOnce.Do(func() { close(started) })
				select {
				case <-release:
				case <-r.Context().Done():
					return
				}
				_, _ = fmt.Fprint(w, "older")
			})
			newAPI := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = fmt.Fprint(w, "newer")
			})
			rSlow := newTestRenderer(t, bundle, slowAPI)
			rNew := newTestRenderer(t, bundle, newAPI)
			cSlow := pbssr.NewResponseCache(rSlow, pbssr.CacheConfig{Store: store, Namespace: "repair-race", TTL: time.Minute})
			defer cSlow.Close()
			cNew := pbssr.NewResponseCache(rNew, pbssr.CacheConfig{Store: store, Namespace: "repair-race", TTL: time.Minute})
			defer cNew.Close()
			defer releaseSlow()

			type result struct {
				status pbssr.CacheStatus
				body   string
				err    error
			}
			slowDone := make(chan result, 1)
			go func() {
				res, st, err := cSlow.FetchWithStatus(req, opts)
				if err != nil {
					slowDone <- result{err: err}
					return
				}
				defer res.Body.Close()
				body, err := io.ReadAll(res.Body)
				if err != nil {
					slowDone <- result{err: err}
					return
				}
				slowDone <- result{status: st, body: string(body)}
			}()
			select {
			case <-started:
			case <-time.After(5 * time.Second):
				t.Fatal("timed out waiting for slow repair render to start")
			}

			resNew, stNew, err := cNew.FetchWithStatus(req, opts)
			if err != nil || stNew != pbssr.CacheMiss || readBody(t, resNew) != "newer" {
				t.Fatalf("competing write: st=%q err=%v", stNew, err)
			}

			releaseSlow()
			var slow result
			select {
			case slow = <-slowDone:
			case <-time.After(5 * time.Second):
				t.Fatal("timed out waiting for slow repair render")
			}
			if slow.err != nil || slow.status != pbssr.CacheMiss || slow.body != "older" {
				t.Fatalf("slow repair result = %+v", slow)
			}

			rendersBefore := rNew.Stats().TotalRenders
			resHit, stHit, err := cNew.FetchWithStatus(req, opts)
			if err != nil || stHit != pbssr.CacheHit || readBody(t, resHit) != "newer" {
				t.Fatalf("competing valid write was overwritten: st=%q err=%v", stHit, err)
			}
			if got := rNew.Stats().TotalRenders; got != rendersBefore {
				t.Fatalf("hit rendered again: renders %d -> %d", rendersBefore, got)
			}
		})
	}
}

func TestRedisPolicyRejectedRecordBypassesSharing(t *testing.T) {
	rh := startRedis(t)
	store := newRedisStore(t, rh.client, nil)

	api := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, "public-origin")
	})
	bundle := `globalThis.__PB_SSR__ = {
		async fetch() {
			const res = await fetch("/api/item");
			return new Response(await res.text());
		}
	};`
	r := newTestRenderer(t, bundle, api)
	events := make(chan pbssr.DecisionEvent, 32)
	obs := pbssr.DecisionObserver(func(_ context.Context, ev pbssr.DecisionEvent) {
		select {
		case events <- ev:
		default:
		}
	})
	c := pbssr.NewResponseCache(r, pbssr.CacheConfig{
		Store: store, Namespace: "policy", TTL: time.Minute, Observer: obs,
	})
	defer c.Close()

	req := httptest.NewRequest(http.MethodGet, "https://example.com/item", nil)
	opts := pbssr.FetchOptions{Origin: "https://example.com"}
	key, _ := c.Key(req, opts)
	keyHash := redisKeyHash(key)
	res1, st1, err := c.FetchWithStatus(req, opts)
	if err != nil || st1 != pbssr.CacheMiss || readBody(t, res1) != "public-origin" {
		t.Fatalf("seed fetch: st=%q err=%v", st1, err)
	}

	entryKey := singleEntryKey(t, rh.client, "policy", keyHash)
	scope := entryScope(t, entryKey)
	lookup, err := store.Get(t.Context(), "policy", scope, key)
	if err != nil || lookup.Outcome != pbssr.CacheLookupHit {
		t.Fatalf("store Get: outcome=%v err=%v", lookup.Outcome, err)
	}
	rec := testCacheRecord(time.Now(), "private-from-store", time.Minute)
	rec.Header.Set("Set-Cookie", "sid=secret; HttpOnly")
	if out, err := store.Put(t.Context(), "policy", scope, key, lookup.Token, rec); err != nil || out != pbssr.CachePutStored {
		t.Fatalf("store Put policy record: outcome=%v err=%v", out, err)
	}

	res2, st2, err := c.FetchWithStatus(req, opts)
	if err != nil || st2 != pbssr.CacheBypass || readBody(t, res2) != "public-origin" {
		t.Fatalf("policy rejected fetch: st=%q err=%v", st2, err)
	}
	foundReason := false
	for {
		select {
		case ev := <-events:
			if ev.Event == pbssr.EventCacheDecision && ev.Outcome == "bypass" && ev.Reason == "store_policy_rejected" {
				foundReason = true
			}
		default:
			goto drained
		}
	}
drained:
	if !foundReason {
		t.Fatal("expected store_policy_rejected bypass event")
	}
	res3, st3, err := c.FetchWithStatus(req, opts)
	if err != nil || st3 != pbssr.CacheBypass || readBody(t, res3) != "public-origin" {
		t.Fatalf("policy rejected record should keep bypassing: st=%q err=%v", st3, err)
	}
}
