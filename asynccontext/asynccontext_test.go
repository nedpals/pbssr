package asynccontext_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/nedpals/playground/pbssr/asynccontext"
	"github.com/nedpals/playground/pbssr/fetch"
	"github.com/nedpals/playground/pbssr/runtime"
)

func TestDuplicateProviderRejected(t *testing.T) {
	var disposed bool
	rt := runtime.New(runtime.Config{
		Bundle: runtime.BundleBytes("dup.cjs", []byte(`globalThis.__PB_SSR__ = { ok() { return true; } };`)),
		Modules: []runtime.Module{
			runtime.ModuleFunc(func(v *runtime.VM) error {
				v.OnDispose(func() { disposed = true })
				return nil
			}),
			asynccontext.New(),
			asynccontext.New(),
		},
	})
	defer rt.Close()

	err := rt.Validate(t.Context())
	if !errors.Is(err, runtime.ErrDuplicateAsyncContextProvider) {
		t.Fatalf("Validate err = %v, want ErrDuplicateAsyncContextProvider", err)
	}
	if !disposed {
		t.Fatal("earlier module OnDispose did not run on duplicate provider failure")
	}
}

func TestUnsupportedAPIsAreOmitted(t *testing.T) {
	rt := runtime.New(runtime.Config{
		Bundle: runtime.BundleBytes("surface.cjs", []byte(`
			globalThis.__PB_SSR__ = {
				inspect() {
					const als = new AsyncLocalStorage();
					return {
						name: AsyncLocalStorage.name,
						hasRun: typeof als.run === 'function',
						hasGetStore: typeof als.getStore === 'function',
						hasEnterWith: typeof als.enterWith !== 'undefined',
						hasExit: typeof als.exit !== 'undefined',
						hasDisable: typeof als.disable !== 'undefined',
						hasBind: Object.prototype.hasOwnProperty.call(AsyncLocalStorage, 'bind'),
						hasSnapshot: Object.prototype.hasOwnProperty.call(AsyncLocalStorage, 'snapshot'),
						ownKeys: Object.keys(als),
					};
				},
			};
		`)),
		Modules: []runtime.Module{asynccontext.New()},
	})
	defer rt.Close()

	type surface struct {
		Name         string   `json:"name"`
		HasRun       bool     `json:"hasRun"`
		HasGetStore  bool     `json:"hasGetStore"`
		HasEnterWith bool     `json:"hasEnterWith"`
		HasExit      bool     `json:"hasExit"`
		HasDisable   bool     `json:"hasDisable"`
		HasBind      bool     `json:"hasBind"`
		HasSnapshot  bool     `json:"hasSnapshot"`
		OwnKeys      []string `json:"ownKeys"`
	}
	got, err := runtime.Call[surface](rt, t.Context(), "inspect")
	if err != nil {
		t.Fatalf("inspect failed: %v", err)
	}
	if got.Name != "AsyncLocalStorage" || !got.HasRun || !got.HasGetStore {
		t.Fatalf("missing required surface: %+v", got)
	}
	if got.HasEnterWith || got.HasExit || got.HasDisable || got.HasBind || got.HasSnapshot {
		t.Fatalf("unsupported APIs should be omitted, got %+v", got)
	}
	if len(got.OwnKeys) != 0 {
		t.Fatalf("unexpected enumerable own keys on instance: %v", got.OwnKeys)
	}
}

