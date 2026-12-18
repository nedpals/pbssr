package redis

import "github.com/redis/go-redis/v9"

// getScript atomically initializes/reads the namespace epoch, reads nsgen and
// kgen, and fetches the hash entry at KEYS[4] in a single round-trip. All keys
// accessed are declared in KEYS[] for Redis Cluster and ACL compliance.
// Reply: {epoch, nsgen, kgen, state, payload} where state is:
//   0 = miss (absent or superseded generation)
//   1 = hit (matching epoch, nsgen, kgen)
//   2 = wrong Redis key type (corrupt entry)
// KEYS[1] = epochKey, KEYS[2] = nsGenKey, KEYS[3] = keyGenKey, KEYS[4] = entryKey
// ARGV[1] = candidateEpoch
var getScript = redis.NewScript(`
redis.call('SETNX', KEYS[1], ARGV[1])
local epoch = redis.call('GET', KEYS[1])
local nsgen = redis.call('GET', KEYS[2]) or '0'
local kgen = redis.call('GET', KEYS[3]) or '0'
local keyType = redis.call('TYPE', KEYS[4]).ok
if keyType == 'none' then
	return {epoch, nsgen, kgen, 0, false}
end
if keyType ~= 'hash' then
	return {epoch, nsgen, kgen, 2, false}
end
local vals = redis.call('HMGET', KEYS[4], 'e', 'n', 'k', 'p')
if vals[1] == epoch and vals[2] == nsgen and vals[3] == kgen and vals[4] then
	return {epoch, nsgen, kgen, 1, vals[4]}
end
return {epoch, nsgen, kgen, 0, false}
`)

// putScript atomically verifies epoch, nsgen, and kgen still match the
// captured Get token before writing the hash entry at KEYS[4] with PX TTL.
// Deletes any prior wrong-type value at KEYS[4] before HSET so corrupt keys recover.
// KEYS[1] = epochKey, KEYS[2] = nsGenKey, KEYS[3] = keyGenKey, KEYS[4] = entryKey
// ARGV[1] = expectedEpoch, ARGV[2] = expectedNsGen, ARGV[3] = expectedKGen, ARGV[4] = payload, ARGV[5] = ttlMs
var putScript = redis.NewScript(`
local epoch = redis.call('GET', KEYS[1])
if not epoch or epoch ~= ARGV[1] then
	return 0
end
local nsgen = redis.call('GET', KEYS[2]) or '0'
if nsgen ~= ARGV[2] then
	return 0
end
local kgen = redis.call('GET', KEYS[3]) or '0'
if kgen ~= ARGV[3] then
	return 0
end
redis.call('DEL', KEYS[4])
redis.call('HSET', KEYS[4], 'e', epoch, 'n', nsgen, 'k', kgen, 'p', ARGV[4])
redis.call('PEXPIRE', KEYS[4], tonumber(ARGV[5]))
return 1
`)

// invalidateKeyScript atomically increments the per-key generation counter
// (blocking late Puts across all scopes in the namespace) and deletes the
// entry for the current scope.
// KEYS[1] = keyGenKey, KEYS[2] = entryKey
// ARGV[1] = keyGenTTLMs
var invalidateKeyScript = redis.NewScript(`
redis.call('INCR', KEYS[1])
redis.call('PEXPIRE', KEYS[1], tonumber(ARGV[1]))
redis.call('DEL', KEYS[2])
return 1
`)

// bumpNamespaceScript atomically increments the namespace generation counter.
// Used for O(1) Purge and conservative O(1) InvalidatePrefix.
// KEYS[1] = nsGenKey
var bumpNamespaceScript = redis.NewScript(`
redis.call('INCR', KEYS[1])
return 1
`)
