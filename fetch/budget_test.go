package fetch_test

import (
	"bytes"
	"context"
	"io"
	"math"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/dop251/goja"
	"github.com/nedpals/playground/pbssr/fetch"
	"github.com/nedpals/playground/pbssr/runtime"
)

func TestBufferedRequestLimit(t *testing.T) {
	rt := newTestRuntime(t, `
		globalThis.__PB_SSR__ = {
		  async run() {
		    const fd = new FormData();
		    fd.append("name", "a");
		    const bodies = ["éé", new Uint8Array(4), new ArrayBuffer(4), new Blob(["abcd"]), new URLSearchParams("x=12"), fd];
		    for (const body of bodies) {
		      const opts = {method: "POST", body};
		      for (const send of [() => fetch("/echo", opts), () => fetch(new Request("/echo", opts))]) {
		        try { await send(); return "accepted " + String(body); }
		        catch (e) { if (!(e instanceof TypeError) || !e.message.includes("request body too large")) throw e; }
		      }
		    }
		    return (await fetch("/echo", {method:"POST", body:"éa"})).text();
		  }
		};`, fetch.Config{
		MaxRequestBodyBytes: 3, AllowFetch: allowFixtureRoutes("POST /echo"),
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.Copy(w, r.Body) }),
	})
	if got, err := runtime.Call[string](rt, t.Context(), "run"); err != nil || got != "éa" {
		t.Fatalf("got %q, %v", got, err)
	}
}

func TestStreamBudget(t *testing.T) {
	rt := newTestRuntime(t, `
		globalThis.__PB_SSR__ = {
		  async run(asRequest) {
		    let canceled = 0;
		    const body = new ReadableStream({
		      start(c) { c.enqueue("é"); c.enqueue(new Uint8Array(2)); },
		      cancel() { canceled++; return new Promise(() => {}); }
		    });
		    const opts = {method:"POST",body};
		    const request = new Request("/echo", opts);
		    const send = asRequest ? fetch(request) : fetch("/echo", opts);
		    const message = await send.catch(e => e.message);
		    if (canceled !== 1 || body.locked || (asRequest && !request.bodyUsed)) throw Error("reader cleanup");
		    // The first two bytes remain charged after rejection.
		    const next = await fetch("/echo",{method:"POST",body:"xy"}).catch(e => e.message);
		    const last = await fetch("/echo",{method:"POST",body:"z"});
		    return [message,next,last.status].join("|");
		  }
		};`, fetch.Config{MaxTotalFetchBytes: 3, MaxConcurrentFetches: 1, AllowFetch: allowFixtureRoutes("POST /echo"),
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })})
	for _, asRequest := range []bool{false, true} {
		got, err := runtime.Call[string](rt, t.Context(), "run", asRequest)
		if err != nil || strings.Count(got, fetch.ErrFetchBytesExceeded.Error()) != 2 || !strings.HasSuffix(got, "|204") {
			t.Fatalf("got %q, %v", got, err)
		}
	}
}

func TestFetchAdmissionBeforeStreamRead(t *testing.T) {
	rt := newTestRuntime(t, `
		globalThis.__PB_SSR__ = {
		  async run() {
		    let canceled = 0;
		    const ac = new AbortController();
		    const pending = Array.from({length:4}, () => fetch("/upload", {
		      method:"POST", signal:ac.signal, body:new ReadableStream({cancel(){canceled++;}})
		    }).catch(e => e));
		    const rejected = new ReadableStream();
		    const send = () => fetch("/upload",{method:"POST", body:rejected}).catch(e => e.message);
		    const fifth = await send();
		    for (let n=6; n<=32; n++) await send();
		    const last = await send();
		    ac.abort();
		    await Promise.all(pending);
		    return [fifth,last,canceled,rejected.locked].join("|");
		  }
		};`, fetch.Config{})
	got, err := runtime.Call[string](rt, t.Context(), "run")
	if err != nil || got != "fetch: "+fetch.ErrFetchConcurrency.Error()+"|fetch: "+fetch.ErrFetchLimitExceeded.Error()+"|4|false" {
		t.Fatalf("got %q, %v", got, err)
	}
}

