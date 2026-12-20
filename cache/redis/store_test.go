package redis

import (
	"errors"
	"testing"
	"time"

	goredis "github.com/redis/go-redis/v9"
)

func TestConfigValidation(t *testing.T) {
	client := goredis.NewUniversalClient(&goredis.UniversalOptions{Addrs: []string{"127.0.0.1:6379"}})
	defer client.Close()

	cases := []struct {
		name string
		cfg  Config
	}{
		{name: "nil_client", cfg: Config{}},
		{name: "negative_max_entry_bytes", cfg: Config{Client: client, MaxEntryBytes: -1}},
		{name: "negative_key_gen_ttl", cfg: Config{Client: client, KeyGenerationTTL: -time.Second}},
		{name: "sub_millisecond_key_gen_ttl", cfg: Config{Client: client, KeyGenerationTTL: 500 * time.Microsecond}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := New(tc.cfg); !errors.Is(err, ErrInvalidConfig) {
				t.Fatalf("New(%s) = %v, want ErrInvalidConfig", tc.name, err)
			}
		})
	}

	store, err := New(Config{Client: client})
	if err != nil {
		t.Fatalf("valid New() = %v", err)
	}
	if store.keyPrefix != defaultKeyPrefix || store.maxEntryBytes != defaultMaxBytes || store.keyGenerationTTL != defaultKeyGenerationTTL {
		t.Fatalf("unexpected defaults: %+v", store)
	}
	if _, err := New(Config{Client: client, KeyGenerationTTL: time.Millisecond}); err != nil {
		t.Fatalf("1ms KeyGenerationTTL = %v, want valid", err)
	}
}
