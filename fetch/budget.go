package fetch

import (
	"context"
	"sync"
)

// Each run owns a distinct budget. Canceled workers may still reference it
// after the VM has been returned to the pool.
type runBudget struct {
	mu                 sync.Mutex
	calls, active      int
	remaining, reading int64
	wake               chan struct{}
}

func (b *runBudget) admit(cfg Config) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if cfg.MaxFetchCount > 0 {
		if b.calls >= cfg.MaxFetchCount {
			return ErrFetchLimitExceeded
		}
		b.calls++
	}
	if cfg.MaxConcurrentFetches > 0 && b.active >= cfg.MaxConcurrentFetches {
		return ErrFetchConcurrency
	}
	b.active++
	return nil
}

func (b *runBudget) release() {
	b.mu.Lock()
	b.active--
	b.mu.Unlock()
}

func (b *runBudget) charge(n int) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.remaining < 0 {
		return nil
	}
	// Synchronous writers cannot wait for transport reads on the VM owner.
	if int64(n) > b.remaining-b.reading {
		return ErrFetchBytesExceeded
	}
	b.remaining -= int64(n)
	return nil
}

// reserveRead bounds the combined read buffers offered to concurrent
// transports. Never hold the ledger lock during I/O. If a short read may
// return capacity, wait for it rather than reporting a premature overflow.
func (b *runBudget) reserveRead(ctx context.Context, size int) (int, error) {
	for {
		b.mu.Lock()
		if b.remaining < 0 {
			b.mu.Unlock()
			return size, nil
		}
		if b.remaining == 0 {
			b.mu.Unlock()
			return 0, nil
		}
		available := b.remaining - b.reading
		if available > 0 {
			// Leave room for other active calls even with a small budget.
			n := int(min(int64(size), max(1, available/int64(max(1, b.active)))))
			b.reading += int64(n)
			b.mu.Unlock()
			return n, nil
		}
		if b.wake == nil {
			b.wake = make(chan struct{})
		}
		wake := b.wake
		b.mu.Unlock()
		select {
		case <-ctx.Done():
			return 0, ctx.Err()
		case <-wake:
		}
	}
}

func (b *runBudget) finishRead(reserved, n int) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.remaining < 0 {
		return nil
	}
	b.reading -= int64(reserved)
	if b.wake != nil {
		close(b.wake)
		b.wake = nil
	}
	// Only an EOF probe can return more than the reservation.
	if n > reserved {
		return ErrFetchBytesExceeded
	}
	b.remaining -= int64(n)
	return nil
}
