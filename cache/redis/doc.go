// Package redis provides an optional, Redis-backed pbssr.CacheStore for
// multi-replica pbssr deployments.
//
// It lives in an independent Go module (github.com/nedpals/playground/pbssr/cache/redis)
// so core pbssr retains zero Redis dependencies.
//
// # Client Ownership
//
// The host application creates, configures (TLS, ACLs, dial/read/write
// timeouts, cluster/sentinel routing), and owns the redis.UniversalClient
// lifecycle. Store never calls Close on the borrowed client.
//
// # Invalidation Semantics
//
// All Redis operations are O(1) atomic Lua scripts with zero KEYS, SCAN, or
// FLUSHDB calls:
//   - Invalidate bumps a per-key monotonic generation counter (with PEXPIRE
//     KeyGenerationTTL) and deletes the entry for the current scope, blocking
//     any in-flight renders across all scopes in the namespace from
//     resurrecting stale responses.
//   - Purge bumps the namespace generation counter.
//   - InvalidatePrefix conservatively bumps the namespace generation counter in
//     O(1) to avoid O(N) key scans.
package redis
