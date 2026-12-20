package redis

import (
	"context"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/nedpals/playground/pbssr"
	"github.com/redis/go-redis/v9"
)

const (
	defaultKeyPrefix        = "pbssr:cache"
	defaultKeyGenerationTTL = 24 * time.Hour

	repairKindAbsent = "absent"
)

// ErrInvalidConfig indicates an invalid Redis cache store configuration.
var ErrInvalidConfig = errors.New("pbssr/cache/redis: invalid config")

// Config configures a Redis-backed pbssr.CacheStore.
type Config struct {
	// Client is a host-owned Redis UniversalClient (single node, sentinel, or cluster).
	// Required. Store never calls Close on Client.
	Client redis.UniversalClient
	// KeyPrefix prefixes all Redis keys created by Store. Defaults to "pbssr:cache".
	KeyPrefix string
	// MaxEntryBytes bounds encoded/decoded CacheRecord payloads. Defaults to 16 MiB.
	// Negative values fail validation.
	MaxEntryBytes int
	// Now provides the current time for computing Redis PX TTLs. Defaults to time.Now.
	Now func() time.Time
	// KeyGenerationTTL sets the PEXPIRE TTL for generation metadata (namespace
	// epoch, namespace generation, per-key generation, and replay sequence
	// counter). Get and invalidations refresh it. Missing, malformed, or expired
	// metadata is replaced with fresh per-execution identifiers, so old records
	// miss and old tokens are rejected. Defaults to 24h when 0. Positive values
	// below 1ms fail validation because Redis PEXPIRE uses millisecond precision.
	KeyGenerationTTL time.Duration
}

// ValidateConfig checks Config fields.
func (cfg Config) ValidateConfig() error {
	if cfg.Client == nil {
		return fmt.Errorf("%w: Client is required", ErrInvalidConfig)
	}
	if cfg.MaxEntryBytes < 0 {
		return fmt.Errorf("%w: MaxEntryBytes must be zero or positive (got %d)", ErrInvalidConfig, cfg.MaxEntryBytes)
	}
	if cfg.KeyGenerationTTL < 0 {
		return fmt.Errorf("%w: KeyGenerationTTL must be zero or positive (got %v)", ErrInvalidConfig, cfg.KeyGenerationTTL)
	}
	if cfg.KeyGenerationTTL > 0 && cfg.KeyGenerationTTL < time.Millisecond {
		return fmt.Errorf("%w: KeyGenerationTTL must be zero or at least 1ms (got %v)", ErrInvalidConfig, cfg.KeyGenerationTTL)
	}
	if cfg.KeyPrefix != "" && !validKeySegment(cfg.KeyPrefix) {
		return fmt.Errorf("%w: KeyPrefix must not contain whitespace, control characters, or '{'/'}'", ErrInvalidConfig)
	}
	return nil
}

func validKeySegment(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if unicode.IsSpace(r) || unicode.IsControl(r) || r == '{' || r == '}' {
			return false
		}
	}
	return true
}

// Store implements pbssr.CacheStore using atomic Redis Lua scripts over a
// constant number of keys.
type Store struct {
	client           redis.UniversalClient
	keyPrefix        string
	maxEntryBytes    int
	now              func() time.Time
	keyGenerationTTL time.Duration
}

var _ pbssr.CacheStore = (*Store)(nil)

// New constructs a validated Redis CacheStore.
func New(cfg Config) (*Store, error) {
	if err := cfg.ValidateConfig(); err != nil {
		return nil, err
	}
	prefix := cfg.KeyPrefix
	if prefix == "" {
		prefix = defaultKeyPrefix
	}
	maxBytes := cfg.MaxEntryBytes
	if maxBytes == 0 {
		maxBytes = defaultMaxBytes
	}
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	kgenTTL := cfg.KeyGenerationTTL
	if kgenTTL == 0 {
		kgenTTL = defaultKeyGenerationTTL
	}
	return &Store{
		client:           cfg.Client,
		keyPrefix:        prefix,
		maxEntryBytes:    maxBytes,
		now:              now,
		keyGenerationTTL: kgenTTL,
	}, nil
}

func (s *Store) metadataTTLMs() string {
	ms := s.keyGenerationTTL.Milliseconds()
	if ms < 1 {
		ms = 1
	}
	return strconv.FormatInt(ms, 10)
}

func (s *Store) epochKey(namespace string) string {
	return s.keyPrefix + ":{" + namespace + "}:epoch"
}

func (s *Store) nsGenKey(namespace string) string {
	return s.keyPrefix + ":{" + namespace + "}:nsgen"
}

func (s *Store) seqKey(namespace string) string {
	return s.keyPrefix + ":{" + namespace + "}:seq"
}

func keyHash(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])
}

