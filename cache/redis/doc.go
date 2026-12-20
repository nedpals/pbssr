// Package redis provides an optional, Redis-backed pbssr.CacheStore for
// multi-replica pbssr deployments.
//
// It lives in an independent Go module (github.com/nedpals/pbssr/cache/redis)
// so core pbssr retains zero Redis dependencies.
//
// # Client ownership
//
// The host application creates, configures (TLS, ACLs, dial/read/write
// timeouts, cluster/sentinel routing), and owns the redis.UniversalClient
// lifecycle. Store never calls Close on the borrowed client.
//
// # Invalidation semantics
//
// All Redis operations run as atomic Lua scripts over a constant number of
// keys and issue no KEYS, SCAN, or FLUSHDB calls. Value size still affects
// Redis memory reclamation for UNLINK and DEL. Store keeps three
// non-repeating generation identifiers per namespace and logical key: an
// epoch, a namespace generation, and a per-key generation. Get initializes
// missing or malformed identifiers and refreshes their bounded PEXPIRE TTL
// (Config.KeyGenerationTTL). Each script execution derives a fresh identifier
// from a bounded per-namespace sequence counter, Redis server time, and a
// caller nonce. Replaying Get, Invalidate, or Purge with the same arguments
// therefore cannot restore an older identifier.
//   - Invalidate rotates the per-key identifier with a bounded TTL and deletes
//     the entry for the current scope. Other deployment scopes in the same
//     namespace keep their entries, but those entries and outstanding tokens
//     no longer match the rotated per-key generation.
//   - Purge rotates the namespace generation identifier.
//   - InvalidatePrefix conservatively rotates the namespace generation
//     identifier using constant key operations to avoid O(N) key scans.
//
// A conditional Put succeeds only when every captured identifier still exists
// and matches atomically. Get replaces expired, evicted, or deleted generation
// metadata with fresh identifiers, so old records miss and old tokens are
// rejected instead of becoming valid again. Generation metadata expires after
// Config.KeyGenerationTTL, which must be zero or at least 1ms because Redis
// PEXPIRE uses millisecond precision.
//
// When detected, corrupt entry values (a wrong Redis key type, missing or
// malformed generation fields, a missing or oversized payload, or a payload
// that fails bounded decoding) are removed and Get returns a repair miss token.
// A hash with complete, well-formed but superseded generation fields is an
// ordinary miss. The repair Put writes only if the entry is still absent, so a
// competing valid publication survives. Unavailable Redis still returns an
// error so core pbssr can fail closed.
//
// # Mixed-version rollout
//
// This adapter writes random 32-character hex generation identifiers and cannot
// share a Redis keyspace with earlier counter-based adapter builds. Old
// replicas fail when incrementing a non-numeric identifier, and old readers
// treat missing metadata as zero. Drain or replace all old adapter replicas
// before enabling this adapter, or move new replicas to a fresh
// pbssr.CacheConfig.Namespace or Config.KeyPrefix on a coordinated cutover.
// After draining old replicas, run Purge on the active primary (or clear the
// old namespace keys) before routing traffic to new replicas, and run Purge
// again if rolling back to counter-based builds. Multiple deployment scopes
// using the same fixed adapter version can keep sharing a namespace safely;
// ordinary rolling deployments with different bundle digests stay isolated by
// ResponseCache scope and do not require a namespace change.
//
// # Acknowledged invalidation guarantee and limits
//
// A successful Invalidate, InvalidatePrefix, or Purge acknowledges the
// generation rotation on the active Redis primary. On that primary, metadata
// expiry or eviction cannot make an old record or token valid again because
// Get creates fresh per-execution identifiers when metadata is missing. The
// guarantee does not extend to asynchronous replication, replica reads,
// failover or promotion (including Sentinel and Redis Cluster), or restoration
// from a backup or snapshot. A promoted replica or restored dataset can lose
// an acknowledged rotation and reintroduce pre-invalidation records or tokens
// until entries expire or operators clear them.
//
// When stale content after failover, promotion, or restore is unacceptable,
// operators must clear the affected cache namespace or change
// pbssr.CacheConfig.Namespace or Config.KeyPrefix before serving traffic from
// the new primary. For example, delete all keys matching
// "<KeyPrefix>:{<namespace>}:*" on the new primary or start with a fresh
// namespace. Evicting metadata or entries on the active primary cannot serve
// stale content: it causes misses and rejects stale tokens, but it lowers the
// hit rate. Configure maxmemory-policy and capacity with the TTL bounds in
// mind.
package redis
