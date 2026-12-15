package fetchtest

import (
	"context"
	"sync"
)

// Barrier coordinates deterministic request arrival, controlled release, and
// cancellation observation between HTTP handler/transport goroutines and test
// goroutines without time.Sleep.
type Barrier struct {
	mu       sync.Mutex
	released bool
	permits  int
	arrivals int
	inFlight int
	canceled int
	changed  chan struct{}
}

// NewBarrier creates a closed Barrier that holds matching requests until
// Release or ReleaseOne is called, or until the request context is canceled.
func NewBarrier() *Barrier {
	return &Barrier{
		changed: make(chan struct{}),
	}
}

func (b *Barrier) notifyLocked() {
	close(b.changed)
	b.changed = make(chan struct{})
}

// Wait records a request arrival and blocks until the barrier is released, a
// single-request permit is granted via ReleaseOne, or ctx is canceled.
func (b *Barrier) Wait(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	b.mu.Lock()
	b.arrivals++
	b.inFlight++
	b.notifyLocked()
	for {
		if b.released {
			b.inFlight--
			b.notifyLocked()
			b.mu.Unlock()
			return nil
		}
		if b.permits > 0 {
			b.permits--
			b.inFlight--
			b.notifyLocked()
			b.mu.Unlock()
			return nil
		}
		if err := ctx.Err(); err != nil {
			b.inFlight--
			b.canceled++
			b.notifyLocked()
			b.mu.Unlock()
			return err
		}
		ch := b.changed
		b.mu.Unlock()

		select {
		case <-ch:
			b.mu.Lock()
		case <-ctx.Done():
			b.mu.Lock()
			b.inFlight--
			b.canceled++
			b.notifyLocked()
			b.mu.Unlock()
			return ctx.Err()
		}
	}
}

// Release unblocks all currently waiting and future requests on the barrier.
// Safe to call multiple times or concurrently.
func (b *Barrier) Release() {
	b.mu.Lock()
	if !b.released {
		b.released = true
		b.notifyLocked()
	}
	b.mu.Unlock()
}

// ReleaseOne grants one waiting (or future) request permission to proceed
// through the barrier without opening it for other requests.
func (b *Barrier) ReleaseOne() {
	b.mu.Lock()
	b.permits++
	b.notifyLocked()
	b.mu.Unlock()
}

// WaitStarted blocks until at least one request has entered the barrier or ctx
// is canceled.
func (b *Barrier) WaitStarted(ctx context.Context) error {
	return b.WaitArrivals(ctx, 1)
}

// WaitArrivals blocks until at least n total requests have entered the barrier
// or ctx is canceled.
func (b *Barrier) WaitArrivals(ctx context.Context, n int) error {
	return b.waitFor(ctx, func() bool { return b.arrivals >= n })
}

// WaitInFlight blocks until at least n requests are simultaneously blocked
// inside the barrier or ctx is canceled.
func (b *Barrier) WaitInFlight(ctx context.Context, n int) error {
	return b.waitFor(ctx, func() bool { return b.inFlight >= n })
}

// WaitCanceled blocks until at least one blocked request has observed context
// cancellation or ctx is canceled.
func (b *Barrier) WaitCanceled(ctx context.Context) error {
	return b.WaitCanceledCount(ctx, 1)
}

// WaitCanceledCount blocks until at least n blocked requests have observed
// context cancellation or ctx is canceled.
func (b *Barrier) WaitCanceledCount(ctx context.Context, n int) error {
	return b.waitFor(ctx, func() bool { return b.canceled >= n })
}

func (b *Barrier) waitFor(ctx context.Context, cond func() bool) error {
	if ctx == nil {
		ctx = context.Background()
	}
	b.mu.Lock()
	for !cond() {
		if err := ctx.Err(); err != nil {
			b.mu.Unlock()
			return err
		}
		ch := b.changed
		b.mu.Unlock()
		select {
		case <-ch:
			b.mu.Lock()
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	b.mu.Unlock()
	return nil
}

// Arrivals returns the total number of requests that have entered the barrier.
func (b *Barrier) Arrivals() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.arrivals
}

// InFlight returns the number of requests currently waiting inside the barrier.
func (b *Barrier) InFlight() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.inFlight
}

// Canceled returns the number of requests that exited the barrier due to
// request context cancellation.
func (b *Barrier) Canceled() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.canceled
}