func TestFetchWorkerRetention(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	rt := newTestRuntime(t, `
		globalThis.__PB_SSR__ = {
		  async run(first) {
		    if (first) {
		      const ac = new AbortController();
		      const pending = fetch("/busy",{signal:ac.signal}).catch(e=>e);
		      waitForHandler();
		      ac.abort();
		      await pending;
		    }
		    return Promise.all([fetch("/other").catch(e=>e.message), fetch("/other").catch(e=>e.message)]);
		  }
		};`, fetch.Config{MaxConcurrentFetches: 1, AllowFetch: allowFixtureRoutes("GET /busy"),
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			close(started)
			<-r.Context().Done()
			<-release
		})}, runtime.Config{MaxAsyncWorkers: 1, Execution: runtime.PoolConfig{MaxIdle: 1}, OnInitVM: func(vm *goja.Runtime) error {
		return vm.Set("waitForHandler", func() {
			select {
			case <-started:
			case <-t.Context().Done():
			}
		})
	}})
	defer close(release)
	for _, first := range []bool{true, false} {
		want := fetch.ErrFetchConcurrency
		if !first {
			want = runtime.ErrAsyncWorkerLimit
		}
		got, err := runtime.Call[[]string](rt, t.Context(), "run", first)
		if err != nil || len(got) != 2 || got[0] != "fetch: "+want.Error() || got[1] != got[0] {
			t.Fatalf("got %v, %v", got, err)
		}
	}
}

func TestConcurrentHandlerBudget(t *testing.T) {
	var arrived sync.WaitGroup
	arrived.Add(2)
	var written atomic.Int32
	rt := newTestRuntime(t, `
		globalThis.__PB_SSR__ = { async run() {
		  const send = () => fetch("/data").then(res=>res.text(), e=>e.message);
		  return (await Promise.all([send(),send()])).sort().join("|");
		}};`, fetch.Config{MaxTotalFetchBytes: 6, AllowFetch: allowFixtureRoutes("GET /data"),
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n, err := io.WriteString(w, "ab")
			if n != 2 || err != nil {
				t.Errorf("initial write %d, %v", n, err)
			}
			written.Add(int32(n))
			arrived.Done()
			arrived.Wait()
			n, err = w.Write([]byte("cd"))
			written.Add(int32(n))
			if err != nil {
				if err != fetch.ErrFetchBytesExceeded || r.Context().Err() != context.Canceled {
					t.Errorf("write %v, ctx %v", err, r.Context().Err())
				}
				if n, err := io.WriteString(w, "x"); n != 0 || err != fetch.ErrFetchBytesExceeded {
					t.Errorf("retry %d, %v", n, err)
				}
			}
		})})
	got, err := runtime.Call[string](rt, t.Context(), "run")
	if err != nil || got != "abcd|"+fetch.ErrFetchBytesExceeded.Error() || written.Load() != 6 {
		t.Fatalf("got %q, %v, written %d", got, err, written.Load())
	}
}

type observedBody struct {
	io.Reader
	read    int
	closed  bool
	onClose func()
}

func (b *observedBody) Read(p []byte) (int, error) {
	n, err := b.Reader.Read(p)
	b.read += n
	return n, err
}
func (b *observedBody) Close() error {
	b.closed = true
	if b.onClose != nil {
		b.onClose()
	}
	return nil
}

func TestRedirectBodyBudget(t *testing.T) {
	// Initial POST (2), redirect response (1), replay (2), outbound response (3).
	for _, tc := range []struct {
		name              string
		total             int64
		perResponse, read int
		want              string
	}{
		{"exact", 8, 3, 3, "xyz"},
		{"replay", 4, 3, 0, fetch.ErrFetchBytesExceeded.Error()},
		{"aggregate", 6, 3, 2, fetch.ErrFetchBytesExceeded.Error()},
		{"response", 8, 1, 2, "buffer limit"},
		{"max", math.MaxInt64, math.MaxInt, 3, "xyz"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := &observedBody{Reader: strings.NewReader("xyz")}
			rt := newTestRuntime(t, `
				globalThis.__PB_SSR__ = { async run() {
				  return fetch("/start",{method:"POST",body:"ab"}).then(r=>r.text(),e=>e.message);
				}};`, fetch.Config{MaxFetchCount: 1, MaxTotalFetchBytes: tc.total, MaxFetchResponseBytes: tc.perResponse,
				AllowFetch: allowFixtureRoutes("POST /start"),
				Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("Location", "https://example.test/end")
					w.WriteHeader(http.StatusTemporaryRedirect)
					io.WriteString(w, "a")
				}),
				AllowOutboundFetch: func(r *http.Request) bool { return r.URL.Host == "example.test" && r.Method == "POST" },
				Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
					body.onClose = func() {
						if tc.read == 2 && r.Context().Err() != context.Canceled {
							t.Error("overflow must cancel before closing body")
						}
					}
					return &http.Response{StatusCode: 200, Body: body}, nil
				}),
			})
			got, err := runtime.Call[string](rt, t.Context(), "run")
			if err != nil || !strings.Contains(got, tc.want) || body.read != tc.read || body.closed != (tc.read > 0) {
				t.Fatalf("got %q, %v, body %+v", got, err, body)
			}
		})
	}
}

