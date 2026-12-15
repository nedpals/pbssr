package pbssr

import (
	"testing"
	"time"
)

func TestCacheEntryFreshnessTransitions(t *testing.T) {
	base := time.Unix(1_700_000_000, 0)
	withSWR := &cacheEntry{
		freshUntil: base.Add(5 * time.Second),
		staleUntil: base.Add(15 * time.Second),
	}
	withoutSWR := &cacheEntry{
		freshUntil: base.Add(5 * time.Second),
		staleUntil: base.Add(5 * time.Second),
	}

	for _, tc := range []struct {
		name  string
		entry *cacheEntry
		at    time.Time
		want  cacheEntryState
	}{
		{"before fresh boundary", withSWR, base.Add(5*time.Second - time.Nanosecond), cacheEntryFresh},
		{"at fresh boundary is stale", withSWR, base.Add(5 * time.Second), cacheEntryStale},
		{"inside stale window", withSWR, base.Add(15*time.Second - time.Nanosecond), cacheEntryStale},
		{"at stale boundary is expired", withSWR, base.Add(15 * time.Second), cacheEntryExpired},
		{"after stale window", withSWR, base.Add(20 * time.Second), cacheEntryExpired},
		{"SWR disabled at TTL is expired", withoutSWR, base.Add(5 * time.Second), cacheEntryExpired},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.entry.stateAt(tc.at); got != tc.want {
				t.Fatalf("stateAt(%v) = %v, want %v", tc.at.Sub(base), got, tc.want)
			}
		})
	}
}
