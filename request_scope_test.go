package pbssr

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dop251/goja"
	"github.com/nedpals/playground/pbssr/asynccontext"
	"github.com/nedpals/playground/pbssr/fetch"
	"github.com/nedpals/playground/pbssr/runtime"
)

// scopeProbe records real-VM identity and run generations through lifecycle
// hooks. It is test instrumentation only; the application bundle never calls a
// reset helper or pbssr.useState.
type scopeProbe struct {
	nextVM   atomic.Int64
	created  atomic.Int64
	disposed atomic.Int64

	mu        sync.Mutex
	vmIDs     []int64
	runs      map[int64]int
	streamLog []string
}

func newScopeProbe() *scopeProbe {
	return &scopeProbe{runs: make(map[int64]int)}
}

func (p *scopeProbe) module() runtime.Module {
	return runtime.ModuleFunc(func(v *runtime.VM) error {
		id := p.nextVM.Add(1)
		p.created.Add(1)
		p.mu.Lock()
		p.vmIDs = append(p.vmIDs, id)
		p.mu.Unlock()

		var runGen int
		v.OnRunStart(func(context.Context) error {
			runGen++
			p.mu.Lock()
			p.runs[id] = runGen
			p.mu.Unlock()
			return nil
		})
		v.OnDispose(func() { p.disposed.Add(1) })

		vm := v.Goja()
		if err := vm.Set("__scopeInfo", func() goja.Value {
			obj := vm.NewObject()
			_ = obj.Set("vm", id)
			_ = obj.Set("run", runGen)
			return obj
		}); err != nil {
			return err
		}
		if err := vm.Set("__recordStream", func(call goja.FunctionCall) goja.Value {
			entry := call.Argument(0).String() + ":" + call.Argument(1).String()
			p.mu.Lock()
			p.streamLog = append(p.streamLog, entry)
			p.mu.Unlock()
			return goja.Undefined()
		}); err != nil {
			return err
		}
		return vm.Set("__hostDispatch", func(call goja.FunctionCall) goja.Value {
			tag := call.Argument(0).String()
			promise, resolve, reject := vm.NewPromise()
			_, err := v.TryDispatchAsync(func(ctx context.Context) func() {
				return func() {
					_ = resolve(tag + ":ok")
				}
			})
			if err != nil {
				_ = reject(vm.NewGoError(err))
			}
			return vm.ToValue(promise)
		})
	})
}

func (p *scopeProbe) info(id int64) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.runs[id]
}

func (p *scopeProbe) streamEntries() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.streamLog...)
}

const requestScopeBundle = `
function createStore(initial) {
  let state = { count: 0, seed: initial.seed == null ? null : initial.seed };
  return {
    get(key) { return state[key]; },
    set(key, value) { state[key] = value; },
    snapshot() { return { count: state.count, seed: state.seed }; },
  };
}
function createRouter(store, initial) {
  return {
    path: initial.path || "/",
    role: initial.role || "anonymous",
    read() { return this.path + "|" + this.role + "|" + store.get("seed"); },
  };
}
function createQueryClient() {
  const cache = new Map();
  return {
    set(key, value) { cache.set(key, value); },
    get(key) { return cache.get(key); },
    has(key) { return cache.has(key); },
  };
}
function createApp(initial) {
  const store = createStore(initial);
  const router = createRouter(store, initial);
  const query = createQueryClient();
  return { store, router, query };
}

// Module-scope safe definitions above are immutable function definitions.
// The diagnostic references below are only for proving fresh app objects.
let diagnosticPreviousStore = null;
let diagnosticPreviousQuery = null;

globalThis.__PB_SSR__ = {
  async fetch(request, context) {
    const app = createApp(context);
    const freshStore = app.store !== diagnosticPreviousStore;
    const freshQuery = app.query !== diagnosticPreviousQuery;
    diagnosticPreviousStore = app.store;
    diagnosticPreviousQuery = app.query;

    const before = app.store.get("count");
    app.store.set("count", before + 1);
    app.query.set("request", context.seed);

    const url = new URL(request.url);
    const bodyText = request.method === "POST" ? await request.text() : "";
    const info = __scopeInfo();
    const result = {
      vm: info.vm,
      run: info.run,
      seed: context.seed,
      path: context.path,
      route: app.router.read(),
      countBefore: before,
      countAfter: app.store.get("count"),
      query: app.query.get("request"),
      freshStore,
      freshQuery,
      method: request.method,
      visibleHeader: request.headers.get("X-Visible"),
      hostOnlyHeader: request.headers.has("X-Host-Only") ? "leaked" : "hidden",
      requestURL: url.pathname + url.search,
      body: bodyText,
    };
    if (url.pathname === "/reject") {
      return Promise.reject(new Error("fixture rejected promise"));
    }
    if (url.pathname === "/timeout") {
      await new Promise((resolve) => setTimeout(() => {
        __markLate("timeout-timer");
        resolve(true);
      }, 1000));
    }
    if (url.pathname === "/overflow-timers") {
      setTimeout(() => __markLate("t1"), 1000);
      setTimeout(() => __markLate("t2"), 1000);
      setTimeout(() => __markLate("t3"), 1000);
    }
    if (url.pathname === "/host-async") {
      result.host = await __hostDispatch(context.seed);
    }
    return new Response(JSON.stringify(result), {
      status: 200,
      headers: {
        "content-type": "application/json",
        "cache-control": "public, max-age=60",
      },
    });
  },
};
`

func newScopeMarkModule(marker *atomic.Int32) runtime.Module {
	return runtime.ModuleFunc(func(v *runtime.VM) error {
		return v.Goja().Set("__markLate", func(call goja.FunctionCall) goja.Value {
			marker.Add(1)
			return goja.Undefined()
		})
	})
}

func newRequestScopeRenderer(t *testing.T, bundle string, probe *scopeProbe, marker *atomic.Int32, mutate func(*Config)) *Renderer {
	t.Helper()
	cfg := Config{
		Runtime: runtime.Config{
			Bundle:   runtime.BundleBytes("", []byte(bundle)).WithDevReload(),
			PoolSize: 1,
		},
	}
	if probe != nil {
		cfg.Runtime.Modules = append(cfg.Runtime.Modules, probe.module())
	}
	if marker != nil {
		cfg.Runtime.Modules = append(cfg.Runtime.Modules, newScopeMarkModule(marker))
	}
	if mutate != nil {
		mutate(&cfg)
	}
	r := New(cfg)
	t.Cleanup(func() { _ = r.Close() })
	return r
}

