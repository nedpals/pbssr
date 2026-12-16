package pbssr

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dop251/goja"
	"github.com/nedpals/playground/pbssr/runtime"
)

func TestStreamingPositiveDelayTimersAndCancellationCleanup(t *testing.T) {
	var lateCount atomic.Int32
	var canceledMu sync.Mutex
	canceledReason := ""
	canceledCh := make(chan struct{}, 1)

	r := New(Config{
		Runtime: runtime.Config{
			PoolSize:      1,
			MaxConcurrent: 1,
			Modules: []runtime.Module{runtime.ModuleFunc(func(v *runtime.VM) error {
				vm := v.Goja()
				if err := vm.Set("__markLate", func() { lateCount.Add(1) }); err != nil {
					return err
				}
				return vm.Set("__markCanceled", func(call goja.FunctionCall) goja.Value {
					canceledMu.Lock()
					canceledReason = call.Argument(0).String()
					canceledMu.Unlock()
					select {
					case canceledCh <- struct{}{}:
					default:
					}
					return goja.Undefined()
				})
			})},
			Bundle: runtime.BundleBytes("", []byte(`
globalThis.__PB_SSR__ = {
  async fetch(request) {
    const path = new URL(request.url).pathname;
    if (path === '/stream') {
      const enc = new TextEncoder();
      const stream = new ReadableStream({
        start(controller) {
          controller.enqueue(enc.encode('chunk1-'));
          setTimeout(() => {
            controller.enqueue(enc.encode('chunk2'));
            setTimeout(() => {
              controller.enqueue(enc.encode('-chunk3'));
              controller.close();
            }, 5);
          }, 5);
        }
      });
      return new Response(stream, { status: 200 });
    }
    if (path === '/cancel') {
      const enc = new TextEncoder();
      const stream = new ReadableStream({
        start(controller) {
          controller.enqueue(enc.encode('first'));
          setTimeout(() => {
            __markLate();
            controller.enqueue(enc.encode('late'));
            controller.close();
          }, 25);
          setInterval(() => { __markLate(); }, 10);
        },
        cancel(reason) { __markCanceled(String(reason)); }
      });
      return new Response(stream, { status: 200 });
    }
    return new Response('ok', { status: 200 });
  }
};
`)).WithDevReload(),
		},
	})
	defer r.Close()

	status, body, err := fetchText(r, "/stream", FetchOptions{Policy: RenderPolicy{Visibility: Public, Isolation: IsolationAllowPooled}})
	if err != nil || status != http.StatusOK || body != "chunk1-chunk2-chunk3" {
		t.Fatalf("stream = %d %q, %v", status, body, err)
	}

	// A failing streaming writer cancels the ReadableStream and ends the run;
	// pending producer timers must be discarded rather than firing later.
	rw := &failingStreamWriter{header: make(http.Header)}
	err = r.ServeFetch(rw, httptest.NewRequest(http.MethodGet, "/cancel", nil), FetchOptions{Policy: RenderPolicy{Visibility: Public, Isolation: IsolationAllowPooled}})
	if err == nil || !errors.Is(err, errStreamWriterClosed) {
		t.Fatalf("ServeFetch err = %v, want writer error", err)
	}
	select {
	case <-canceledCh:
	case <-time.After(2 * time.Second):
		t.Fatal("stream cancel callback did not run")
	}
	canceledMu.Lock()
	reason := canceledReason
	canceledMu.Unlock()
	if reason == "" {
		t.Fatal("stream cancel reason was empty")
	}
	time.Sleep(60 * time.Millisecond)
	if lateCount.Load() != 0 {
		t.Fatalf("stream producer timers fired %d times after cancellation/run end", lateCount.Load())
	}
}

var errStreamWriterClosed = errors.New("stream writer closed")

type failingStreamWriter struct {
	header http.Header
}

func (w *failingStreamWriter) Header() http.Header       { return w.header }
func (w *failingStreamWriter) WriteHeader(int)           {}
func (w *failingStreamWriter) Write([]byte) (int, error) { return 0, errStreamWriterClosed }
func (w *failingStreamWriter) Flush()                    {}
