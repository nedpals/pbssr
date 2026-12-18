package pbssr

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/dop251/goja"
	"github.com/nedpals/playground/pbssr/fetch"
	"github.com/nedpals/playground/pbssr/runtime"
)

func TestServeFetchChunkCoalescing(t *testing.T) {
	const chunks = 100
	const chunkSize = 1024
	r := New(Config{
		Runtime: runtime.Config{
			Bundle: runtime.BundleBytes("", []byte(`
globalThis.__PB_SSR__ = {
  async fetch() {
    let index = 0;
    const stream = new ReadableStream({
      pull(controller) {
        if (index === 100) {
          controller.close();
          return;
        }
        const chunk = new Uint8Array(1024);
        chunk.fill(65 + (index % 26));
        index++;
        controller.enqueue(chunk);
      }
    }, { highWaterMark: 0 });
    return new Response(stream, { headers: { 'content-type': 'text/plain; charset=utf-8' } });
  }
};`)).WithDevReload(),
			RenderTimeout: 5 * time.Second,
		},
	})
	defer r.Close()

	var flushTotals []int
	rw := newRecordingResponseWriter(func(total string, _ int) {
		flushTotals = append(flushTotals, len(total))
	})
	if err := r.ServeFetch(rw, httptest.NewRequest(http.MethodGet, "/", nil), FetchOptions{}); err != nil {
		t.Fatalf("ServeFetch: %v", err)
	}

	var want strings.Builder
	for i := 0; i < chunks; i++ {
		want.WriteString(strings.Repeat(string(rune('A'+i%26)), chunkSize))
	}
	rw.mu.Lock()
	body := rw.buf.String()
	flushes := rw.flushes
	rw.mu.Unlock()
	if body != want.String() {
		t.Fatalf("body mismatch: got %d bytes, want %d bytes", len(body), want.Len())
	}
	if flushes != 8 {
		t.Fatalf("flushes = %d, want 8 (first chunk + 6 threshold flushes + final flush)", flushes)
	}
	if len(flushTotals) != 8 {
		t.Fatalf("flush totals = %v", flushTotals)
	}
	if flushTotals[0] != chunkSize {
		t.Fatalf("first flush bytes = %d, want %d", flushTotals[0], chunkSize)
	}
	if flushTotals[1] != (1+16)*chunkSize {
		t.Fatalf("second flush total = %d, want %d", flushTotals[1], (1+16)*chunkSize)
	}
	if flushTotals[len(flushTotals)-1] != chunks*chunkSize {
		t.Fatalf("final flush total = %d, want %d", flushTotals[len(flushTotals)-1], chunks*chunkSize)
	}
}

func TestServeFetchFlushesBufferedChunksBeforePendingPromise(t *testing.T) {
	gateEntered := make(chan struct{})
	gateRelease := make(chan struct{})

	r := New(Config{
		Runtime: runtime.Config{
			Bundle: runtime.BundleBytes("", []byte(`
globalThis.__PB_SSR__ = {
  async fetch() {
    const enc = new TextEncoder();
    const stream = new ReadableStream({
      async start(controller) {
        controller.enqueue(enc.encode('shell-'));
        controller.enqueue(enc.encode('coalesced-1'));
        controller.enqueue(enc.encode('coalesced-2'));
        const res = await globalThis.fetch('/gate');
        controller.enqueue(enc.encode(await res.text()));
        controller.close();
      }
    });
    return new Response(stream, { headers: { 'content-type': 'text/plain; charset=utf-8' } });
  }
};`)).WithDevReload(),
			RenderTimeout: 2 * time.Second,
		},
		Fetch: fetch.Config{
			AllowFetch: allowFixtureRoutes("GET /gate"),
			Handler: http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if req.URL.Path == "/gate" {
					close(gateEntered)
					select {
					case <-gateRelease:
						_, _ = io.WriteString(w, "resolved")
					case <-req.Context().Done():
						http.Error(w, "canceled", http.StatusRequestTimeout)
					}
				}
			}),
		},
	})
	defer r.Close()

	flushed := make(chan string, 8)
	rw := newRecordingResponseWriter(func(total string, _ int) {
		flushed <- total
	})
	serveErr := make(chan error, 1)
	go func() {
		serveErr <- r.ServeFetch(rw, httptest.NewRequest(http.MethodGet, "/", nil), FetchOptions{})
	}()

	expectFlush := func(want string) {
		t.Helper()
		select {
		case got := <-flushed:
			if got != want {
				t.Fatalf("flushed body = %q, want %q", got, want)
			}
		case <-time.After(time.Second):
			t.Fatalf("timed out waiting for flush %q", want)
		}
	}

	// The initial shell chunk flushes immediately.
	expectFlush("shell-")
	// The two buffered chunks flush before awaiting the pending /gate promise,
	// while /gate is still blocked.
	expectFlush("shell-coalesced-1coalesced-2")

	select {
	case <-gateEntered:
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for /gate subrequest")
	}
	close(gateRelease)

	select {
	case err := <-serveErr:
		if err != nil {
			t.Fatalf("ServeFetch: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for ServeFetch to finish")
	}
	expectFlush("shell-coalesced-1coalesced-2resolved")

	rw.mu.Lock()
	body := rw.buf.String()
	flushes := rw.flushes
	rw.mu.Unlock()
	if body != "shell-coalesced-1coalesced-2resolved" {
		t.Fatalf("final body = %q", body)
	}
	if flushes != 3 {
		t.Fatalf("flushes = %d, want 3", flushes)
	}
}