type scopedResult struct {
	VM            int64  `json:"vm"`
	Run           int64  `json:"run"`
	Seed          string `json:"seed"`
	Path          string `json:"path"`
	Route         string `json:"route"`
	CountBefore   int    `json:"countBefore"`
	CountAfter    int    `json:"countAfter"`
	Query         string `json:"query"`
	FreshStore    bool   `json:"freshStore"`
	FreshQuery    bool   `json:"freshQuery"`
	Method        string `json:"method"`
	VisibleHeader string `json:"visibleHeader"`
	HostOnly      string `json:"hostOnlyHeader"`
	RequestURL    string `json:"requestURL"`
	Body          string `json:"body"`
	Host          string `json:"host"`
}

func decodeScopedResult(t *testing.T, body string) scopedResult {
	t.Helper()
	var out scopedResult
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatalf("decode scoped result %q: %v", body, err)
	}
	return out
}

func normalizedScopedResult(v scopedResult) scopedResult {
	v.VM = 0
	v.Run = 0
	return v
}

func scopedFetch(t *testing.T, r *Renderer, method, target, body string, headers http.Header, opts FetchOptions) (int, scopedResult, error) {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, target, reader)
	for k, values := range headers {
		for _, value := range values {
			req.Header.Add(k, value)
		}
	}
	res, err := r.Fetch(req, opts)
	if err != nil {
		return 0, scopedResult{}, err
	}
	defer res.Body.Close()
	raw, readErr := io.ReadAll(res.Body)
	if readErr != nil {
		t.Fatalf("read scoped response: %v", readErr)
	}
	return res.StatusCode, decodeScopedResult(t, string(raw)), nil
}

func TestRequestScopeFreshAndPooledParity(t *testing.T) {
	freshProbe := newScopeProbe()
	poolProbe := newScopeProbe()
	fresh := newRequestScopeRenderer(t, requestScopeBundle, freshProbe, nil, nil)
	pooled := newRequestScopeRenderer(t, requestScopeBundle, poolProbe, nil, nil)
	if err := pooled.Warmup(context.Background(), 1); err != nil {
		t.Fatalf("warmup pooled: %v", err)
	}

	type input struct {
		method, target, body string
		seed, path           string
	}
	inputs := []input{
		{http.MethodGet, "https://example.test/alpha?x=1", "", "one", "/alpha"},
		{http.MethodGet, "https://example.test/beta?y=2", "", "two", "/beta"},
		{http.MethodGet, "https://example.test/gamma?x=3", "", "three", "/gamma"},
	}
	policyFresh := RenderPolicy{Visibility: Public, Isolation: IsolationFresh}
	policyPooled := RenderPolicy{Visibility: Public, Isolation: IsolationAllowPooled}
	visibleHeaders := http.Header{"X-Visible": {"selected"}, "X-Host-Only": {"host"}}
	requestHeaders := http.Header{"X-Visible": {"selected"}}
	var firstPoolVM int64
	for i, in := range inputs {
		optsFresh := FetchOptions{
			Policy:          policyFresh,
			Context:         map[string]string{"seed": in.seed, "path": in.path},
			ContextIsPublic: true,
			CachePartition:  in.seed,
			RequestHeaders:  requestHeaders,
		}
		optsPooled := FetchOptions{
			Policy:          policyPooled,
			Context:         map[string]string{"seed": in.seed, "path": in.path},
			ContextIsPublic: true,
			CachePartition:  in.seed,
			RequestHeaders:  requestHeaders,
		}
		_, freshRes, err := scopedFetch(t, fresh, in.method, in.target, in.body, visibleHeaders, optsFresh)
		if err != nil {
			t.Fatalf("fresh input %d: %v", i, err)
		}
		_, poolRes, err := scopedFetch(t, pooled, in.method, in.target, in.body, visibleHeaders, optsPooled)
		if err != nil {
			t.Fatalf("pooled input %d: %v", i, err)
		}
		if normalizedScopedResult(freshRes) != normalizedScopedResult(poolRes) {
			t.Fatalf("input %d fresh != pooled:\n fresh=%+v\n pooled=%+v", i, normalizedScopedResult(freshRes), normalizedScopedResult(poolRes))
		}
		if !freshRes.FreshStore || !freshRes.FreshQuery || !poolRes.FreshStore || !poolRes.FreshQuery {
			t.Fatalf("input %d app objects were reused: fresh=%+v pooled=%+v", i, freshRes, poolRes)
		}
		if freshRes.CountBefore != 0 || poolRes.CountBefore != 0 || freshRes.CountAfter != 1 || poolRes.CountAfter != 1 {
			t.Fatalf("input %d store state leaked: fresh=%+v pooled=%+v", i, freshRes, poolRes)
		}
		if freshRes.VisibleHeader != "selected" || freshRes.HostOnly != "hidden" ||
			poolRes.VisibleHeader != "selected" || poolRes.HostOnly != "hidden" {
			t.Fatalf("input %d request header selection differs: fresh=%+v pooled=%+v", i, freshRes, poolRes)
		}
		if i == 0 {
			firstPoolVM = poolRes.VM
		} else if poolRes.VM != firstPoolVM {
			t.Fatalf("pooled input %d used VM %d, want reused VM %d", i, poolRes.VM, firstPoolVM)
		}
		if int(poolRes.Run) != i+1 {
			t.Fatalf("pooled input %d run generation = %d, want %d", i, poolRes.Run, i+1)
		}
		if freshRes.Run != 1 {
			t.Fatalf("fresh input %d run generation = %d, want 1", i, freshRes.Run)
		}
	}

	// Fresh mode creates one VM per request; pooled mode reuses exactly one VM
	// across sequential runs, advancing its generation each time.
	freshStats := fresh.Stats()
	poolStats := pooled.Stats()
	if freshStats.VMCreations != int64(len(inputs)) || freshStats.TotalRenders != int64(len(inputs)) || freshStats.IdleVMs != 0 {
		t.Fatalf("fresh stats = %+v, want %d fresh VMs and no idle reuse", freshStats, len(inputs))
	}
	if poolStats.VMCreations != 1 || poolStats.TotalRenders != int64(len(inputs)) || poolStats.IdleVMs != 1 || poolStats.VMRecycles != 0 {
		t.Fatalf("pooled stats = %+v, want one reused VM across %d runs", poolStats, len(inputs))
	}
	if freshProbe.created.Load() != int64(len(inputs)) || poolProbe.created.Load() != 1 {
		t.Fatalf("probe creations fresh=%d pooled=%d", freshProbe.created.Load(), poolProbe.created.Load())
	}
	if got := poolProbe.info(firstPoolVM); got != len(inputs) {
		t.Fatalf("pooled VM %d ran %d times, want %d", firstPoolVM, got, len(inputs))
	}
	if freshProbe.info(1) != 1 || freshProbe.info(int64(len(inputs))) != 1 {
		t.Fatalf("fresh VM generations should each be one run: %+v", freshProbe.runs)
	}
}

