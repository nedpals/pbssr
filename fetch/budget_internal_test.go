package fetch

import (
	"context"
	"testing"
	"testing/synctest"
)

func TestReadBudgetCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := &runBudget{active: 3, remaining: 1}
		n, err := b.reserveRead(t.Context(), 8)
		if n != 1 || err != nil {
			t.Fatalf("initial read grant %d, %v", n, err)
		}
		if err := b.charge(1); err != ErrFetchBytesExceeded {
			t.Fatalf("spent reserved capacity: %v", err)
		}

		wait := func(ctx context.Context) <-chan error {
			done := make(chan error, 1)
			go func() {
				reserved, err := b.reserveRead(ctx, 8)
				if err == nil {
					if reserved != 1 {
						t.Errorf("read grant %d", reserved)
					}
					err = b.finishRead(reserved, 1)
				}
				done <- err
			}()
			return done
		}
		ctx, cancel := context.WithCancel(t.Context())
		canceled, next := wait(ctx), wait(t.Context())
		synctest.Wait()
		cancel()
		if err := <-canceled; err != context.Canceled {
			t.Fatalf("canceled read: %v", err)
		}
		// A short read must wake the other reader with the unused byte.
		if err := b.finishRead(n, 0); err != nil {
			t.Fatal(err)
		}
		if err := <-next; err != nil {
			t.Fatal(err)
		}
		if b.remaining != 0 || b.reading != 0 {
			t.Fatalf("remaining=%d reading=%d", b.remaining, b.reading)
		}
	})
}
