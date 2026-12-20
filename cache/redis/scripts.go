package redis

import "github.com/redis/go-redis/v9"

// getScript atomically initializes missing or malformed generation metadata
// with identifiers derived per script execution, refreshes their bounded TTL,
// reads the current generation, and inspects the entry at KEYS[4] in a single
// round-trip. All keys accessed are declared in KEYS[] for Redis Cluster and
// ACL compliance.
//
// Reply: {epoch, nsgen, kgen, state, payload} where state is:
//
//	0 = miss (absent or complete well-formed superseded generation)
//	1 = hit (matching epoch, nsgen, kgen, and payload present)
//	2 = corrupt entry removed atomically (wrong Redis type, missing/malformed
//	    generation fields, missing payload, or oversized payload)
//
// KEYS[1] = epochKey, KEYS[2] = nsGenKey, KEYS[3] = keyGenKey, KEYS[4] = entryKey,
// KEYS[5] = replay sequence key
// ARGV[1] = candidateEpoch, ARGV[2] = candidateNsGen, ARGV[3] = candidateKeyGen,
// ARGV[4] = metadata TTL milliseconds, ARGV[5] = MaxEntryBytes
var getScript = redis.NewScript(`
local function is_generation(v)
	return type(v) == 'string' and #v == 32 and string.match(v, '^[0-9a-f]+$') ~= nil
end

local ttl = tonumber(ARGV[4])
local maxEntryBytes = tonumber(ARGV[5])
if not maxEntryBytes or maxEntryBytes < 1 then
	maxEntryBytes = 16777216
end

local function fresh_id(candidate, tag)
	local t = redis.call('TIME')
	local seq = redis.call('INCR', KEYS[5])
	redis.call('PEXPIRE', KEYS[5], ttl)
	return string.sub(redis.sha1hex(candidate .. ':' .. tag .. ':' .. t[1] .. ':' .. t[2] .. ':' .. seq), 1, 32)
end

local epoch = redis.call('GET', KEYS[1])
if not is_generation(epoch) then
	epoch = fresh_id(ARGV[1], 'e')
	redis.call('SET', KEYS[1], epoch)
end
redis.call('PEXPIRE', KEYS[1], ttl)
local nsgen = redis.call('GET', KEYS[2])
if not is_generation(nsgen) then
	nsgen = fresh_id(ARGV[2], 'n')
	redis.call('SET', KEYS[2], nsgen)
end
redis.call('PEXPIRE', KEYS[2], ttl)
local kgen = redis.call('GET', KEYS[3])
if not is_generation(kgen) then
	kgen = fresh_id(ARGV[3], 'k')
	redis.call('SET', KEYS[3], kgen)
end
redis.call('PEXPIRE', KEYS[3], ttl)

local keyType = redis.call('TYPE', KEYS[4]).ok
if keyType == 'none' then
	return {epoch, nsgen, kgen, 0, false}
end
if keyType ~= 'hash' then
	redis.call('UNLINK', KEYS[4])
	return {epoch, nsgen, kgen, 2, false}
end
local vals = redis.call('HMGET', KEYS[4], 'e', 'n', 'k')
if not is_generation(vals[1]) or not is_generation(vals[2]) or not is_generation(vals[3]) then
	redis.call('UNLINK', KEYS[4])
	return {epoch, nsgen, kgen, 2, false}
end
if vals[1] == epoch and vals[2] == nsgen and vals[3] == kgen then
	if redis.call('HEXISTS', KEYS[4], 'p') == 0 then
		redis.call('UNLINK', KEYS[4])
		return {epoch, nsgen, kgen, 2, false}
	end
	if redis.call('HSTRLEN', KEYS[4], 'p') > maxEntryBytes then
		redis.call('UNLINK', KEYS[4])
		return {epoch, nsgen, kgen, 2, false}
	end
	local payload = redis.call('HGET', KEYS[4], 'p')
	if not payload then
		redis.call('UNLINK', KEYS[4])
		return {epoch, nsgen, kgen, 2, false}
	end
	return {epoch, nsgen, kgen, 1, payload}
end
return {epoch, nsgen, kgen, 0, false}
`)