func TestRequestScopeFailuresAndBoundedRecovery(t *testing.T) {
	t.Run("rejected promise", func(t *testing.T) {
		var marker atomic.Int32
		probe := newScopeProbe()
		r := newRequestScopeRenderer(t, requestScopeBundle, probe, &marker, nil)
		opts := FetchOptions{Policy: RenderPolicy{Visibility: Public, Isolation: IsolationAllowPooled}}
		_, _, err := scopedFetch(t, r, http.MethodGet, "https://example.test/reject", "", nil, FetchOptions{
			Policy: opts.Policy, Context: map[string]string{"seed": "r", "path": "/reject"},
			ContextIsPublic: true, CachePartition: "r",
		})
		if err == nil || !strings.Contains(err.Error(), "fixture rejected promise") {
			t.Fatalf("reject err = %v", err)
		}
		_, res, err := scopedFetch(t, r, http.MethodGet, "https://example.test/after-reject", "", nil, FetchOptions{
			Policy: opts.Policy, Context: map[string]string{"seed": "ok", "path": "/ok"},
			ContextIsPublic: true, CachePartition: "ok",
		})
		if err != nil || res.Seed != "ok" || res.CountBefore != 0 {
			t.Fatalf("request after rejection = %+v err=%v", res, err)
		}
		if stats := r.Stats(); stats.VMCreations < 2 || stats.IdleVMs != 1 {
			t.Fatalf("rejected VM was not retired cleanly: %+v", stats)
		}
	})

	t.Run("initialization failure then recovery", func(t *testing.T) {
		var attempts atomic.Int32
		probe := newScopeProbe()
		r := newRequestScopeRenderer(t, requestScopeBundle, probe, nil, func(cfg *Config) {
			cfg.Runtime.Modules = append(cfg.Runtime.Modules, runtime.ModuleFunc(func(v *runtime.VM) error {
				if attempts.Add(1) == 1 {
					return errors.New("fixture init failure")
				}
				return nil
			}))
		})
		opts := FetchOptions{
			Policy:          RenderPolicy{Visibility: Public, Isolation: IsolationAllowPooled},
			Context:         map[string]string{"seed": "init", "path": "/init"},
			ContextIsPublic: true,
			CachePartition:  "init",
		}
		if _, err := r.Fetch(httptest.NewRequest(http.MethodGet, "/", nil), opts); err == nil || !strings.Contains(err.Error(), "fixture init failure") {
			t.Fatalf("first fetch err = %v, want init failure", err)
		}
		if stats := r.Stats(); stats.VMCreations != 0 || stats.IdleVMs != 0 {
			t.Fatalf("failed init published a VM: %+v", stats)
		}
		res, err := r.Fetch(httptest.NewRequest(http.MethodGet, "/", nil), opts)
		if err != nil {
			t.Fatalf("recovery fetch: %v", err)
		}
		body := readBodyString(t, res)
		got := decodeScopedResult(t, body)
		if got.Seed != "init" || got.CountBefore != 0 {
			t.Fatalf("recovery result = %+v", got)
		}
		if stats := r.Stats(); stats.VMCreations != 1 || stats.IdleVMs != 1 {
			t.Fatalf("recovery stats = %+v", stats)
		}
	})

	t.Run("timeout discards late timers", func(t *testing.T) {
		var marker atomic.Int32
		probe := newScopeProbe()
		r := newRequestScopeRenderer(t, requestScopeBundle, probe, &marker, func(cfg *Config) {
			cfg.Runtime.RenderTimeout = 40 * time.Millisecond
		})
		opts := FetchOptions{
			Policy:          RenderPolicy{Visibility: Public, Isolation: IsolationAllowPooled},
			Context:         map[string]string{"seed": "slow", "path": "/timeout"},
			ContextIsPublic: true,
			CachePartition:  "slow",
		}
		_, err := r.Fetch(httptest.NewRequest(http.MethodGet, "/timeout", nil), opts)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("timeout err = %v, want DeadlineExceeded", err)
		}
		time.Sleep(20 * time.Millisecond)
		if marker.Load() != 0 {
			t.Fatalf("late timeout timer ran %d times", marker.Load())
		}
		okOpts := opts
		okOpts.Context = map[string]string{"seed": "fine", "path": "/fine"}
		okOpts.CachePartition = "fine"
		res, err := r.Fetch(httptest.NewRequest(http.MethodGet, "/fine", nil), okOpts)
		if err != nil {
			t.Fatalf("fetch after timeout: %v", err)
		}
		got := decodeScopedResult(t, readBodyString(t, res))
		if got.Seed != "fine" || got.CountBefore != 0 {
			t.Fatalf("result after timeout = %+v", got)
		}
	})

	t.Run("bounded pending timers recover", func(t *testing.T) {
		var marker atomic.Int32
		probe := newScopeProbe()
		r := newRequestScopeRenderer(t, requestScopeBundle, probe, &marker, func(cfg *Config) {
			cfg.Runtime.MaxPendingTimers = 2
		})
		base := FetchOptions{
			Policy:          RenderPolicy{Visibility: Public, Isolation: IsolationAllowPooled},
			ContextIsPublic: true,
		}
		overflow := base
		overflow.Context = map[string]string{"seed": "overflow", "path": "/overflow-timers"}
		overflow.CachePartition = "overflow"
		if _, err := r.Fetch(httptest.NewRequest(http.MethodGet, "/overflow-timers", nil), overflow); err == nil || !strings.Contains(err.Error(), "pending timer limit") {
			t.Fatalf("overflow err = %v, want pending timer limit", err)
		}
		good := base
		good.Context = map[string]string{"seed": "after", "path": "/after"}
		good.CachePartition = "after"
		res, err := r.Fetch(httptest.NewRequest(http.MethodGet, "/after", nil), good)
		if err != nil {
			t.Fatalf("fetch after timer overflow: %v", err)
		}
		got := decodeScopedResult(t, readBodyString(t, res))
		if got.Seed != "after" || got.CountBefore != 0 {
			t.Fatalf("result after overflow = %+v", got)
		}
		if marker.Load() != 0 {
			t.Fatalf("overflowed timers ran %d times", marker.Load())
		}
	})

	t.Run("concurrent pooled runs are isolated", func(t *testing.T) {
		freshProbe := newScopeProbe()
		poolProbe := newScopeProbe()
		fresh := newRequestScopeRenderer(t, requestScopeBundle, freshProbe, nil, nil)
		pooled := newRequestScopeRenderer(t, requestScopeBundle, poolProbe, nil, func(cfg *Config) {
			cfg.Runtime.PoolSize = 2
			cfg.Runtime.MaxConcurrent = 4
			cfg.Runtime.AcquireTimeout = time.Second
			cfg.Runtime.RenderTimeout = 2 * time.Second
		})
		if err := pooled.Warmup(context.Background(), 2); err != nil {
			t.Fatalf("warmup concurrent: %v", err)
		}
		const workers = 8
		results := make([]scopedResult, workers)
		errorsCh := make(chan error, workers)
		var wg sync.WaitGroup
		for i := range workers {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				seed := fmt.Sprintf("seed-%d", i)
				opts := FetchOptions{
					Policy:          RenderPolicy{Visibility: Public, Isolation: IsolationAllowPooled},
					Context:         map[string]string{"seed": seed, "path": "/concurrent"},
					ContextIsPublic: true,
					CachePartition:  seed,
				}
				_, res, err := scopedFetch(t, pooled, http.MethodGet, fmt.Sprintf("https://example.test/concurrent?i=%d", i), "", nil, opts)
				if err != nil {
					errorsCh <- fmt.Errorf("worker %d: %w", i, err)
					return
				}
				if res.Seed != seed || res.CountBefore != 0 || res.CountAfter != 1 || !res.FreshStore {
					errorsCh <- fmt.Errorf("worker %d cross-contamination: %+v", i, res)
					return
				}
				results[i] = res
			}(i)
		}
		wg.Wait()
		close(errorsCh)
		for err := range errorsCh {
			t.Fatal(err)
		}
		for i := range workers {
			seed := fmt.Sprintf("seed-%d", i)
			_, freshRes, err := scopedFetch(t, fresh, http.MethodGet, fmt.Sprintf("https://example.test/concurrent?i=%d", i), "", nil, FetchOptions{
				Policy:          RenderPolicy{Visibility: Public, Isolation: IsolationFresh},
				Context:         map[string]string{"seed": seed, "path": "/concurrent"},
				ContextIsPublic: true,
				CachePartition:  seed,
			})
			if err != nil {
				t.Fatal(err)
			}
			if normalizedScopedResult(freshRes) != normalizedScopedResult(results[i]) {
				t.Fatalf("worker %d fresh != pooled: fresh=%+v pooled=%+v", i, normalizedScopedResult(freshRes), normalizedScopedResult(results[i]))
			}
		}
	})
}