func TestFetchSubrequestsPreserveAsyncLocalStorage(t *testing.T) {
	// Synchronize two concurrent in-process fetch subrequests so both are in flight simultaneously.
	bothArrived := make(chan struct{})
	var mu sync.Mutex
	arrived := 0
	var once sync.Once

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		arrived++
		if arrived == 2 {
			once.Do(func() { close(bothArrived) })
		}
		mu.Unlock()
		select {
		case <-bothArrived:
		case <-r.Context().Done():
			http.Error(w, "canceled", http.StatusRequestTimeout)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"path":%q}`, r.URL.Path)
	})

	rt := runtime.New(runtime.Config{
		Bundle: runtime.BundleBytes("fetch-als.cjs", []byte(`
			const als = new AsyncLocalStorage();
			globalThis.__PB_SSR__ = {
				async render() {
					return await Promise.all([
						als.run({ reqId: 'A', role: 'reader' }, async () => {
							const resp = await fetch('/api/a');
							const body = await resp.json();
							return { before: 'A', body: body.path, after: als.getStore() };
						}),
						als.run({ reqId: 'B', role: 'writer' }, async () => {
							const resp = await fetch('/api/b');
							const body = await resp.json();
							return { before: 'B', body: body.path, after: als.getStore() };
						}),
					]);
				},
			};
		`)),
		Modules: []runtime.Module{
			asynccontext.New(),
			fetch.New(fetch.Config{
				Handler:    handler,
				AllowFetch: func(r *http.Request) bool { return r.Method == http.MethodGet },
			}),
		},
	})
	defer rt.Close()

	type branchRes struct {
		Before string `json:"before"`
		Body   string `json:"body"`
		After  struct {
			ReqID string `json:"reqId"`
			Role  string `json:"role"`
		} `json:"after"`
	}
	got, err := runtime.Call[[]branchRes](rt, t.Context(), "render")
	if err != nil {
		t.Fatalf("render failed: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("len(got) = %d, want 2", len(got))
	}
	if got[0].Body != "/api/a" || got[0].After.ReqID != "A" || got[0].After.Role != "reader" {
		t.Fatalf("branch A corrupted: %+v", got[0])
	}
	if got[1].Body != "/api/b" || got[1].After.ReqID != "B" || got[1].After.Role != "writer" {
		t.Fatalf("branch B corrupted: %+v", got[1])
	}
}

func TestMessageChannelPostMessageAndTimers(t *testing.T) {
	rt := runtime.New(runtime.Config{
		Bundle: runtime.BundleBytes("mc-timers.cjs", []byte(`
			const als = new AsyncLocalStorage();
			globalThis.__PB_SSR__ = {
				async run() {
					const ch = new MessageChannel();
					const delivered = new Promise((resolve) => {
						ch.port2.onmessage = (ev) => resolve({ data: ev.data, store: als.getStore() });
					});
					als.run('posted-ctx', () => {
						ch.port1.postMessage('ping');
					});
					const mc = await delivered;
					const imm = await als.run('imm-ctx', () => new Promise((resolve) => {
						setImmediate(() => resolve(als.getStore()));
					}));
					return { mc, imm, outside: als.getStore() === undefined };
				},
			};
		`)),
		Modules: []runtime.Module{asynccontext.New()},
	})
	defer rt.Close()

	type res struct {
		MC struct {
			Data  string `json:"data"`
			Store string `json:"store"`
		} `json:"mc"`
		Imm     string `json:"imm"`
		Outside bool   `json:"outside"`
	}
	got, err := runtime.Call[res](rt, t.Context(), "run")
	if err != nil {
		t.Fatalf("run failed: %v", err)
	}
	if got.MC.Data != "ping" || got.MC.Store != "posted-ctx" || got.Imm != "imm-ctx" || !got.Outside {
		t.Fatalf("unexpected result: %+v", got)
	}
}

func TestDelayedTimersAndIntervalsPreserveAsyncLocalStorage(t *testing.T) {
	rt := runtime.New(runtime.Config{
		RenderTimeout: 2 * time.Second,
		Bundle: runtime.BundleBytes("als-delayed.cjs", []byte(`
			const als = new AsyncLocalStorage();
			globalThis.__PB_SSR__ = {
				async run() {
					const [delayed, nested, interval, branch] = await Promise.all([
						als.run({ id: 'delayed' }, () => new Promise(resolve => {
							setTimeout(() => resolve(als.getStore() && als.getStore().id), 5);
						})),
						als.run({ id: 'nested-outer' }, () => new Promise(resolve => {
							setTimeout(() => {
								als.run({ id: 'nested-inner' }, () => {
									setTimeout(() => resolve(als.getStore() && als.getStore().id), 3);
								});
							}, 3);
						})),
						als.run({ id: 'interval' }, () => new Promise(resolve => {
							const seen = [];
							let id;
							id = setInterval(() => {
								seen.push(als.getStore() && als.getStore().id);
								if (seen.length === 2) {
									clearInterval(id);
									resolve(seen.join(','));
								}
							}, 4);
						})),
						als.run({ id: 'branch' }, async () => {
							const before = als.getStore() && als.getStore().id;
							await new Promise(resolve => setTimeout(resolve, 2));
							const after = als.getStore() && als.getStore().id;
							return before + '->' + after;
						}),
					]);
					return {
						delayed,
						nested,
						interval,
						branch,
						outside: als.getStore() === undefined ? 'undefined' : 'leaked',
					};
				},
			};
		`)),
		Modules: []runtime.Module{asynccontext.New()},
	})
	defer rt.Close()

	type result struct {
		Delayed  string `json:"delayed"`
		Nested   string `json:"nested"`
		Interval string `json:"interval"`
		Branch   string `json:"branch"`
		Outside  string `json:"outside"`
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	got, err := runtime.Call[result](rt, ctx, "run")
	if err != nil {
		t.Fatalf("run failed: %v", err)
	}
	if got.Delayed != "delayed" ||
		got.Nested != "nested-inner" ||
		got.Interval != "interval,interval" ||
		got.Branch != "branch->branch" ||
		got.Outside != "undefined" {
		t.Fatalf("unexpected ALS results: %+v", got)
	}
}

func TestGenerationExpiryPooledReuseCancellationRecycleAndRace(t *testing.T) {
	t.Run("pooled VM reuse discards expired promise snapshot from prior run", func(t *testing.T) {
		rt := runtime.New(runtime.Config{
			Execution: runtime.PoolConfig{MaxIdle: 1,
				MaxRunsPerVM: 10},
			Bundle: runtime.BundleBytes("expiry.cjs", []byte(`
				const als = new AsyncLocalStorage();
				let leakedResolve = null;
				let leakedSeen = 'unset';
				globalThis.__PB_SSR__ = {
					run1() {
						const p = new Promise((r) => { leakedResolve = r; });
						als.run({ secret: 'req-1-token' }, () => {
							p.then(() => {
								leakedSeen = als.getStore() === undefined ? 'undefined' : JSON.stringify(als.getStore());
							});
						});
						return 'ok';
					},
					async run2() {
						return await als.run({ secret: 'req-2-token' }, async () => {
							leakedResolve();
							await Promise.resolve();
							return {
								leakedSeen,
								current: als.getStore(),
							};
						});
					},
				};
			`)),
			Modules: []runtime.Module{asynccontext.New()},
		})
		defer rt.Close()

		if _, err := runtime.CallWithOptions[string](rt, t.Context(), runtime.CallOptions{}, "run1"); err != nil {
			t.Fatalf("run1 failed: %v", err)
		}
		type run2Out struct {
			LeakedSeen string            `json:"leakedSeen"`
			Current    map[string]string `json:"current"`
		}
		got, err := runtime.CallWithOptions[run2Out](rt, t.Context(), runtime.CallOptions{}, "run2")
		if err != nil {
			t.Fatalf("run2 failed: %v", err)
		}
		if got.LeakedSeen != "undefined" {
			t.Fatalf("expired run 1 ALS store resurrected in run 2: %q", got.LeakedSeen)
		}
		if got.Current["secret"] != "req-2-token" {
			t.Fatalf("run 2 ALS store corrupted: %+v", got.Current)
		}
		if st := rt.Stats(); st.VMCreations != 1 {
			t.Fatalf("expected pooled VM reuse (VMCreations=1), got %+v", st)
		}
	})

	t.Run("bundle init timer cannot leak init-time ALS store into run 1", func(t *testing.T) {
		rt := runtime.New(runtime.Config{
			Bundle: runtime.BundleBytes("init-timer.cjs", []byte(`
				const als = new AsyncLocalStorage();
				let initTimerSaw = 'not-run';
				als.run('init-secret', () => {
					setTimeout(() => {
						initTimerSaw = als.getStore() === undefined ? 'undefined' : String(als.getStore());
					}, 0);
				});
				globalThis.__PB_SSR__ = {
					async firstRun() {
						await new Promise((r) => setTimeout(r, 0));
						return initTimerSaw;
					},
				};
			`)),
			Modules: []runtime.Module{asynccontext.New()},
		})
		defer rt.Close()

		got, err := runtime.Call[string](rt, t.Context(), "firstRun")
		if err != nil {
			t.Fatalf("firstRun failed: %v", err)
		}
		if got != "undefined" {
			t.Fatalf("bundle init timer resurrected init-time ALS store: %q, want undefined", got)
		}
	})

	t.Run("cancellation mid-fetch and recycle via MaxRunsPerVM", func(t *testing.T) {
		started := make(chan struct{})
		release := make(chan struct{})
		defer close(release)

		handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/slow" {
				close(started)
				select {
				case <-r.Context().Done():
				case <-release:
				}
				return
			}
			_, _ = w.Write([]byte("fast"))
		})

		rt := runtime.New(runtime.Config{
			Execution: runtime.PoolConfig{MaxIdle: 1,
				MaxRunsPerVM: 1},
			Bundle: runtime.BundleBytes("cancel-recycle.cjs", []byte(`
				const als = new AsyncLocalStorage();
				globalThis.__PB_SSR__ = {
					async slow() {
						return await als.run('secret-canceled', async () => {
							await fetch('/slow');
							return als.getStore();
						});
					},
					async fast(id) {
						const before = als.getStore() === undefined;
						const inner = await als.run(id, async () => {
							const res = await fetch('/fast');
							return (await res.text()) + ':' + als.getStore();
						});
						return { before, inner, after: als.getStore() === undefined };
					},
				};
			`)),
			Modules: []runtime.Module{
				asynccontext.New(),
				fetch.New(fetch.Config{
					Handler:    handler,
					AllowFetch: func(r *http.Request) bool { return r.Method == http.MethodGet },
				}),
			},
		})
		defer rt.Close()

		ctx, cancel := context.WithCancel(t.Context())
		go func() {
			<-started
			cancel()
		}()
		if _, err := runtime.Call[string](rt, ctx, "slow"); !errors.Is(err, context.Canceled) {
			t.Fatalf("slow err = %v, want context.Canceled", err)
		}

		type fastRes struct {
			Before bool   `json:"before"`
			Inner  string `json:"inner"`
			After  bool   `json:"after"`
		}
		for i := range 2 {
			id := fmt.Sprintf("req-%d", i)
			got, err := runtime.Call[fastRes](rt, t.Context(), "fast", id)
			if err != nil {
				t.Fatalf("fast %d failed: %v", i, err)
			}
			if !got.Before || got.Inner != "fast:"+id || !got.After {
				t.Fatalf("fast %d unexpected: %+v", i, got)
			}
		}
		if err := rt.Shutdown(t.Context()); err != nil {
			t.Fatalf("Shutdown failed: %v", err)
		}
	})

	t.Run("concurrent pooled renders under -race", func(t *testing.T) {
		handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(r.URL.Query().Get("id")))
		})
		rt := runtime.New(runtime.Config{
			MaxConcurrent:  4,
			Execution:      runtime.PoolConfig{MaxIdle: 4, MaxRunsPerVM: 6},
			AcquireTimeout: 5 * time.Second,
			Bundle: runtime.BundleBytes("pool-race.cjs", []byte(`
				const alsA = new AsyncLocalStorage();
				const alsB = new AsyncLocalStorage();
				globalThis.__PB_SSR__ = {
					async render(id) {
						if (alsA.getStore() !== undefined || alsB.getStore() !== undefined) {
							throw new Error('leaked store at entry');
						}
						const out = await alsA.run(id, async () => {
							const [r1, r2] = await Promise.all([
								alsB.run(id + ':1', async () => {
									const resp = await fetch('/echo?id=' + encodeURIComponent(id));
									const text = await resp.text();
									return text + '|' + alsA.getStore() + '|' + alsB.getStore();
								}),
								alsB.run(id + ':2', async () => {
									await new Promise((r) => setTimeout(r, 0));
									return alsA.getStore() + '|' + alsB.getStore();
								}),
							]);
							return r1 + '||' + r2 + '||' + String(alsB.getStore());
						});
						if (alsA.getStore() !== undefined || alsB.getStore() !== undefined) {
							throw new Error('leaked store at exit');
						}
						return out;
					},
				};
			`)),
			Modules: []runtime.Module{
				asynccontext.New(),
				fetch.New(fetch.Config{
					Handler:    handler,
					AllowFetch: func(r *http.Request) bool { return r.Method == http.MethodGet },
				}),
			},
		})
		defer rt.Close()

		const n = 24
		var wg sync.WaitGroup
		errs := make(chan error, n)
		for i := range n {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				id := fmt.Sprintf("user-%02d", idx)
				got, err := runtime.Call[string](rt, t.Context(), "render", id)
				if err != nil {
					errs <- fmt.Errorf("%s: %w", id, err)
					return
				}
				want := fmt.Sprintf("%s|%s|%s:1||%s|%s:2||undefined", id, id, id, id, id)
				if got != want {
					errs <- fmt.Errorf("%s: got %q, want %q", id, got, want)
				}
			}(i)
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			t.Fatal(err)
		}
		if err := rt.Shutdown(t.Context()); err != nil {
			t.Fatalf("Shutdown failed: %v", err)
		}
	})
}