// payloadFingerprint identifies an observed malformed payload for conditional
// cleanup. SHA-1 is used because Redis Lua exposes redis.sha1hex.
func payloadFingerprint(payload []byte) string {
	sum := sha1.Sum(payload)
	return hex.EncodeToString(sum[:])
}

func (s *Store) keyGenKey(namespace, key string) string {
	return s.keyPrefix + ":{" + namespace + "}:kgen:" + keyHash(key)
}

func (s *Store) entryKey(namespace, scope, key string) string {
	return s.keyPrefix + ":{" + namespace + "}:entry:" + scope + ":" + keyHash(key)
}

func randomIdentifierHex() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

func formatToken(epoch, nsGen, keyGen string) pbssr.CacheToken {
	return pbssr.CacheToken(epoch + ":" + nsGen + ":" + keyGen)
}

func formatRepairToken(epoch, nsGen, keyGen string) pbssr.CacheToken {
	return pbssr.CacheToken(epoch + ":" + nsGen + ":" + keyGen + ":repair:" + repairKindAbsent)
}

type tokenParts struct {
	epoch      string
	nsGen      string
	keyGen     string
	repairKind string
}

func parseToken(token pbssr.CacheToken) (tokenParts, bool) {
	parts := strings.Split(string(token), ":")
	switch len(parts) {
	case 3:
		if parts[0] == "" || parts[1] == "" || parts[2] == "" {
			return tokenParts{}, false
		}
		return tokenParts{epoch: parts[0], nsGen: parts[1], keyGen: parts[2]}, true
	case 5:
		if parts[0] == "" || parts[1] == "" || parts[2] == "" || parts[3] != "repair" || parts[4] != repairKindAbsent {
			return tokenParts{}, false
		}
		return tokenParts{
			epoch:      parts[0],
			nsGen:      parts[1],
			keyGen:     parts[2],
			repairKind: parts[4],
		}, true
	default:
		return tokenParts{}, false
	}
}

func replyString(v any) (string, bool) {
	switch s := v.(type) {
	case string:
		return s, true
	case []byte:
		return string(s), true
	default:
		return "", false
	}
}

func (s *Store) Get(ctx context.Context, namespace, scope, key string) (pbssr.CacheLookupResult, error) {
	if !validKeySegment(namespace) {
		return pbssr.CacheLookupResult{}, fmt.Errorf("%w: invalid namespace", ErrInvalidConfig)
	}
	candidateEpoch, err := randomIdentifierHex()
	if err != nil {
		return pbssr.CacheLookupResult{}, err
	}
	candidateNsGen, err := randomIdentifierHex()
	if err != nil {
		return pbssr.CacheLookupResult{}, err
	}
	candidateKeyGen, err := randomIdentifierHex()
	if err != nil {
		return pbssr.CacheLookupResult{}, err
	}
	maxBytes := s.maxEntryBytes
	if maxBytes <= 0 {
		maxBytes = defaultMaxBytes
	}
	keys := []string{
		s.epochKey(namespace),
		s.nsGenKey(namespace),
		s.keyGenKey(namespace, key),
		s.entryKey(namespace, scope, key),
		s.seqKey(namespace),
	}
	raw, err := getScript.Run(ctx, s.client, keys,
		candidateEpoch, candidateNsGen, candidateKeyGen, s.metadataTTLMs(), strconv.Itoa(maxBytes),
	).Slice()
	if err != nil {
		return pbssr.CacheLookupResult{}, err
	}
	if len(raw) != 5 {
		return pbssr.CacheLookupResult{}, fmt.Errorf("%w: unexpected getScript reply length %d", ErrCorruptRecord, len(raw))
	}
	epoch, ok := replyString(raw[0])
	if !ok || epoch == "" {
		return pbssr.CacheLookupResult{}, fmt.Errorf("%w: unexpected epoch type %T", ErrCorruptRecord, raw[0])
	}
	nsGen, ok := replyString(raw[1])
	if !ok || nsGen == "" {
		return pbssr.CacheLookupResult{}, fmt.Errorf("%w: unexpected nsgen type %T", ErrCorruptRecord, raw[1])
	}
	keyGen, ok := replyString(raw[2])
	if !ok || keyGen == "" {
		return pbssr.CacheLookupResult{}, fmt.Errorf("%w: unexpected kgen type %T", ErrCorruptRecord, raw[2])
	}

	state, ok := raw[3].(int64)
	if !ok {
		return pbssr.CacheLookupResult{}, fmt.Errorf("%w: unexpected getScript state type %T", ErrCorruptRecord, raw[3])
	}
	switch state {
	case 0:
		return pbssr.CacheLookupResult{
			Outcome: pbssr.CacheLookupMiss,
			Token:   formatToken(epoch, nsGen, keyGen),
		}, nil
	case 2:
		return pbssr.CacheLookupResult{
			Outcome: pbssr.CacheLookupMiss,
			Token:   formatRepairToken(epoch, nsGen, keyGen),
		}, nil
	case 1:
	default:
		return pbssr.CacheLookupResult{}, fmt.Errorf("%w: unexpected getScript state %d", ErrCorruptRecord, state)
	}

	var payload []byte
	switch v := raw[4].(type) {
	case string:
		payload = []byte(v)
	case []byte:
		payload = v
	default:
		return pbssr.CacheLookupResult{}, fmt.Errorf("%w: unexpected payload type %T", ErrCorruptRecord, raw[4])
	}

	rec, err := decodeRecord(payload, maxBytes)
	if err != nil {
		if errors.Is(err, ErrCorruptRecord) || errors.Is(err, ErrRecordTooLarge) {
			err = repairDeleteScript.Run(ctx, s.client, []string{s.entryKey(namespace, scope, key)},
				epoch, nsGen, keyGen, payloadFingerprint(payload),
			).Err()
			if err != nil {
				return pbssr.CacheLookupResult{}, err
			}
			return pbssr.CacheLookupResult{
				Outcome: pbssr.CacheLookupMiss,
				Token:   formatRepairToken(epoch, nsGen, keyGen),
			}, nil
		}
		return pbssr.CacheLookupResult{}, err
	}
	return pbssr.CacheLookupResult{
		Outcome: pbssr.CacheLookupHit,
		Record:  rec,
		Token:   formatToken(epoch, nsGen, keyGen),
	}, nil
}