type barrierReader struct {
	first sync.Once
	both  *sync.WaitGroup
	src   io.Reader
}

func (r *barrierReader) Read(p []byte) (int, error) {
	r.first.Do(func() {
		r.both.Done()
		r.both.Wait()
	})
	return r.src.Read(p)
}

func TestConcurrentOutboundBudget(t *testing.T) {
	for _, limit := range []int64{6, 8} {
		// Both workers must enter Read. Each has four bytes, so six bytes
		// can complete at most one response regardless of read ordering.
		var ready, reading sync.WaitGroup
		ready.Add(2)
		reading.Add(2)
		bodies := make([]observedBody, 2)
		for i := range bodies {
			bodies[i].Reader = &barrierReader{both: &reading, src: strings.NewReader("abcd")}
		}
		rt := newTestRuntime(t, `
			globalThis.__PB_SSR__ = { async run() {
			  const send = i => fetch("https://example.test/"+i).then(r=>r.text(), e=>e.message);
			  return Promise.all([send(0),send(1)]);
			}};`, fetch.Config{
			MaxTotalFetchBytes: limit,
			AllowOutboundFetch: func(r *http.Request) bool { return r.URL.Host == "example.test" && r.Method == "GET" },
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				ready.Done()
				ready.Wait()
				return &http.Response{StatusCode: 200, Body: &bodies[r.URL.Path[1]-'0']}, nil
			}),
		})
		got, err := runtime.Call[[]string](rt, t.Context(), "run")
		if err != nil {
			t.Fatal(err)
		}
		var accepted, probes, read int
		for i, result := range got {
			if !bodies[i].closed {
				t.Fatal("open body")
			}
			read += bodies[i].read
			switch result {
			case "abcd":
				accepted += 4
			case fetch.ErrFetchBytesExceeded.Error():
				probes++
			default:
				t.Fatalf("unexpected %q", result)
			}
		}
		if accepted > int(limit) || read != int(limit)+probes || limit == 8 && probes != 0 {
			t.Fatalf("limit %d, read %d, probes %d, got %v", limit, read, probes, got)
		}
	}
}

func TestStreamBudgetRunEnd(t *testing.T) {
	rt := newTestRuntime(t, `
		let canceled = false, settled = false, body;
		globalThis.__PB_SSR__ = { run() {
		  if (body) return canceled && !body.locked && !settled;
		  body = new ReadableStream({cancel() { canceled = true; }});
		  fetch("/upload",{method:"POST",body}).finally(() => { settled = true; });
		  return true;
		}};`, fetch.Config{}, runtime.Config{Execution: runtime.PoolConfig{MaxIdle: 1}})
	for range 2 {
		if ok, err := runtime.CallWithOptions[bool](rt, t.Context(), runtime.CallOptions{}, "run"); !ok || err != nil {
			t.Fatalf("cleanup: %t %v", ok, err)
		}
	}
	if rt.Stats().VMCreations != 1 {
		t.Fatal("expected pooled reuse")
	}
}

func TestDefaultAggregateBudgetRejectsFifthLargeResponse(t *testing.T) {
	const responseBytes = 7 << 20
	large := bytes.Repeat([]byte("x"), responseBytes)
	rt := newTestRuntime(t, `
		globalThis.__PB_SSR__ = { async run() {
		  const results = [];
		  for (let i = 0; i < 5; i++) {
		    try {
		      const response = await fetch("/large");
		      results.push("ok:" + response.status);
		    } catch (e) {
		      results.push(e.message);
		    }
		  }
		  return results;
		}};`, fetch.Config{
		AllowFetch: allowFixtureRoutes("GET /large"),
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write(large)
		}),
	})
	got, err := runtime.Call[[]string](rt, t.Context(), "run")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 5 {
		t.Fatalf("got %d results: %v", len(got), got)
	}
	for i := 0; i < 4; i++ {
		if got[i] != "ok:200" {
			t.Fatalf("response %d = %q, want ok:200 (results=%v)", i, got[i], got)
		}
	}
	if !strings.Contains(got[4], fetch.ErrFetchBytesExceeded.Error()) {
		t.Fatalf("fifth response = %q, want %q", got[4], fetch.ErrFetchBytesExceeded)
	}
}