func TestRequestScopeLateCallbacksCannotRunInNextPooledRun(t *testing.T) {
	for _, tc := range []struct {
		name   string
		path   string
		stream bool
	}{
		{"handler", "/late", false},
		{"stream", "/late-stream", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var marker atomic.Int32
			releaseWorker := make(chan struct{})
			workerDone := make(chan struct{}, 1)
			lateModule := runtime.ModuleFunc(func(v *runtime.VM) error {
				vm := v.Goja()
				if err := vm.Set("__markLate", func(call goja.FunctionCall) goja.Value {
					marker.Add(1)
					return goja.Undefined()
				}); err != nil {
					return err
				}
				return vm.Set("__dispatchLate", func(call goja.FunctionCall) goja.Value {
					promise, _, _ := vm.NewPromise()
					_, err := v.TryDispatchAsync(func(ctx context.Context) func() {
						<-releaseWorker
						workerDone <- struct{}{}
						return func() {
							_, _ = vm.RunString("__markLate('async-completion')")
						}
					})
					if err != nil {
						panic(vm.NewGoError(err))
					}
					return vm.ToValue(promise)
				})
			})
			probe2 := newScopeProbe()
			bundle := `
globalThis.__PB_SSR__ = {
  async fetch(req) {
    const path = new URL(req.url).pathname;
    if (path === "/late") {
      setTimeout(() => __markLate("zero-timer"), 0);
      setTimeout(() => __markLate("delayed-timer"), 5);
      __dispatchLate();
      return new Response("handler-done", { status: 200 });
    }
    if (path === "/late-stream") {
      const enc = new TextEncoder();
      const stream = new ReadableStream({
        pull(controller) {
          setTimeout(() => __markLate("stream-zero-timer"), 0);
          setTimeout(() => __markLate("stream-delayed-timer"), 5);
          __dispatchLate();
          controller.enqueue(enc.encode("stream-done"));
          controller.close();
        },
      }, { highWaterMark: 0 });
      return new Response(stream, { status: 200 });
    }
    await new Promise((resolve) => setTimeout(resolve, 15));
    return new Response("clean", { status: 200 });
  },
};`
			r := newRequestScopeRenderer(t, bundle, probe2, nil, func(cfg *Config) {
				cfg.Runtime.Modules = append(cfg.Runtime.Modules, lateModule)
			})
			opts := FetchOptions{Policy: RenderPolicy{Visibility: Public, Isolation: IsolationAllowPooled}}
			if tc.stream {
				rw := httptest.NewRecorder()
				if err := r.ServeFetch(rw, httptest.NewRequest(http.MethodGet, tc.path, nil), opts); err != nil {
					t.Fatalf("stream late request: %v", err)
				}
				if rw.Body.String() != "stream-done" {
					t.Fatalf("stream late body = %q", rw.Body.String())
				}
			} else {
				status, body, err := fetchText(r, tc.path, opts)
				if err != nil || status != http.StatusOK || body != "handler-done" {
					t.Fatalf("handler late = %d %q %v", status, body, err)
				}
			}
			// Let the uncooperative worker finish after the run retired. Its
			// completion must be dropped, never invoked during the next run.
			close(releaseWorker)
			select {
			case <-workerDone:
			case <-time.After(time.Second):
				t.Fatal("worker did not exit")
			}
			// Wait past the delayed-timer deadline, then execute a new pooled
			// request which drives Await for 15ms.
			time.Sleep(10 * time.Millisecond)
			status, body, err := fetchText(r, "/clean", opts)
			if err != nil || status != http.StatusOK || body != "clean" {
				t.Fatalf("clean request = %d %q %v", status, body, err)
			}
			if marker.Load() != 0 {
				t.Fatalf("detached callback ran %d times after pooled run ended", marker.Load())
			}
			if stats := r.Stats(); stats.VMCreations != 1 || stats.IdleVMs != 1 || stats.TotalRenders != 2 {
				t.Fatalf("late work did not leave a clean reusable VM: %+v", stats)
			}
		})
	}
}