func TestServeFetchCoalescedStreamLimitsAndErrors(t *testing.T) {
	t.Run("body limit flushes buffered bytes and cancels", func(t *testing.T) {
		var cancels int
		r := New(Config{
			Runtime: runtime.Config{
				Bundle: runtime.BundleBytes("", []byte(`
globalThis.__PB_SSR__ = {
  async fetch() {
    const unit = new Uint8Array(1024).fill(65);
    const stream = new ReadableStream({
      pull(controller) { controller.enqueue(unit); },
      cancel() { markCancel(); }
    }, { highWaterMark: 0 });
    return new Response(stream, { headers: { 'content-type': 'text/plain; charset=utf-8' } });
  }
};`)).WithDevReload(),
				OnInitVM: func(vm *goja.Runtime) error {
					return vm.Set("markCancel", func() { cancels++ })
				},
				RenderTimeout: 2 * time.Second,
			},
			MaxResponseBodyBytes: 6 * 1024,
		})
		defer r.Close()

		var flushTotals []int
		rw := newRecordingResponseWriter(func(total string, _ int) {
			flushTotals = append(flushTotals, len(total))
		})
		err := r.ServeFetch(rw, httptest.NewRequest(http.MethodGet, "/", nil), FetchOptions{})
		if !errors.Is(err, ErrResponseBodyTooLarge) {
			t.Fatalf("ServeFetch error = %v, want ErrResponseBodyTooLarge", err)
		}
		rw.mu.Lock()
		body := rw.buf.String()
		flushes := rw.flushes
		rw.mu.Unlock()
		if body != strings.Repeat("A", 6*1024) {
			t.Fatalf("body = %d bytes, want %d bytes", len(body), 6*1024)
		}
		if flushes != 2 || len(flushTotals) != 2 || flushTotals[0] != 1024 || flushTotals[1] != 6*1024 {
			t.Fatalf("flushes = %d, totals = %v; want 2 flushes [1024 6144]", flushes, flushTotals)
		}
		if cancels != 1 {
			t.Fatalf("cancels = %d, want 1", cancels)
		}
	})

	t.Run("mid-stream error flushes buffered bytes", func(t *testing.T) {
		var pulls int
		r := New(Config{
			Runtime: runtime.Config{
				Bundle: runtime.BundleBytes("", []byte(`
globalThis.__PB_SSR__ = {
  async fetch() {
    const enc = new TextEncoder();
    let pulls = 0;
    const stream = new ReadableStream({
      pull(controller) {
        markPull();
        pulls++;
        if (pulls === 1) {
          controller.enqueue(enc.encode('shell-'));
          return;
        }
        if (pulls <= 4) {
          controller.enqueue(enc.encode('chunk-' + pulls + ';'));
          return;
        }
        controller.error(new Error('fixture mid-stream failure'));
      }
    }, { highWaterMark: 0 });
    return new Response(stream, { headers: { 'content-type': 'text/plain; charset=utf-8' } });
  }
};`)).WithDevReload(),
				OnInitVM: func(vm *goja.Runtime) error {
					return vm.Set("markPull", func() { pulls++ })
				},
				RenderTimeout: 2 * time.Second,
			},
		})
		defer r.Close()

		var flushTotals []int
		rw := newRecordingResponseWriter(func(total string, _ int) {
			flushTotals = append(flushTotals, len(total))
		})
		err := r.ServeFetch(rw, httptest.NewRequest(http.MethodGet, "/", nil), FetchOptions{})
		if err == nil || !strings.Contains(err.Error(), "fixture mid-stream failure") {
			t.Fatalf("ServeFetch error = %v, want fixture mid-stream failure", err)
		}
		rw.mu.Lock()
		body := rw.buf.String()
		flushes := rw.flushes
		rw.mu.Unlock()
		const want = "shell-chunk-2;chunk-3;chunk-4;"
		if body != want {
			t.Fatalf("body = %q, want %q", body, want)
		}
		wantTotals := []int{len("shell-"), len(want)}
		if flushes != 2 || len(flushTotals) != 2 || flushTotals[0] != wantTotals[0] || flushTotals[1] != wantTotals[1] {
			t.Fatalf("flushes = %d, totals = %v; want 2 flushes %v", flushes, flushTotals, wantTotals)
		}
		if pulls != 5 {
			t.Fatalf("pulls = %d, want 5", pulls)
		}
	})
}