func (s *Store) Put(ctx context.Context, namespace, scope, key string, token pbssr.CacheToken, record pbssr.CacheRecord) (pbssr.CachePutOutcome, error) {
	if !validKeySegment(namespace) {
		return pbssr.CachePutStaleToken, fmt.Errorf("%w: invalid namespace", ErrInvalidConfig)
	}
	parts, ok := parseToken(token)
	if !ok {
		return pbssr.CachePutStaleToken, nil
	}
	ttlMs := record.StaleUntil.Sub(s.now()).Milliseconds()
	if ttlMs <= 0 {
		// Already expired; refuse to store or mark shared.
		return pbssr.CachePutStaleToken, nil
	}
	payload, err := encodeRecord(record, s.maxEntryBytes)
	if err != nil {
		return pbssr.CachePutStaleToken, err
	}
	keys := []string{
		s.epochKey(namespace),
		s.nsGenKey(namespace),
		s.keyGenKey(namespace, key),
		s.entryKey(namespace, scope, key),
	}
	res, err := putScript.Run(ctx, s.client, keys,
		parts.epoch, parts.nsGen, parts.keyGen, payload,
		strconv.FormatInt(ttlMs, 10), parts.repairKind,
	).Int()
	if err != nil {
		return pbssr.CachePutStaleToken, err
	}
	switch res {
	case 0:
		return pbssr.CachePutStaleToken, nil
	case 1:
		return pbssr.CachePutStored, nil
	default:
		return pbssr.CachePutStaleToken, fmt.Errorf("%w: unexpected putScript reply %d", ErrCorruptRecord, res)
	}
}

func (s *Store) Invalidate(ctx context.Context, namespace, scope, key string) error {
	if !validKeySegment(namespace) {
		return fmt.Errorf("%w: invalid namespace", ErrInvalidConfig)
	}
	newKeyGen, err := randomIdentifierHex()
	if err != nil {
		return err
	}
	keys := []string{
		s.keyGenKey(namespace, key),
		s.entryKey(namespace, scope, key),
		s.seqKey(namespace),
	}
	return invalidateKeyScript.Run(ctx, s.client, keys, newKeyGen, s.metadataTTLMs()).Err()
}

// InvalidatePrefix conservatively rotates the namespace generation identifier
// using constant key operations to avoid O(N) KEYS/SCAN operations in Redis.
func (s *Store) InvalidatePrefix(ctx context.Context, namespace, scope, prefix string) error {
	if !validKeySegment(namespace) {
		return fmt.Errorf("%w: invalid namespace", ErrInvalidConfig)
	}
	return s.rotateNamespace(ctx, namespace)
}

func (s *Store) Purge(ctx context.Context, namespace string) error {
	if !validKeySegment(namespace) {
		return fmt.Errorf("%w: invalid namespace", ErrInvalidConfig)
	}
	return s.rotateNamespace(ctx, namespace)
}

func (s *Store) rotateNamespace(ctx context.Context, namespace string) error {
	newNsGen, err := randomIdentifierHex()
	if err != nil {
		return err
	}
	return rotateNamespaceScript.Run(ctx, s.client,
		[]string{s.nsGenKey(namespace), s.seqKey(namespace)}, newNsGen, s.metadataTTLMs(),
	).Err()
}