func TestRequestScopeNegativeControlMutableSingleton(t *testing.T) {
	// Negative control: a module-level mutable singleton intentionally retains
	// request data on a pooled VM. Pooling is opt-in only for audited stateless
	// or request-scoped code; fresh VMs hide this bug by discarding the heap.
	bundle := `
let retainedCount = 0;
let retainedSeed = null;
globalThis.__PB_SSR__ = {
  fetch(req, ctx) {
    retainedCount += 1;
    const previous = retainedSeed;
    retainedSeed = ctx.seed;
    return new Response(JSON.stringify({
      count: retainedCount,
      previous,
      seed: ctx.seed,
    }), { headers: { "content-type": "application/json" } });
  },
};`
	pooled := newRequestScopeRenderer(t, bundle, nil, nil, nil)
	if err := pooled.Warmup(context.Background(), 1); err != nil {
		t.Fatalf("warmup: %v", err)
	}
	read := func(r *Renderer, isolation IsolationPolicy, seed string) struct {
		Count    int     `json:"count"`
		Previous *string `json:"previous"`
		Seed     string  `json:"seed"`
	} {
		t.Helper()
		res, err := r.Fetch(httptest.NewRequest(http.MethodGet, "/", nil), FetchOptions{
			Policy:          RenderPolicy{Visibility: Public, Isolation: isolation},
			Context:         map[string]string{"seed": seed},
			ContextIsPublic: true,
			CachePartition:  seed,
		})
		if err != nil {
			t.Fatal(err)
		}
		var out struct {
			Count    int     `json:"count"`
			Previous *string `json:"previous"`
			Seed     string  `json:"seed"`
		}
		if err := json.Unmarshal([]byte(readBodyString(t, res)), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	freshBase := newRequestScopeRenderer(t, bundle, nil, nil, nil)
	firstFresh := read(freshBase, IsolationFresh, "first")
	secondFresh := read(freshBase, IsolationFresh, "second")
	if firstFresh.Count != 1 || firstFresh.Previous != nil || secondFresh.Count != 1 || secondFresh.Previous != nil {
		t.Fatalf("fresh VM should reset module singleton: first=%+v second=%+v", firstFresh, secondFresh)
	}
	firstPool := read(pooled, IsolationAllowPooled, "first")
	secondPool := read(pooled, IsolationAllowPooled, "second")
	if firstPool.Count != 1 || secondPool.Count != 2 || secondPool.Previous == nil || *secondPool.Previous != "first" {
		t.Fatalf("negative control did not retain state on pooled VM: first=%+v second=%+v", firstPool, secondPool)
	}
}

func TestRequestScopeAsyncLocalStorageStreamingAndNested(t *testing.T) {
	type alsResult struct {
		Before     string   `json:"before"`
		After      string   `json:"after"`
		Host       string   `json:"host"`
		A          string   `json:"a"`
		B          string   `json:"b"`
		Store      string   `json:"store"`
		Observed   []string `json:"observed"`
		LastCancel string   `json:"lastCancel"`
	}
	const bundle = `
const als = new AsyncLocalStorage();
const observed = [];
let lastCancel = "none";
function storeTag() {
  const s = als.getStore();
  return s ? s.reqId : "none";
}
globalThis.__PB_SSR__ = {
  async fetch(req, ctx) {
    const url = new URL(req.url);
    const path = url.pathname;
    if (path === "/nested") {
      return await als.run({ reqId: ctx.reqId }, async () => {
        const before = storeTag();
        const sub = await globalThis.fetch("/host/echo");
        const subText = await sub.text();
        const host = await __hostDispatch("host");
        const [a, b] = await Promise.all([
          als.run({ reqId: ctx.reqId + ":a" }, async () => {
            await Promise.resolve();
            return storeTag();
          }),
          als.run({ reqId: ctx.reqId + ":b" }, async () => {
            await new Promise((resolve) => setTimeout(resolve, 0));
            return storeTag();
          }),
        ]);
        const after = storeTag();
        return new Response(JSON.stringify({ before, after, host, subText, a, b }), {
          headers: { "content-type": "application/json", "cache-control": "public, max-age=60" },
        });
      });
    }
    if (path === "/stream" || path === "/stream-error") {
      return als.run({ reqId: ctx.reqId }, () => {
        const enc = new TextEncoder();
        const stream = new ReadableStream({
          async pull(controller) {
            observed.push("pull:" + storeTag());
            __recordStream("pull", storeTag());
            await new Promise((resolve) => setTimeout(resolve, 0));
            observed.push("pull-after:" + storeTag());
            __recordStream("pull-after", storeTag());
            if (path === "/stream-error") {
              controller.error(new Error("stream failure"));
              return;
            }
            controller.enqueue(enc.encode(storeTag()));
            controller.close();
          },
          cancel(reason) {
            lastCancel = storeTag();
            observed.push("cancel:" + lastCancel);
            __recordStream("cancel", storeTag());
          },
        }, { highWaterMark: 0 });
        return new Response(stream, { headers: { "content-type": "text/plain" } });
      });
    }
    if (path === "/cancel-write") {
      return als.run({ reqId: ctx.reqId }, () => {
        const enc = new TextEncoder();
        const stream = new ReadableStream({
          pull(controller) { controller.enqueue(enc.encode("chunk")); },
          cancel() { __recordStream("cancel", storeTag()); },
        }, { highWaterMark: 0 });
        return new Response(stream, { headers: { "content-type": "text/plain" } });
      });
    }
    if (path === "/observe") {
      return new Response(JSON.stringify({
        store: storeTag(),
        observed: observed.slice(),
        lastCancel,
      }), { headers: { "content-type": "application/json" } });
    }
    return new Response(storeTag());
  },
};`
	probe := newScopeProbe()
	handler := http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		_, _ = io.WriteString(w, "host-ok")
	})
	r := New(Config{
		Runtime: runtime.Config{
			Bundle:        runtime.BundleBytes("", []byte(bundle)).WithDevReload(),
			PoolSize:      1,
			Modules:       []runtime.Module{probe.module(), asynccontext.New()},
			RenderTimeout: 200 * time.Millisecond,
		},
		Fetch: fetch.Config{
			Handler:    handler,
			AllowFetch: func(req *http.Request) bool { return req.URL.Path == "/host/echo" },
		},
	})
	t.Cleanup(func() { _ = r.Close() })

	pooled := FetchOptions{Policy: RenderPolicy{Visibility: Public, Isolation: IsolationAllowPooled}}
	if err := r.Warmup(context.Background(), 1); err != nil {
		t.Fatalf("warmup: %v", err)
	}
	decode := func(t *testing.T, body string) alsResult {
		t.Helper()
		var out alsResult
		if err := json.Unmarshal([]byte(body), &out); err != nil {
			t.Fatalf("decode %q: %v", body, err)
		}
		return out
	}

	// Nested async continuations, host fetch callback, Promise.all sibling
	// scopes, and host DispatchAsync completion all preserve their own store.
	nestedOpts := pooled
	nestedOpts.Context = map[string]string{"reqId": "nested-1"}
	nestedOpts.ContextIsPublic = true
	nestedOpts.CachePartition = "nested-1"
	_, nestedBody, err := fetchText(r, "https://example.test/nested", nestedOpts)
	if err != nil {
		t.Fatalf("nested request: %v", err)
	}
	nested := decode(t, nestedBody)
	if nested.Before != "nested-1" || nested.After != "nested-1" ||
		nested.Host != "host:ok" || nested.A != "nested-1:a" || nested.B != "nested-1:b" {
		t.Fatalf("nested ALS = %+v", nested)
	}

	streamOpts := pooled
	streamOpts.Context = map[string]string{"reqId": "stream-1"}
	streamOpts.ContextIsPublic = true
	streamOpts.CachePartition = "stream-1"
	rw := httptest.NewRecorder()
	if err := r.ServeFetch(rw, httptest.NewRequest(http.MethodGet, "https://example.test/stream", nil), streamOpts); err != nil {
		t.Fatalf("stream request: %v", err)
	}
	if rw.Body.String() != "stream-1" {
		t.Fatalf("stream body = %q, want stream-1", rw.Body.String())
	}

	// Same VM: no stale context outside als.run and pull continuations saw the
	// stream request's store.
	observeOpts := pooled
	observeOpts.Context = map[string]string{"reqId": "observe-1"}
	observeOpts.ContextIsPublic = true
	observeOpts.CachePartition = "observe-1"
	_, observeBody, err := fetchText(r, "https://example.test/observe", observeOpts)
	if err != nil {
		t.Fatalf("observe request: %v", err)
	}
	observe := decode(t, observeBody)
	if observe.Store != "none" {
		t.Fatalf("stale ALS store outside run: %+v", observe)
	}
	if strings.Contains(strings.Join(observe.Observed, ","), "none") {
		t.Fatalf("stream pull missed request store: %+v", observe.Observed)
	}
	if !containsEntry(observe.Observed, "pull:stream-1") || !containsEntry(observe.Observed, "pull-after:stream-1") {
		t.Fatalf("missing stream ALS observations: %+v", observe.Observed)
	}
	if probe.info(1) != 3 {
		t.Fatalf("nested, stream and observe requests should reuse VM 1: runs=%v entries=%v", probe.runs, probe.streamEntries())
	}

	// Writer failure triggers cancellation cleanup while the run is still
	// active; the cancel callback sees the stream's request store.
	cancelWriteOpts := pooled
	cancelWriteOpts.Context = map[string]string{"reqId": "cancel-write-1"}
	cancelWriteOpts.ContextIsPublic = true
	cancelWriteOpts.CachePartition = "cancel-write-1"
	failingWriter := &failingStreamWriter{header: make(http.Header)}
	if err := r.ServeFetch(failingWriter, httptest.NewRequest(http.MethodGet, "https://example.test/cancel-write", nil), cancelWriteOpts); !errors.Is(err, errStreamWriterClosed) {
		t.Fatalf("writer failure err = %v, want writer error", err)
	}
	if !containsEntry(probe.streamEntries(), "cancel:cancel-write-1") {
		t.Fatalf("writer-failure cancel missed request store: %+v", probe.streamEntries())
	}

	errorOpts := pooled
	errorOpts.Context = map[string]string{"reqId": "stream-error-1"}
	errorOpts.ContextIsPublic = true
	errorOpts.CachePartition = "stream-error-1"
	rwErr := httptest.NewRecorder()
	if err := r.ServeFetch(rwErr, httptest.NewRequest(http.MethodGet, "https://example.test/stream-error", nil), errorOpts); err == nil || !strings.Contains(err.Error(), "stream failure") {
		t.Fatalf("stream error = %v", err)
	}

	// After an errored run retires its VM, a fresh VM has no stale ALS store.
	afterErrorOpts := pooled
	afterErrorOpts.Context = map[string]string{"reqId": "after-error"}
	afterErrorOpts.ContextIsPublic = true
	afterErrorOpts.CachePartition = "after-error"
	_, afterErrorBody, err := fetchText(r, "https://example.test/observe", afterErrorOpts)
	if err != nil {
		t.Fatalf("observe after stream error: %v", err)
	}
	if got := decode(t, afterErrorBody); got.Store != "none" {
		t.Fatalf("stale ALS store after stream error: %+v", got)
	}
	if !containsEntry(probe.streamEntries(), "pull:stream-error-1") {
		t.Fatalf("errored stream pull missed request store: %+v", probe.streamEntries())
	}

	// A cancellation during a pending stream pull restores the request scope
	// for the cancel callback and does not leak it into the next pooled run.
	cancelBundle := strings.Replace(bundle, `if (path === "/observe")`, `if (path === "/slow") {
      return als.run({ reqId: ctx.reqId }, () => {
        const enc = new TextEncoder();
        const stream = new ReadableStream({
          async pull(controller) {
            controller.enqueue(enc.encode("first"));
            await new Promise((resolve) => setTimeout(resolve, 1000));
            controller.enqueue(enc.encode("late"));
            controller.close();
          },
          cancel() {
            __recordStream("cancel", storeTag());
          },
        }, { highWaterMark: 0 });
        return new Response(stream, { headers: { "content-type": "text/plain" } });
      });
    }
    if (path === "/observe")`, 1)
	cancelProbe := newScopeProbe()
	cancelRenderer := New(Config{
		Runtime: runtime.Config{
			Bundle:   runtime.BundleBytes("", []byte(cancelBundle)).WithDevReload(),
			PoolSize: 1,
			Modules:  []runtime.Module{cancelProbe.module(), asynccontext.New()},
		},
	})
	t.Cleanup(func() { _ = cancelRenderer.Close() })
	ctx, cancel := context.WithCancel(context.Background())
	req := httptest.NewRequest(http.MethodGet, "https://example.test/slow", nil).WithContext(ctx)
	cancelOpts := FetchOptions{
		Policy:          RenderPolicy{Visibility: Public, Isolation: IsolationAllowPooled},
		Context:         map[string]string{"reqId": "cancel-1"},
		ContextIsPublic: true,
		CachePartition:  "cancel-1",
	}
	cancelErr := make(chan error, 1)
	go func() {
		cancelErr <- cancelRenderer.ServeFetch(httptest.NewRecorder(), req, cancelOpts)
	}()
	time.Sleep(30 * time.Millisecond)
	cancel()
	if err := <-cancelErr; !errors.Is(err, context.Canceled) {
		t.Fatalf("slow cancel err = %v, want context.Canceled", err)
	}
	// The cancellation renderer's replacement VM sees no stale store either.
	_, cancelObserveBody, err := fetchText(cancelRenderer, "https://example.test/observe", FetchOptions{
		Policy:          RenderPolicy{Visibility: Public, Isolation: IsolationAllowPooled},
		Context:         map[string]string{"reqId": "observe-2"},
		ContextIsPublic: true,
		CachePartition:  "observe-2",
	})
	if err != nil {
		t.Fatalf("observe after cancel: %v", err)
	}
	if got := decode(t, cancelObserveBody); got.Store != "none" {
		t.Fatalf("ALS after cancel = %+v", got)
	}
}

