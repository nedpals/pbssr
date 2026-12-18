package redis

import (
	"context"
	"crypto/rand"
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
	// KeyGenerationTTL sets the PEXPIRE on per-key invalidation generation counters.
	// Defaults to 24h when 0. Negative values fail validation.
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

// Store implements pbssr.CacheStore using atomic O(1) Redis Lua scripts.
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

func (s *Store) epochKey(namespace string) string {
	return s.keyPrefix + ":{" + namespace + "}:epoch"
}

func (s *Store) nsGenKey(namespace string) string {
	return s.keyPrefix + ":{" + namespace + "}:nsgen"
}

func keyHash(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])
}

func (s *Store) keyGenKey(namespace, key string) string {
	return s.keyPrefix + ":{" + namespace + "}:kgen:" + keyHash(key)
}

func (s *Store) entryKey(namespace, scope, key string) string {
	return s.keyPrefix + ":{" + namespace + "}:entry:" + scope + ":" + keyHash(key)
}

func randomEpochHex() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

func formatToken(epoch, nsGen, keyGen string) pbssr.CacheToken {
	return pbssr.CacheToken(epoch + ":" + nsGen + ":" + keyGen)
}

func parseToken(token pbssr.CacheToken) (epoch, nsGen, keyGen string, ok bool) {
	parts := strings.SplitN(string(token), ":", 3)
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" || parts[2] == "" {
		return "", "", "", false
	}
	return parts[0], parts[1], parts[2], true
}

func (s *Store) Get(ctx context.Context, namespace, scope, key string) (pbssr.CacheLookupResult, error) {
	if !validKeySegment(namespace) {
		return pbssr.CacheLookupResult{}, fmt.Errorf("%w: invalid namespace", ErrInvalidConfig)
	}
	candidateEpoch, err := randomEpochHex()
	if err != nil {
		return pbssr.CacheLookupResult{}, err
	}
	keys := []string{
		s.epochKey(namespace),
		s.nsGenKey(namespace),
		s.keyGenKey(namespace, key),
		s.entryKey(namespace, scope, key),
	}
	raw, err := getScript.Run(ctx, s.client, keys, candidateEpoch).Slice()
	if err != nil {
		return pbssr.CacheLookupResult{}, err
	}
	if len(raw) != 5 {
		return pbssr.CacheLookupResult{}, fmt.Errorf("%w: unexpected getScript reply length %d", ErrCorruptRecord, len(raw))
	}
	epoch := fmt.Sprint(raw[0])
	nsGen := fmt.Sprint(raw[1])
	keyGen := fmt.Sprint(raw[2])
	tok := formatToken(epoch, nsGen, keyGen)

	state, ok := raw[3].(int64)
	if !ok {
		return pbssr.CacheLookupResult{}, fmt.Errorf("%w: unexpected getScript state type %T", ErrCorruptRecord, raw[3])
	}
	switch state {
	case 0:
		return pbssr.CacheLookupResult{
			Outcome: pbssr.CacheLookupMiss,
			Token:   tok,
		}, nil
	case 2:
		return pbssr.CacheLookupResult{}, fmt.Errorf("%w: unexpected Redis key type", ErrCorruptRecord)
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

	rec, err := decodeRecord(payload, s.maxEntryBytes)
	if err != nil {
		return pbssr.CacheLookupResult{}, err
	}
	return pbssr.CacheLookupResult{
		Outcome: pbssr.CacheLookupHit,
		Record:  rec,
		Token:   tok,
	}, nil
}

func (s *Store) Put(ctx context.Context, namespace, scope, key string, token pbssr.CacheToken, record pbssr.CacheRecord) (pbssr.CachePutOutcome, error) {
	if !validKeySegment(namespace) {
		return pbssr.CachePutStaleToken, fmt.Errorf("%w: invalid namespace", ErrInvalidConfig)
	}
	epoch, nsGen, keyGen, ok := parseToken(token)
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
	res, err := putScript.Run(ctx, s.client, keys, epoch, nsGen, keyGen, payload, strconv.FormatInt(ttlMs, 10)).Int()
	if err != nil {
		return pbssr.CachePutStaleToken, err
	}
	if res == 0 {
		return pbssr.CachePutStaleToken, nil
	}
	return pbssr.CachePutStored, nil
}

func (s *Store) Invalidate(ctx context.Context, namespace, scope, key string) error {
	if !validKeySegment(namespace) {
		return fmt.Errorf("%w: invalid namespace", ErrInvalidConfig)
	}
	keys := []string{
		s.keyGenKey(namespace, key),
		s.entryKey(namespace, scope, key),
	}
	ttlMs := strconv.FormatInt(s.keyGenerationTTL.Milliseconds(), 10)
	return invalidateKeyScript.Run(ctx, s.client, keys, ttlMs).Err()
}

// InvalidatePrefix conservatively bumps the namespace generation counter in O(1)
// to avoid O(N) KEYS/SCAN operations in Redis.
func (s *Store) InvalidatePrefix(ctx context.Context, namespace, scope, prefix string) error {
	if !validKeySegment(namespace) {
		return fmt.Errorf("%w: invalid namespace", ErrInvalidConfig)
	}
	return bumpNamespaceScript.Run(ctx, s.client, []string{s.nsGenKey(namespace)}).Err()
}

func (s *Store) Purge(ctx context.Context, namespace string) error {
	if !validKeySegment(namespace) {
		return fmt.Errorf("%w: invalid namespace", ErrInvalidConfig)
	}
	return bumpNamespaceScript.Run(ctx, s.client, []string{s.nsGenKey(namespace)}).Err()
}
