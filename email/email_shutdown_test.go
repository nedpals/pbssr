package email_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"testing/synctest"

	"github.com/nedpals/playground/pbssr/email"
	"github.com/nedpals/playground/pbssr/runtime"
)

func TestEmailShutdownConcurrentRepeatedAndDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		started := make(chan struct{})
		canceled := make(chan struct{})
		release := make(chan struct{})
		r := email.New(email.Config{
			Runtime: runtime.Config{
				Bundle: runtime.BundleBytes("entry-email.cjs", []byte(`
				globalThis.__PB_EMAIL__ = {
					render() { block(); return { html: "<p>x</p>" }; },
					list() { return [{ name: "x" }]; }
				};`)),
				Modules: []runtime.Module{runtime.ModuleFunc(func(v *runtime.VM) error {
				return v.Goja().Set("block", func() {
					close(started)
					<-v.Context().Done()
					close(canceled)
					<-release
				})
			})}},
		})
		renderDone := make(chan error, 1)
		go func() {
			_, err := r.Render(t.Context(), "x", nil)
			renderDone <- err
		}()
		<-started

		expired, cancel := context.WithCancel(t.Context())
		cancel()
		if err := r.Shutdown(expired); !errors.Is(err, context.Canceled) {
			t.Fatalf("Shutdown(expired) = %v, want context.Canceled", err)
		}
		<-canceled
		close(release)
		if err := <-renderDone; !errors.Is(err, context.Canceled) {
			t.Fatalf("Render = %v, want context.Canceled", err)
		}

		var wg sync.WaitGroup
		errs := make(chan error, 4)
		for i := range 4 {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				if i%2 == 0 {
					errs <- r.Close()
				} else {
					errs <- r.Shutdown(t.Context())
				}
			}(i)
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			if err != nil {
				t.Fatalf("repeated Close/Shutdown: %v", err)
			}
		}
		if _, err := r.Render(t.Context(), "x", nil); !errors.Is(err, email.ErrClosed) {
			t.Fatalf("Render after Shutdown = %v, want ErrClosed", err)
		}
	})
}