func containsEntry(entries []string, want string) bool {
	for _, entry := range entries {
		if entry == want {
			return true
		}
	}
	return false
}

func TestRequestScopeRequestSemanticsAndHostContextSeparation(t *testing.T) {
	bundle := `
globalThis.__PB_SSR__ = {
  async fetch(request, context) {
    const body = await request.text();
    const selected = request.headers.get("X-Selected");
    const visibleBootstrap = JSON.stringify({ bootstrap: context.bootstrap });
    return new Response(
      "<!doctype html><div id='req'>" +
      JSON.stringify({
        isRequest: request instanceof Request,
        method: request.method,
        url: request.url,
        selected,
        hidden: request.headers.has("X-Hidden") ? "leaked" : "hidden",
        body,
        hostOnly: context.hostOnly,
        bootstrap: context.bootstrap,
      }) +
      "</div><script id='__BOOTSTRAP__' type='application/json'>" +
      visibleBootstrap +
      "</script>",
      {
        status: 200,
        headers: {
          "content-type": "text/html; charset=utf-8",
          "cache-control": "public, max-age=60",
        },
      },
    );
  },
};`
	probe := newScopeProbe()
	r := newRequestScopeRenderer(t, bundle, probe, nil, nil)
	req := httptest.NewRequest(http.MethodPost, "https://example.test/echo?q=1", strings.NewReader("payload"))
	req.Header.Set("X-Hidden", "host-only-request-header")
	req.Header.Set("X-Selected", "ignored-incoming-value")
	res, err := r.Fetch(req, FetchOptions{
		Origin:          "https://example.test",
		Policy:          RenderPolicy{Visibility: Public, Isolation: IsolationAllowPooled},
		Context:         map[string]string{"hostOnly": "secret-host-only", "bootstrap": "public-bootstrap"},
		ContextIsPublic: true,
		CachePartition:  "echo",
		RequestHeaders:  http.Header{"X-Selected": {"visible"}},
	})
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	html := readBodyString(t, res)
	type echoed struct {
		IsRequest bool   `json:"isRequest"`
		Method    string `json:"method"`
		URL       string `json:"url"`
		Selected  string `json:"selected"`
		Hidden    string `json:"hidden"`
		Body      string `json:"body"`
		HostOnly  string `json:"hostOnly"`
		Bootstrap string `json:"bootstrap"`
	}
	var out echoed
	start := strings.Index(html, "<div id='req'>") + len("<div id='req'>")
	end := strings.Index(html[start:], "</div>")
	if err := json.Unmarshal([]byte(html[start:start+end]), &out); err != nil {
		t.Fatalf("decode echo from %q: %v", html, err)
	}
	if !out.IsRequest || out.Method != http.MethodPost || out.URL != "https://example.test/echo?q=1" ||
		out.Body != "payload" || out.Selected != "visible" || out.Hidden != "hidden" {
		t.Fatalf("standard Request semantics = %+v", out)
	}
	if out.HostOnly != "secret-host-only" || out.Bootstrap != "public-bootstrap" {
		t.Fatalf("host context values = %+v", out)
	}
	if !strings.Contains(html, `{"bootstrap":"public-bootstrap"}`) {
		t.Fatalf("browser bootstrap missing: %q", html)
	}
	if strings.Contains(html, "secret-host-only") && strings.Count(html, "secret-host-only") > 1 {
		t.Fatalf("host-only context was serialized into browser bootstrap: %q", html)
	}
}