// repairDeleteScript conditionally removes a malformed payload record only when
// the observed generation fields and payload are still current. It is used
// after Get's bounded decode fails so a competing valid publication survives.
// KEYS[1] = entryKey
// ARGV[1] = expectedEpoch, ARGV[2] = expectedNsGen, ARGV[3] = expectedKGen,
// ARGV[4] = observed payload SHA-1
var repairDeleteScript = redis.NewScript(`
if redis.call('TYPE', KEYS[1]).ok ~= 'hash' then
	return 0
end
local vals = redis.call('HMGET', KEYS[1], 'e', 'n', 'k', 'p')
if not vals[1] or not vals[2] or not vals[3] or not vals[4] then
	return 0
end
if vals[1] ~= ARGV[1] or vals[2] ~= ARGV[2] or vals[3] ~= ARGV[3] then
	return 0
end
if redis.sha1hex(vals[4]) ~= ARGV[4] then
	return 0
end
redis.call('UNLINK', KEYS[1])
return 1
`)

// putScript atomically verifies that every captured generation identifier
// still exists and matches, then writes the entry at KEYS[4] with PX TTL.
// A repair token with kind 'absent' writes only when the corrupt entry removed
// by Get has not since been replaced, so a competing valid publication
// survives a delayed repair Put.
// KEYS[1] = epochKey, KEYS[2] = nsGenKey, KEYS[3] = keyGenKey, KEYS[4] = entryKey
// ARGV[1] = expectedEpoch, ARGV[2] = expectedNsGen, ARGV[3] = expectedKGen,
// ARGV[4] = payload, ARGV[5] = ttlMs, ARGV[6] = repair kind (” or 'absent')
var putScript = redis.NewScript(`
local epoch = redis.call('GET', KEYS[1])
if not epoch or epoch ~= ARGV[1] then
	return 0
end
local nsgen = redis.call('GET', KEYS[2])
if not nsgen or nsgen ~= ARGV[2] then
	return 0
end
local kgen = redis.call('GET', KEYS[3])
if not kgen or kgen ~= ARGV[3] then
	return 0
end

local repair = ARGV[6]
if repair ~= '' then
	if repair ~= 'absent' then
		return 0
	end
	if redis.call('TYPE', KEYS[4]).ok ~= 'none' then
		return 0
	end
end

redis.call('DEL', KEYS[4])
redis.call('HSET', KEYS[4], 'e', epoch, 'n', nsgen, 'k', kgen, 'p', ARGV[4])
redis.call('PEXPIRE', KEYS[4], tonumber(ARGV[5]))
return 1
`)

// invalidateKeyScript atomically derives a fresh per-key generation identifier
// for this script execution, stores it with a bounded TTL, and removes the
// entry for the current scope. A replayed invocation derives a new identifier
// instead of restoring an older one.
// KEYS[1] = keyGenKey, KEYS[2] = entryKey, KEYS[3] = replay sequence key
// ARGV[1] = candidate key generation, ARGV[2] = keyGenTTLMs
var invalidateKeyScript = redis.NewScript(`
local ttl = tonumber(ARGV[2])
local t = redis.call('TIME')
local seq = redis.call('INCR', KEYS[3])
redis.call('PEXPIRE', KEYS[3], ttl)
local newKeyGen = string.sub(redis.sha1hex(ARGV[1] .. ':k:' .. t[1] .. ':' .. t[2] .. ':' .. seq), 1, 32)
redis.call('SET', KEYS[1], newKeyGen)
redis.call('PEXPIRE', KEYS[1], ttl)
redis.call('UNLINK', KEYS[2])
return 1
`)

// rotateNamespaceScript atomically derives a fresh namespace generation
// identifier for this script execution and stores it with a bounded TTL. It
// touches a constant number of keys for Purge and conservative InvalidatePrefix.
// KEYS[1] = nsGenKey, KEYS[2] = replay sequence key
// ARGV[1] = candidate namespace generation, ARGV[2] = namespace generation TTL milliseconds
var rotateNamespaceScript = redis.NewScript(`
local ttl = tonumber(ARGV[2])
local t = redis.call('TIME')
local seq = redis.call('INCR', KEYS[2])
redis.call('PEXPIRE', KEYS[2], ttl)
local newNsGen = string.sub(redis.sha1hex(ARGV[1] .. ':n:' .. t[1] .. ':' .. t[2] .. ':' .. seq), 1, 32)
redis.call('SET', KEYS[1], newNsGen)
redis.call('PEXPIRE', KEYS[1], ttl)
return 1
`)