func TestRequestScopeStreamPanicCleanup(t *testing.T) {
	var marker atomic.Int32
	var panicked atomic.Bool
	panicMod := runtime.ModuleFunc(func(v *runtime.VM) error {
		vm := v.Goja()
		if err := vm.Set("__markLate", func() goja.Value {
			marker.Add(1)
			return goja.Undefined()
		}); err != nil {
			return err
		}
		return vm.Set("__panicStream", func() goja.Value {
			panicked.Store(true)
			panic("fixture stream host panic")
		})
	})
	bundle := `
globalThis.__PB_SSR__ = {
  fetch(req) {
    const path = new URL(req.url).pathname;
    if (path === "/panic") {
      const stream = new ReadableStream({
        pull(controller) {
          setTimeout(() => __markLate("panic-timer"), 0);
          __panicStream();
          controller.close();
        },
      }, { highWaterMark: 0 });
      return new Response(stream, { status: 200 });
    }
    return new Response("clean", { status: 200 });
  },
};`
	probe := newScopeProbe()
	r := newRequestScopeRenderer(t, bundle, probe, nil, func(cfg *Config) {
		cfg.Runtime.Modules = append(cfg.Runtime.Modules, panicMod)
	})
	opts := FetchOptions{Policy: RenderPolicy{Visibility: Public, Isolation: IsolationAllowPooled}}
	err := r.ServeFetch(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/panic", nil), opts)
	if err == nil || !strings.Contains(err.Error(), "panic") && !panicked.Load() {
		t.Fatalf("panic stream err = %v panicked=%v", err, panicked.Load())
	}
	if !panicked.Load() {
		t.Fatal("panic path was not exercised")
	}
	if marker.Load() != 0 {
		t.Fatalf("panic timer ran %d times", marker.Load())
	}
	status, body, err := fetchText(r, "/clean", opts)
	if err != nil || status != http.StatusOK || body != "clean" {
		t.Fatalf("request after panic = %d %q %v", status, body, err)
	}
	if marker.Load() != 0 {
		t.Fatalf("late panic callback ran %d times", marker.Load())
	}
	if stats := r.Stats(); stats.VMCreations < 2 || stats.IdleVMs != 1 {
		t.Fatalf("panic VM was not retired cleanly: %+v", stats)
	}
}

func TestRequestScopeAuthenticatedPolicyNeverPoolsOrShares(t *testing.T) {
	const bundle = `
function createApp(initial) {
  return { store: { user: initial.user, count: 0 } };
}
globalThis.__PB_SSR__ = {
  fetch(req, ctx) {
    const app = createApp(ctx);
    app.store.count += 1;
    const info = __scopeInfo();
    return new Response(JSON.stringify({
      user: app.store.user,
      count: app.store.count,
      vm: info.vm,
      run: info.run,
    }), {
      headers: { "content-type": "application/json", "cache-control": "public, max-age=60" },
    });
  },
};`
	probe := newScopeProbe()
	r := newRequestScopeRenderer(t, bundle, probe, nil, nil)
	cache := NewResponseCache(r, CacheConfig{TTL: time.Minute})
	t.Cleanup(func() { _ = cache.Close() })
	if err := r.Warmup(context.Background(), 1); err != nil {
		t.Fatalf("warmup: %v", err)
	}

	type result struct {
		User  string `json:"user"`
		Count int    `json:"count"`
		VM    int64  `json:"vm"`
		Run   int64  `json:"run"`
	}
	fetchUser := func(user string, authenticated bool) (result, CacheStatus, http.Header) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "https://example.test/account", nil)
		if authenticated {
			req.Header.Set("Authorization", "Bearer synthetic-"+user)
		}
		opts := FetchOptions{
			Policy:          RenderPolicy{Visibility: Public, Isolation: IsolationAllowPooled, Cache: CachePolicyAuto},
			Context:         map[string]string{"user": user},
			ContextIsPublic: true,
			CachePartition:  user,
		}
		res, status, err := cache.FetchWithStatus(req, opts)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		raw, err := io.ReadAll(res.Body)
		if err != nil {
			t.Fatal(err)
		}
		var out result
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatal(err)
		}
		return out, status, res.Header.Clone()
	}

	// Alice authenticated -> anonymous -> Bob authenticated.
	alice, aliceStatus, aliceHeaders := fetchUser("alice", true)
	anon, anonStatus, anonHeaders := fetchUser("anonymous", false)
	bob, bobStatus, bobHeaders := fetchUser("bob", true)
	if alice.User != "alice" || bob.User != "bob" || anon.User != "anonymous" {
		t.Fatalf("user mismatch: alice=%+v anon=%+v bob=%+v", alice, anon, bob)
	}
	if alice.Count != 1 || bob.Count != 1 || anon.Count != 1 {
		t.Fatalf("app state leaked across users: alice=%+v anon=%+v bob=%+v", alice, anon, bob)
	}
	if aliceStatus != CacheBypass || bobStatus != CacheBypass || anonStatus != CacheMiss {
		t.Fatalf("statuses alice=%s anon=%s bob=%s", aliceStatus, anonStatus, bobStatus)
	}
	if aliceHeaders.Get("Cache-Control") != privateCacheControl || bobHeaders.Get("Cache-Control") != privateCacheControl ||
		anonHeaders.Get("Cache-Control") != "public, max-age=60" {
		t.Fatalf("cache headers alice=%v anon=%v bob=%v", aliceHeaders, anonHeaders, bobHeaders)
	}
	if alice.VM == bob.VM || alice.Run != 1 || bob.Run != 1 {
		t.Fatalf("authenticated requests reused VM: alice=%+v bob=%+v", alice, bob)
	}
	// Anonymous public request may be cached; its repeat must not acquire a VM.
	anonHit, anonHitStatus, _ := fetchUser("anonymous", false)
	if anonHitStatus != CacheHit || anonHit.User != "anonymous" || anonHit.Count != 1 {
		t.Fatalf("anonymous hit = %+v status=%s", anonHit, anonHitStatus)
	}
	after := r.Stats()
	if stats := cache.Stats(); stats.Hits != 1 || stats.Misses != 1 || stats.Bypasses != 2 || stats.Entries != 1 {
		t.Fatalf("cache stats = %+v", stats)
	}
	if after.IdleVMs != 1 {
		t.Fatalf("expected anonymous public VM pooled and authenticated VMs retired: %+v", after)
	}
	// Repeat authenticated user must still bypass and never serve cached data.
	alice2, status2, headers2 := fetchUser("alice", true)
	if status2 != CacheBypass || headers2.Get("Cache-Control") != privateCacheControl || alice2.User != "alice" || alice2.Count != 1 || alice2.VM == alice.VM {
		t.Fatalf("authenticated repeat = %+v status=%s headers=%v", alice2, status2, headers2)
	}
}
