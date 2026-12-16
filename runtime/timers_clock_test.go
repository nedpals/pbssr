package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/dop251/goja"
)

// fakeTimerClock is an internal deterministic clock seam for scheduler tests.
// It drives the single reusable wait timer without sleeping.
type fakeTimerClock struct {
	mu      sync.Mutex
	current time.Time
	timers  []*fakeWaitTimer
	armed   chan struct{}
}

type fakeWaitTimer struct {
	clock    *fakeTimerClock
	ch       chan time.Time
	deadline time.Time
	active   bool
}

func newFakeTimerClock() *fakeTimerClock {
	return &fakeTimerClock{
		current: time.Unix(1_700_000_000, 0).UTC(),
		armed:   make(chan struct{}, 1),
	}
}

func (c *fakeTimerClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.current
}

func (c *fakeTimerClock) notifyArmed() {
	select {
	case c.armed <- struct{}{}:
	default:
	}
}

func (c *fakeTimerClock) newTimer(d time.Duration) waitTimer {
	clock := &fakeWaitTimer{clock: c, ch: make(chan time.Time, 1)}
	c.mu.Lock()
	clock.deadline = c.current.Add(d)
	if d <= 0 {
		select {
		case clock.ch <- c.current:
		default:
		}
	} else {
		clock.active = true
	}
	c.timers = append(c.timers, clock)
	c.mu.Unlock()
	c.notifyArmed()
	return clock
}

func (c *fakeTimerClock) waitArmed(t *testing.T) {
	t.Helper()
	select {
	case <-c.armed:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for scheduler wait timer")
	}
}

func (c *fakeTimerClock) advanceToNext() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	var next time.Time
	found := false
	for _, timer := range c.timers {
		if !timer.active {
			continue
		}
		if !found || timer.deadline.Before(next) {
			next = timer.deadline
			found = true
		}
	}
	if !found {
		panic("fakeTimerClock.advanceToNext: no active timer")
	}
	if next.After(c.current) {
		c.current = next
	}
	now := c.current
	for _, timer := range c.timers {
		if timer.active && !timer.deadline.After(now) {
			timer.active = false
			select {
			case timer.ch <- now:
			default:
			}
		}
	}
	return now
}

func (c *fakeTimerClock) advance(d time.Duration) time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.current = c.current.Add(d)
	now := c.current
	for _, timer := range c.timers {
		if timer.active && !timer.deadline.After(now) {
			timer.active = false
			select {
			case timer.ch <- now:
			default:
			}
		}
	}
	return now
}

func (c *fakeTimerClock) activeDeadlines() []time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []time.Time
	for _, timer := range c.timers {
		if timer.active {
			out = append(out, timer.deadline)
		}
	}
	return out
}

func (c *fakeTimerClock) activeCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	count := 0
	for _, timer := range c.timers {
		if timer.active {
			count++
		}
	}
	return count
}

func (t *fakeWaitTimer) C() <-chan time.Time { return t.ch }

func (t *fakeWaitTimer) Stop() bool {
	t.clock.mu.Lock()
	defer t.clock.mu.Unlock()
	wasActive := t.active
	t.active = false
	return wasActive
}

func (t *fakeWaitTimer) Reset(d time.Duration) bool {
	c := t.clock
	c.mu.Lock()
	wasActive := t.active
	select {
	case <-t.ch:
	default:
	}
	t.deadline = c.current.Add(d)
	if d <= 0 {
		t.active = false
		select {
		case t.ch <- c.current:
		default:
		}
	} else {
		t.active = true
	}
	c.mu.Unlock()
	c.notifyArmed()
	return wasActive
}

func newClockRuntime(t *testing.T, js string, clock *fakeTimerClock, configure func(*Config)) *Runtime {
	t.Helper()
	cfg := Config{Bundle: BundleBytes("timers.cjs", []byte(js))}
	if configure != nil {
		configure(&cfg)
	}
	rt := New(cfg)
	rt.clock = clock
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = rt.Shutdown(ctx)
	})
	return rt
}

type callOutcome struct {
	raw json.RawMessage
	err error
}

func startCall(rt *Runtime, method string) <-chan callOutcome {
	done := make(chan callOutcome, 1)
	go func() {
		raw, err := rt.CallWithOptions(context.Background(), CallOptions{AllowPooledVM: true}, method)
		done <- callOutcome{raw: raw, err: err}
	}()
	return done
}

func waitCall(t *testing.T, done <-chan callOutcome) callOutcome {
	t.Helper()
	select {
	case out := <-done:
		return out
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for runtime call")
		return callOutcome{}
	}
}

func TestPositiveDelaySetTimeoutDeterministic(t *testing.T) {
	clock := newFakeTimerClock()
	rt := newClockRuntime(t, `
		var __PB_SSR__ = {
			async wait() {
				return await new Promise(resolve => setTimeout(resolve, 250, "delayed"));
			}
		};
	`, clock, nil)
	done := startCall(rt, "wait")
	clock.waitArmed(t)
	deadlines := clock.activeDeadlines()
	if len(deadlines) != 1 {
		t.Fatalf("active wait timers = %d, want 1", len(deadlines))
	}
	want := clock.now().Add(250 * time.Millisecond)
	if !deadlines[0].Equal(want) {
		t.Fatalf("deadline = %v, want %v", deadlines[0], want)
	}
	clock.advanceToNext()
	out := waitCall(t, done)
	if out.err != nil || string(out.raw) != `"delayed"` {
		t.Fatalf("result = %s, err = %v", out.raw, out.err)
	}
	if clock.activeCount() != 0 {
		t.Fatal("wait timer remained active after Await returned")
	}
}

func TestTimerEqualDeadlineInsertionOrdering(t *testing.T) {
	clock := newFakeTimerClock()
	rt := newClockRuntime(t, `
		var __PB_SSR__ = {
			async order() {
				const log = [];
				await new Promise(resolve => {
					setTimeout(() => log.push("a"), 50);
					setTimeout(() => log.push("b"), 50, "ignored");
					setTimeout(() => { log.push("c"); resolve(); }, 50);
					setTimeout(() => log.push("late"), 75);
				});
				return log;
			}
		};
	`, clock, nil)
	done := startCall(rt, "order")
	clock.waitArmed(t)
	clock.advanceToNext()
	out := waitCall(t, done)
	if out.err != nil || string(out.raw) != `["a","b","c"]` {
		t.Fatalf("result = %s, err = %v", out.raw, out.err)
	}
}

func TestTimerDrainOrderZeroAndRepeatedDeadlines(t *testing.T) {
	clock := newFakeTimerClock()
	rt := newClockRuntime(t, `
		var __PB_SSR__ = {
			async run() {
				const log = [];
				await new Promise(resolve => {
					setTimeout(() => log.push("z1"), 0);
					setImmediate(() => log.push("imm"));
					setTimeout(() => log.push("z2"), -1);
					setTimeout(() => log.push("d1"), 10);
					setTimeout(() => log.push("d2"), 5);
					setTimeout(() => { log.push("done"); resolve(); }, 10);
				});
				return log;
			}
		};
	`, clock, nil)
	done := startCall(rt, "run")
	clock.waitArmed(t)
	clock.advanceToNext() // 5ms
	clock.waitArmed(t)
	clock.advanceToNext() // 10ms
	out := waitCall(t, done)
	if out.err != nil || string(out.raw) != `["z1","imm","z2","d2","d1","done"]` {
		t.Fatalf("result = %s, err = %v", out.raw, out.err)
	}
}

func TestTimerDelayConversionClampingAndArguments(t *testing.T) {
	clock := newFakeTimerClock()
	rt := newClockRuntime(t, `
		var __PB_SSR__ = {
			inspect() {
				globalThis.__evaluated = false;
				globalThis.__args = null;
				globalThis.__noFn = setTimeout("globalThis.__evaluated = true", 5);
				globalThis.__argsTimer = setTimeout(function() {
					globalThis.__args = Array.from(arguments);
				}, 0, "a", 42);
				setTimeout(function() {}, NaN);
				setTimeout(function() {}, -5);
				setTimeout(function() {}, Infinity);
				setTimeout(function() {}, -Infinity);
				setTimeout(function() {}, 0);
				setTimeout(function() {}, 1.9);
				setTimeout(function() {}, 2147483647);
				setTimeout(function() {}, 2147483648);
				setTimeout(function() {}, 1e100);
				globalThis.__ivID = setInterval(function() {}, 5, "iv-arg");
				return globalThis.__noFn;
			}
		};
	`, clock, func(c *Config) {
		c.MaxPendingTimers = 64
	})
	var result int64
	err := rt.Run(t.Context(), RunOptions{}, func(_ context.Context, v *VM) error {
		raw, err := v.Goja().RunString(`__PB_SSR__.inspect()`)
		if err != nil {
			return err
		}
		result = raw.ToInteger()
		if v.zeroTimers.Len() != 6 {
			t.Errorf("zeroTimers = %d, want 6 (args, NaN, negatives, infinities, 0)", v.zeroTimers.Len())
		}
		if len(v.timerHeap) != 5 {
			t.Errorf("timerHeap = %d, want 5 (fractional 1ms, three clamped timeouts + interval)", len(v.timerHeap))
		}
		now := clock.now()
		maxDelay := time.Duration(maxTimerDelayMillis) * time.Millisecond
		clamped := 0
		intervals := 0
		fractional := 0
		for _, entry := range v.timerHeap {
			got := entry.due.Sub(now)
			switch {
			case entry.interval:
				intervals++
				if got != 5*time.Millisecond || entry.delay != 5*time.Millisecond {
					t.Errorf("interval delay = %v due=%v, want 5ms", entry.delay, got)
				}
				if len(entry.args) != 1 || entry.args[0].String() != "iv-arg" {
					t.Errorf("interval args = %v, want [iv-arg]", entry.args)
				}
			case entry.delay == time.Millisecond && got == time.Millisecond:
				fractional++
			default:
				clamped++
				if got != maxDelay {
					t.Errorf("clamped delay = %v, want %v", got, maxDelay)
				}
			}
		}
		if clamped != 3 || intervals != 1 || fractional != 1 {
			t.Errorf("heap breakdown clamped=%d intervals=%d fractional=%d, want 3, 1, 1", clamped, intervals, fractional)
		}
		if len(v.timers) != 11 {
			t.Errorf("timers map = %d, want 11", len(v.timers))
		}
		argsID := v.Goja().Get("__argsTimer").ToInteger()
		argsEntry := v.timers[argsID]
		if argsEntry == nil || len(argsEntry.args) != 2 || argsEntry.args[0].String() != "a" || argsEntry.args[1].ToInteger() != 42 {
			t.Errorf("timeout args not retained: %+v", argsEntry)
		}
		if err := v.DrainZeroTimers(nil); err != nil {
			return err
		}
		rawArgs, err := v.Goja().RunString(`JSON.stringify({evaluated: globalThis.__evaluated, args: globalThis.__args})`)
		if err != nil {
			return err
		}
		var got struct {
			Evaluated bool  `json:"evaluated"`
			Args      []any `json:"args"`
		}
		if err := json.Unmarshal([]byte(rawArgs.String()), &got); err != nil {
			return err
		}
		if got.Evaluated {
			t.Error("string timer code was evaluated")
		}
		if len(got.Args) != 2 || got.Args[0] != "a" || got.Args[1] != float64(42) {
			t.Errorf("callback args = %v, want [a 42]", got.Args)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if result != 0 {
		t.Fatalf("non-function setTimeout returned %d, want 0", result)
	}
	if clock.activeCount() != 0 {
		t.Fatal("wait timer active after sync run")
	}
}

func TestTimerPendingBudgetAcrossAllKindsAndClear(t *testing.T) {
	clock := newFakeTimerClock()
	rt := newClockRuntime(t, `
		var __PB_SSR__ = {
			async budget() {
				return await new Promise(resolve => {
					const log = [];
					setTimeout(() => log.push("zero"), 0);
					const delayed = setTimeout(() => log.push("delayed"), 100);
					const interval = setInterval(() => log.push("interval"), 100);
					let refused = false;
					try {
						setImmediate(() => {});
					} catch (err) {
						refused = String(err).includes("pending timer limit");
					}
					clearTimeout(delayed);
					setTimeout(() => log.push("replacement"), 50);
					clearInterval(interval);
					const immediate = setImmediate(() => log.push("immediate"));
					clearImmediate(immediate);
					setTimeout(() => {
						log.push("final");
						resolve({ refused, log });
					}, 60);
				});
			},
			async reentrant() {
				return await new Promise(resolve => {
					setTimeout(() => {
						setTimeout(() => resolve("ok"), 0);
					}, 0);
				});
			},
			async selfClearInterval() {
				return await new Promise(resolve => {
					let n = 0;
					const id = setInterval(() => {
						n++;
						clearInterval(id);
						setTimeout(() => resolve("cleared:" + n), 0);
					}, 25);
				});
			}
		};
	`, clock, func(c *Config) {
		c.MaxPendingTimers = 3
	})
	done := startCall(rt, "budget")
	clock.waitArmed(t) // 50ms replacement
	clock.advanceToNext()
	clock.waitArmed(t) // 60ms final
	clock.advanceToNext()
	out := waitCall(t, done)
	if out.err != nil {
		t.Fatalf("budget err=%v raw=%s", out.err, out.raw)
	}
	var got struct {
		Refused bool     `json:"refused"`
		Log     []string `json:"log"`
	}
	if err := json.Unmarshal(out.raw, &got); err != nil {
		t.Fatalf("budget decode: %v raw=%s", err, out.raw)
	}
	if !got.Refused || strings.Join(got.Log, ",") != "zero,replacement,final" {
		t.Fatalf("budget = %+v, want refused and zero,replacement,final", got)
	}
	if clock.activeCount() != 0 {
		t.Fatal("budget left active wait timer")
	}

	// Reentrant non-interval firing frees its own slot before the callback.
	rt1 := newClockRuntime(t, `
		var __PB_SSR__ = {
			async reentrant() {
				return await new Promise(resolve => {
					setTimeout(() => {
						setTimeout(() => resolve("ok"), 0);
					}, 0);
				});
			}
		};
	`, clock, func(c *Config) { c.MaxPendingTimers = 1 })
	if out, err := rt1.CallWithOptions(t.Context(), CallOptions{AllowPooledVM: true}, "reentrant"); err != nil || string(out) != `"ok"` {
		t.Fatalf("reentrant: %s err=%v", out, err)
	}

	done = startCall(rt, "selfClearInterval")
	clock.waitArmed(t)
	clock.advanceToNext()
	out = waitCall(t, done)
	if out.err != nil || string(out.raw) != `"cleared:1"` {
		t.Fatalf("selfClearInterval: %s err=%v", out.raw, out.err)
	}
	if clock.activeCount() != 0 {
		t.Fatal("self-cleared interval left active wait timer")
	}
}

func TestIntervalRepeatingSelfClearingAndNoCatchUp(t *testing.T) {
	clock := newFakeTimerClock()
	rt := newClockRuntime(t, `
		var __PB_SSR__ = {
			async repeat() {
				const ticks = [];
				await new Promise(resolve => {
					let n = 0;
					let id;
					id = setInterval((a, b) => {
						n++;
						ticks.push(a + ":" + b + ":" + n);
						if (n === 3) {
							clearInterval(id);
							resolve(ticks);
						}
					}, 100, "tick", "arg");
				});
				return ticks;
			},
			async reschedule() {
				const events = [];
				await new Promise(resolve => {
					let id;
					id = setInterval(() => {
						events.push("old");
						clearInterval(id);
						id = setTimeout(() => {
							events.push("replacement");
							resolve(events);
						}, 25);
					}, 50);
				});
				return events;
			}
		};
	`, clock, func(c *Config) {
		c.MaxPendingTimers = 4
	})
	done := startCall(rt, "repeat")
	clock.waitArmed(t)
	first := clock.activeDeadlines()[0]
	if !first.Equal(clock.now().Add(100 * time.Millisecond)) {
		t.Fatalf("initial interval deadline = %v", first)
	}
	// Jump past three old deadlines at once: only one callback may run now,
	// and re-arming must be scheduled at now + interval (no catch-up burst).
	clock.advance(350 * time.Millisecond)
	clock.waitArmed(t)
	second := clock.activeDeadlines()[0]
	wantSecond := clock.now().Add(100 * time.Millisecond)
	if !second.Equal(wantSecond) {
		t.Fatalf("re-armed interval deadline = %v, want %v", second, wantSecond)
	}
	clock.advanceToNext()
	clock.waitArmed(t)
	clock.advanceToNext()
	out := waitCall(t, done)
	want := `["tick:arg:1","tick:arg:2","tick:arg:3"]`
	if out.err != nil || string(out.raw) != want {
		t.Fatalf("repeat = %s, err=%v, want %s", out.raw, out.err, want)
	}
	if clock.activeCount() != 0 {
		t.Fatal("self-cleared interval left active wait timer")
	}

	done = startCall(rt, "reschedule")
	clock.waitArmed(t)
	clock.advanceToNext()
	clock.waitArmed(t)
	clock.advanceToNext()
	out = waitCall(t, done)
	if out.err != nil || string(out.raw) != `["old","replacement"]` {
		t.Fatalf("reschedule = %s, err=%v", out.raw, out.err)
	}
}

func TestTimerSelfClearingIntervalFreesCapacityImmediately(t *testing.T) {
	clock := newFakeTimerClock()
	rt := newClockRuntime(t, `
		var __PB_SSR__ = {
			async run() {
				return await new Promise(resolve => {
					let n = 0;
					const id = setInterval(() => {
						n++;
						clearInterval(id);
						setTimeout(() => resolve("ok:" + n), 0);
					}, 25);
				});
			}
		};
	`, clock, func(c *Config) {
		c.MaxPendingTimers = 1
	})
	done := startCall(rt, "run")
	clock.waitArmed(t)
	clock.advanceToNext()
	out := waitCall(t, done)
	if out.err != nil || string(out.raw) != `"ok:1"` {
		t.Fatalf("result = %s, err=%v", out.raw, out.err)
	}
}

func TestTimerExceptionsAndCumulativeTickLimit(t *testing.T) {
	t.Run("delayed callback exception", func(t *testing.T) {
		clock := newFakeTimerClock()
		rt := newClockRuntime(t, `
			var __PB_SSR__ = {
				async boom() {
					return await new Promise(() => setTimeout(() => { throw new Error("timer-boom"); }, 25));
				}
			};
		`, clock, nil)
		done := startCall(rt, "boom")
		clock.waitArmed(t)
		clock.advanceToNext()
		out := waitCall(t, done)
		if out.err == nil || !strings.Contains(out.err.Error(), "timer-boom") {
			t.Fatalf("err = %v, want timer-boom", out.err)
		}
	})

	t.Run("interval callback exception", func(t *testing.T) {
		clock := newFakeTimerClock()
		rt := newClockRuntime(t, `
			var __PB_SSR__ = {
				async boom() {
					return await new Promise(() => setInterval(() => { throw new Error("interval-boom"); }, 25));
				}
			};
		`, clock, nil)
		done := startCall(rt, "boom")
		clock.waitArmed(t)
		clock.advanceToNext()
		out := waitCall(t, done)
		if out.err == nil || !strings.Contains(out.err.Error(), "interval-boom") {
			t.Fatalf("err = %v, want interval-boom", out.err)
		}
	})

	t.Run("cumulative zero and delayed", func(t *testing.T) {
		clock := newFakeTimerClock()
		rt := newClockRuntime(t, `
			var __PB_SSR__ = {
				async limit() {
					return await new Promise(() => {
						setImmediate(() => {});
						setTimeout(() => {}, 5);
						setTimeout(() => {}, 5);
					});
				}
			};
		`, clock, func(c *Config) { c.MaxTimerTicks = 2 })
		done := startCall(rt, "limit")
		clock.waitArmed(t)
		clock.advanceToNext()
		out := waitCall(t, done)
		if !errors.Is(out.err, ErrTimerTickLimit) || out.err.Error() != ErrTimerTickLimit.Error() {
			t.Fatalf("err = %v, want ErrTimerTickLimit", out.err)
		}
	})

	t.Run("interval tick budget", func(t *testing.T) {
		clock := newFakeTimerClock()
		rt := newClockRuntime(t, `
			var __PB_SSR__ = {
				async limit() {
					return await new Promise(() => setInterval(() => {}, 10));
				}
			};
		`, clock, func(c *Config) { c.MaxTimerTicks = 2 })
		done := startCall(rt, "limit")
		clock.waitArmed(t)
		clock.advanceToNext()
		clock.waitArmed(t)
		clock.advanceToNext()
		clock.waitArmed(t)
		clock.advanceToNext()
		out := waitCall(t, done)
		if !errors.Is(out.err, ErrTimerTickLimit) {
			t.Fatalf("err = %v, want ErrTimerTickLimit", out.err)
		}
	})

	t.Run("cumulative DrainZeroTimers across calls", func(t *testing.T) {
		clock := newFakeTimerClock()
		rt := newClockRuntime(t, `var __PB_SSR__ = {};`, clock, func(c *Config) { c.MaxTimerTicks = 2 })
		err := rt.Run(t.Context(), RunOptions{}, func(_ context.Context, v *VM) error {
			if _, err := v.Goja().RunString(`setTimeout(() => {}, 0); setTimeout(() => {}, 0); setTimeout(() => {}, 0);`); err != nil {
				return err
			}
			if err := v.DrainZeroTimers(nil); !errors.Is(err, ErrTimerTickLimit) {
				t.Fatalf("drain err = %v, want ErrTimerTickLimit", err)
			}
			if v.timerTicks != 2 {
				t.Fatalf("timerTicks = %d, want 2", v.timerTicks)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	})

	t.Run("tick counter resets between pooled runs", func(t *testing.T) {
		clock := newFakeTimerClock()
		rt := newClockRuntime(t, `
			var __PB_SSR__ = {
				async two() {
					return await new Promise(resolve => {
						setImmediate(() => {});
						setTimeout(() => resolve("ok"), 0);
					});
				}
			};
		`, clock, func(c *Config) {
			c.MaxTimerTicks = 2
			c.PoolSize = 1
			c.MaxRendersPerVM = 10
		})
		for i := range 3 {
			raw, err := rt.CallWithOptions(t.Context(), CallOptions{AllowPooledVM: true}, "two")
			if err != nil || string(raw) != `"ok"` {
				t.Fatalf("run %d: %s err=%v", i, raw, err)
			}
		}
		if st := rt.Stats(); st.VMCreations != 1 {
			t.Fatalf("expected pooled reuse, stats=%+v", st)
		}
	})
}

func TestUnawaitedTimersDoNotBlockOrLeakAcrossPooledRuns(t *testing.T) {
	clock := newFakeTimerClock()
	rt := newClockRuntime(t, `
		let fired = 0;
		var __PB_SSR__ = {
			arm() {
				setTimeout(() => { fired++; }, 5000);
				setInterval(() => { fired++; }, 1000);
				setImmediate(() => { fired++; });
				return fired;
			},
			settle() {
				setTimeout(() => { fired++; }, 5000);
				setInterval(() => { fired++; }, 1000);
				return new Promise(resolve => setTimeout(() => resolve(fired), 0));
			},
			check() {
				return fired;
			}
		};
	`, clock, func(c *Config) {
		c.PoolSize = 1
		c.MaxRendersPerVM = 10
	})
	for i := range 2 {
		raw, err := rt.CallWithOptions(t.Context(), CallOptions{AllowPooledVM: true}, "arm")
		if err != nil || string(raw) != "0" {
			t.Fatalf("arm %d: %s err=%v", i, raw, err)
		}
		if clock.activeCount() != 0 {
			t.Fatalf("arm %d left active wait timer", i)
		}
	}
	raw, err := rt.CallWithOptions(t.Context(), CallOptions{AllowPooledVM: true}, "settle")
	if err != nil || string(raw) != "0" {
		t.Fatalf("settle: %s err=%v", raw, err)
	}
	if clock.activeCount() != 0 {
		t.Fatal("settle left active wait timer")
	}
	raw, err = rt.CallWithOptions(t.Context(), CallOptions{AllowPooledVM: true}, "check")
	if err != nil || string(raw) != "0" {
		t.Fatalf("check: %s err=%v", raw, err)
	}
	if st := rt.Stats(); st.VMCreations != 1 {
		t.Fatalf("expected same pooled VM, stats=%+v", st)
	}
	clock.advance(10 * time.Second)
	raw, err = rt.CallWithOptions(t.Context(), CallOptions{AllowPooledVM: true}, "check")
	if err != nil || string(raw) != "0" {
		t.Fatalf("check after advance: %s err=%v", raw, err)
	}
}

func TestAwaitStopsWhenPromiseSettlesWithUnrelatedPendingTimers(t *testing.T) {
	clock := newFakeTimerClock()
	rt := newClockRuntime(t, `
		var __PB_SSR__ = {
			async zero() {
				setTimeout(() => { throw new Error("must not run"); }, 5000);
				const id = setInterval(() => { throw new Error("must not run interval"); }, 1000);
				const value = await new Promise(resolve => setTimeout(() => resolve("ready"), 0));
				clearInterval(id);
				return value;
			},
			async host() {
				setTimeout(() => { throw new Error("must not wait delayed"); }, 5000);
				return await __hostValue();
			}
		};
	`, clock, func(c *Config) {
		c.Modules = []Module{ModuleFunc(func(v *VM) error {
			return v.Goja().Set("__hostValue", func(goja.FunctionCall) goja.Value {
				vm := v.Goja()
				p, resolve, reject := vm.NewPromise()
				_, err := v.TryDispatchAsync(func(ctx context.Context) func() {
					return func() { _ = resolve("host-ready") }
				})
				if err != nil {
					_ = reject(vm.NewGoError(err))
				}
				return vm.ToValue(p)
			})
		})}
	})
	raw, err := rt.CallWithOptions(t.Context(), CallOptions{AllowPooledVM: true}, "zero")
	if err != nil || string(raw) != `"ready"` {
		t.Fatalf("zero: %s err=%v", raw, err)
	}
	if clock.activeCount() != 0 {
		t.Fatal("zero fast path armed a wait timer for unrelated delayed work")
	}
	raw, err = rt.CallWithOptions(t.Context(), CallOptions{AllowPooledVM: true}, "host")
	if err != nil || string(raw) != `"host-ready"` {
		t.Fatalf("host: %s err=%v", raw, err)
	}
	if clock.activeCount() != 0 {
		t.Fatal("host completion left wait timer active")
	}
}

func TestAwaitUnsettledPromiseWithoutWorkErrorsImmediately(t *testing.T) {
	clock := newFakeTimerClock()
	rt := newClockRuntime(t, `
		var __PB_SSR__ = {
			hang() { return new Promise(() => {}); }
		};
	`, clock, nil)
	_, err := rt.Call(t.Context(), "hang")
	if err == nil || !strings.Contains(err.Error(), "did not settle synchronously") {
		t.Fatalf("err = %v, want unsettled promise error", err)
	}
	if clock.activeCount() != 0 {
		t.Fatal("unsettled promise armed a wait timer")
	}
}

func TestAwaitInterleavesTimersAndHostCompletions(t *testing.T) {
	clock := newFakeTimerClock()
	hostStarted := make(chan struct{})
	releaseHost := make(chan struct{})
	var releaseOnce sync.Once
	t.Cleanup(func() { releaseOnce.Do(func() { close(releaseHost) }) })
	rt := newClockRuntime(t, `
		var __PB_SSR__ = {
			async timerWins() {
				setTimeout(() => { throw new Error("late"); }, 5000);
				return await new Promise(resolve => setTimeout(() => resolve("timer"), 10));
			},
			async hostWins() {
				setTimeout(() => { throw new Error("timer fired"); }, 5000);
				return await __hostAfterRelease();
			},
			async simultaneous() {
				const order = [];
				const host = __hostReadySync().then(() => order.push("host"));
				const timer = new Promise(resolve => setTimeout(() => {
					order.push("timer");
					resolve();
				}, 0));
				await Promise.all([host, timer]);
				return order;
			},
			async raceTimerWins() {
				const host = __hostReadySync();
				const timer = new Promise(resolve => setTimeout(() => resolve("timer"), 0));
				return await Promise.race([timer, host]);
			}
		};
	`, clock, func(c *Config) {
		c.Modules = []Module{ModuleFunc(func(v *VM) error {
			vm := v.Goja()
			if err := vm.Set("__hostAfterRelease", func(goja.FunctionCall) goja.Value {
				p, resolve, reject := vm.NewPromise()
				_, err := v.TryDispatchAsync(func(ctx context.Context) func() {
					select {
					case <-hostStarted:
					default:
						close(hostStarted)
					}
					select {
					case <-releaseHost:
					case <-ctx.Done():
						return nil
					}
					return func() { _ = resolve("host") }
				})
				if err != nil {
					_ = reject(vm.NewGoError(err))
				}
				return vm.ToValue(p)
			}); err != nil {
				return err
			}
			return vm.Set("__hostReadySync", func(goja.FunctionCall) goja.Value {
				p, resolve, _ := vm.NewPromise()
				task := &asyncTask{cancel: func() {}}
				v.asyncDone.pending[task] = struct{}{}
				v.asyncDone.mu.Lock()
				v.asyncDone.ready = append(v.asyncDone.ready, asyncResult{
					task:     task,
					complete: func() { _ = resolve("host") },
				})
				v.asyncDone.mu.Unlock()
				select {
				case v.asyncDone.wake <- struct{}{}:
				default:
				}
				return vm.ToValue(p)
			})
		})}
	})
	done := startCall(rt, "timerWins")
	clock.waitArmed(t)
	clock.advanceToNext()
	out := waitCall(t, done)
	if out.err != nil || string(out.raw) != `"timer"` {
		t.Fatalf("timerWins: %s err=%v", out.raw, out.err)
	}
	if clock.activeCount() != 0 {
		t.Fatal("timerWins left active wait timer")
	}

	done = startCall(rt, "hostWins")
	select {
	case <-hostStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("host worker did not start")
	}
	releaseOnce.Do(func() { close(releaseHost) })
	out = waitCall(t, done)
	if out.err != nil || string(out.raw) != `"host"` {
		t.Fatalf("hostWins: %s err=%v", out.raw, out.err)
	}
	if clock.activeCount() != 0 {
		t.Fatal("host completion left wait timer active")
	}

	raw, err := rt.CallWithOptions(t.Context(), CallOptions{AllowPooledVM: true}, "simultaneous")
	if err != nil || string(raw) != `["timer","host"]` {
		t.Fatalf("simultaneous: %s err=%v", raw, err)
	}
	raw, err = rt.CallWithOptions(t.Context(), CallOptions{AllowPooledVM: true}, "raceTimerWins")
	if err != nil || string(raw) != `"timer"` {
		t.Fatalf("raceTimerWins: %s err=%v", raw, err)
	}
}

func TestTimerCleanupOnCancellationAndLifecycle(t *testing.T) {
	t.Run("cancellation stops wait timer and discards callbacks", func(t *testing.T) {
		clock := newFakeTimerClock()
		rt := newClockRuntime(t, `
			let fired = 0;
			var __PB_SSR__ = {
				async wait() {
					setInterval(() => { fired++; }, 1000);
					return await new Promise(resolve => setTimeout(() => resolve(fired), 500));
				},
				check() { return fired; }
			};
		`, clock, nil)
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() {
			_, err := rt.CallWithOptions(ctx, CallOptions{}, "wait")
			done <- err
		}()
		clock.waitArmed(t)
		cancel()
		select {
		case err := <-done:
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("err = %v, want context.Canceled", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("canceled call did not return")
		}
		if clock.activeCount() != 0 {
			t.Fatal("cancellation left active wait timer")
		}
		clock.advance(10 * time.Second)
		raw, err := rt.Call(t.Context(), "check")
		if err != nil || string(raw) != "0" {
			t.Fatalf("check after cancel: %s err=%v", raw, err)
		}
	})

	t.Run("run end and dispose hooks observe cleared timers", func(t *testing.T) {
		clock := newFakeTimerClock()
		var checked int
		rt := newClockRuntime(t, `
			var __PB_SSR__ = {
				async work() {
					setTimeout(() => {}, 5000);
					setInterval(() => {}, 1000);
					setImmediate(() => {});
					return "ok";
				}
			};
		`, clock, func(c *Config) {
			c.PoolSize = 1
			c.Modules = []Module{ModuleFunc(func(v *VM) error {
				check := func() {
					checked++
					if len(v.timers) != 0 || len(v.timerHeap) != 0 || v.zeroTimers.Len() != 0 {
						t.Errorf("timers remain in lifecycle hook: map=%d heap=%d zero=%d", len(v.timers), len(v.timerHeap), v.zeroTimers.Len())
					}
					if v.waitTimer != nil {
						if active, ok := v.waitTimer.(*fakeWaitTimer); ok && active.active {
							t.Error("wait timer active in lifecycle hook")
						}
					}
				}
				v.OnRunEnd(func() {
					// Run end clears timers before end hooks.
					check()
				})
				v.OnReset(check)
				v.OnDispose(check)
				return nil
			})}
		})
		if raw, err := rt.CallWithOptions(t.Context(), CallOptions{AllowPooledVM: true}, "work"); err != nil || string(raw) != `"ok"` {
			t.Fatalf("work: %s err=%v", raw, err)
		}
		if checked < 2 {
			t.Fatalf("lifecycle cleanup checks ran %d times", checked)
		}
		if clock.activeCount() != 0 {
			t.Fatal("wait timer active after run")
		}
	})
}

func TestTimerInitWarmupValidationAndReloadCleanup(t *testing.T) {
	t.Run("zero-delay init retained, positive/interval dropped", func(t *testing.T) {
		clock := newFakeTimerClock()
		rt := newClockRuntime(t, `
			globalThis.__log = [];
			setTimeout(() => __log.push("init-zero"), 0);
			setTimeout(() => __log.push("init-delayed"), 50);
			setInterval(() => __log.push("init-interval"), 10);
			var __PB_SSR__ = {
				async first() {
					setTimeout(() => __log.push("run-delayed"), 20);
					await new Promise(resolve => setTimeout(resolve, 10));
					return __log.slice();
				},
				async second() {
					await new Promise(resolve => setTimeout(resolve, 100));
					return __log.slice();
				}
			};
		`, clock, func(c *Config) {
			c.PoolSize = 1
			c.MaxRendersPerVM = 10
		})
		if err := rt.Warmup(t.Context(), 1); err != nil {
			t.Fatalf("Warmup: %v", err)
		}
		done := startCall(rt, "first")
		clock.waitArmed(t)
		deadlines := clock.activeDeadlines()
		if len(deadlines) != 1 || !deadlines[0].Equal(clock.now().Add(10*time.Millisecond)) {
			t.Fatalf("first wait deadlines = %v, want only 10ms", deadlines)
		}
		clock.advanceToNext()
		out := waitCall(t, done)
		if out.err != nil || string(out.raw) != `["init-zero"]` {
			t.Fatalf("first: %s err=%v", out.raw, out.err)
		}
		done = startCall(rt, "second")
		clock.waitArmed(t)
		clock.advanceToNext()
		out = waitCall(t, done)
		if out.err != nil || string(out.raw) != `["init-zero"]` {
			t.Fatalf("second: %s err=%v", out.raw, out.err)
		}
		if st := rt.Stats(); st.VMCreations != 1 {
			t.Fatalf("expected pooled reuse, stats=%+v", st)
		}
	})

	t.Run("init failure validation warmup failure and shutdown clear timers", func(t *testing.T) {
		clock := newFakeTimerClock()
		var fired int
		rt := newClockRuntime(t, `
			setImmediate(() => __fire());
			setTimeout(() => __fire(), 50);
			setInterval(() => __fire(), 10);
			throw new Error("init-fail");
		`, clock, func(c *Config) {
			c.Modules = []Module{ModuleFunc(func(v *VM) error {
				return v.Goja().Set("__fire", func() { fired++ })
			})}
		})
		if err := rt.Validate(t.Context()); err == nil || !strings.Contains(err.Error(), "init-fail") {
			t.Fatalf("Validate err = %v", err)
		}
		if clock.activeCount() != 0 || fired != 0 {
			t.Fatalf("init failure: active=%d fired=%d", clock.activeCount(), fired)
		}
		if err := rt.Warmup(t.Context(), 1); err == nil {
			t.Fatal("expected Warmup failure")
		}
		if clock.activeCount() != 0 || fired != 0 {
			t.Fatalf("warmup failure: active=%d fired=%d", clock.activeCount(), fired)
		}
		if err := rt.Shutdown(t.Context()); err != nil {
			t.Fatalf("Shutdown: %v", err)
		}
	})

	t.Run("validation reload and shutdown dispose clear init timers", func(t *testing.T) {
		clock := newFakeTimerClock()
		files := fstest.MapFS{"bundle": {Data: []byte(`
			setImmediate(() => __fire());
			var __PB_SSR__ = { version() { return "v1"; } };
		`)}}
		var fired atomic.Int32
		var checks atomic.Int32
		var violations atomic.Int32
		rt := New(Config{
			Bundle:        BundleFS(files, "bundle").WithDevReload(),
			PoolSize:      1,
			MaxConcurrent: 1,
			Modules: []Module{ModuleFunc(func(v *VM) error {
				if err := v.Goja().Set("__fire", func() { fired.Add(1) }); err != nil {
					return err
				}
				v.OnDispose(func() {
					checks.Add(1)
					if len(v.timers) != 0 || len(v.timerHeap) != 0 || v.zeroTimers.Len() != 0 {
						violations.Add(1)
					}
				})
				return nil
			})},
		})
		rt.clock = clock
		t.Cleanup(func() { _ = rt.Close() })
		if err := rt.Validate(t.Context()); err != nil {
			t.Fatalf("Validate: %v", err)
		}
		if err := rt.Warmup(t.Context(), 1); err != nil {
			t.Fatalf("Warmup: %v", err)
		}
		files["bundle"] = &fstest.MapFile{Data: []byte(`
			setImmediate(() => __fire());
			var __PB_SSR__ = { version() { return "v2"; } };
		`)}
		if err := rt.Warmup(t.Context(), 1); err != nil {
			t.Fatalf("reload Warmup: %v", err)
		}
		if err := rt.Shutdown(t.Context()); err != nil {
			t.Fatalf("Shutdown: %v", err)
		}
		if checks.Load() < 3 || violations.Load() != 0 {
			t.Fatalf("dispose checks=%d violations=%d, want checks>=3 and no violations", checks.Load(), violations.Load())
		}
		if fired.Load() != 0 {
			t.Fatalf("init timers fired %d times", fired.Load())
		}
		if clock.activeCount() != 0 {
			t.Fatal("wait timer active after shutdown")
		}
	})
}

func TestAbortSignalTimeoutDeterministic(t *testing.T) {
	t.Run("positive delay aborts with TimeoutError", func(t *testing.T) {
		clock := newFakeTimerClock()
		rt := newClockRuntime(t, `
			var __PB_SSR__ = {
				async wait() {
					const signal = AbortSignal.timeout(50);
					return await new Promise(resolve => {
						signal.addEventListener("abort", () => resolve({
							name: signal.reason.name,
							message: signal.reason.message,
							code: signal.reason.code,
						}));
					});
				}
			};
		`, clock, nil)
		done := startCall(rt, "wait")
		clock.waitArmed(t)
		deadline := clock.activeDeadlines()[0]
		if !deadline.Equal(clock.now().Add(50 * time.Millisecond)) {
			t.Fatalf("timeout deadline = %v, want %v", deadline, clock.now().Add(50*time.Millisecond))
		}
		clock.advanceToNext()
		out := waitCall(t, done)
		if out.err != nil {
			t.Fatalf("wait err=%v", out.err)
		}
		var got struct {
			Name    string `json:"name"`
			Message string `json:"message"`
			Code    int    `json:"code"`
		}
		if err := json.Unmarshal(out.raw, &got); err != nil {
			t.Fatalf("decode: %v raw=%s", err, out.raw)
		}
		if got.Name != "TimeoutError" || got.Message != "The operation timed out." || got.Code != 23 {
			t.Fatalf("abort reason = %+v", got)
		}
		if clock.activeCount() != 0 {
			t.Fatal("timeout left active wait timer")
		}
	})

	t.Run("run completion cancels timeout timer and frees capacity", func(t *testing.T) {
		clock := newFakeTimerClock()
		rt := newClockRuntime(t, `
			let saved;
			var __PB_SSR__ = {
				arm() {
					saved = AbortSignal.timeout(100);
					return saved.aborted;
				},
				check() { return saved !== undefined && saved.aborted; }
			};
		`, clock, func(c *Config) {
			c.PoolSize = 1
			c.MaxRendersPerVM = 10
		})
		raw, err := rt.CallWithOptions(t.Context(), CallOptions{AllowPooledVM: true}, "arm")
		if err != nil || string(raw) != "false" {
			t.Fatalf("arm: %s err=%v", raw, err)
		}
		if clock.activeCount() != 0 {
			t.Fatal("sync run left active wait timer")
		}
		clock.advance(10 * time.Second)
		raw, err = rt.CallWithOptions(t.Context(), CallOptions{AllowPooledVM: true}, "check")
		if err != nil || string(raw) != "false" {
			t.Fatalf("check after advance: %s err=%v", raw, err)
		}
		if st := rt.Stats(); st.VMCreations != 1 {
			t.Fatalf("expected pooled reuse, stats=%+v", st)
		}

		rtCap := newClockRuntime(t, `
			var __PB_SSR__ = {
				async wait() {
					return await new Promise(resolve => {
						const signal = AbortSignal.timeout(25);
						signal.addEventListener("abort", () => {
							// Timeout fired frees its pending slot before listeners run.
							setTimeout(() => resolve("ok"), 0);
						});
					});
				}
			};
		`, clock, func(c *Config) { c.MaxPendingTimers = 1 })
		done := startCall(rtCap, "wait")
		clock.waitArmed(t)
		clock.advanceToNext()
		out := waitCall(t, done)
		if out.err != nil || string(out.raw) != `"ok"` {
			t.Fatalf("capacity timeout: %s err=%v", out.raw, out.err)
		}
	})
}

func TestStreamingTimersDuringPullsAndCancellation(t *testing.T) {
	clock := newFakeTimerClock()
	rt := newClockRuntime(t, `
		let lateFired = false;
		var __PB_SSR__ = {
			async consume() {
				const enc = new TextEncoder();
				const stream = new ReadableStream({
					start(controller) {
						controller.enqueue(enc.encode("a"));
						setTimeout(() => {
							controller.enqueue(enc.encode("b"));
							setTimeout(() => {
								controller.enqueue(enc.encode("c"));
								controller.close();
							}, 20);
						}, 10);
					}
				});
				const reader = stream.getReader();
				let out = "";
				for (;;) {
					const { done, value } = await reader.read();
					if (done) break;
					out += new TextDecoder().decode(value);
				}
				return out;
			},
			async cancelStream() {
				const enc = new TextEncoder();
				const stream = new ReadableStream({
					start(controller) {
						controller.enqueue(enc.encode("x"));
						setTimeout(() => {
							lateFired = true;
							controller.enqueue(enc.encode("late"));
							controller.close();
						}, 50);
						setInterval(() => { lateFired = true; }, 10);
					},
					cancel(reason) { globalThis.__cancelReason = String(reason); }
				});
				const reader = stream.getReader();
				const first = await reader.read();
				await reader.cancel("stop");
				return new TextDecoder().decode(first.value) + ":" + globalThis.__cancelReason;
			},
			late() { return lateFired; }
		};
	`, clock, func(c *Config) {
		c.PoolSize = 1
		c.MaxRendersPerVM = 10
	})
	done := startCall(rt, "consume")
	clock.waitArmed(t)
	clock.advanceToNext() // 10ms -> b
	clock.waitArmed(t)
	clock.advanceToNext() // 20ms -> c + close
	out := waitCall(t, done)
	if out.err != nil || string(out.raw) != `"abc"` {
		t.Fatalf("consume: %s err=%v", out.raw, out.err)
	}
	if clock.activeCount() != 0 {
		t.Fatal("stream finish left active wait timer")
	}

	raw, err := rt.CallWithOptions(t.Context(), CallOptions{AllowPooledVM: true}, "cancelStream")
	if err != nil || string(raw) != `"x:stop"` {
		t.Fatalf("cancelStream: %s err=%v", raw, err)
	}
	if clock.activeCount() != 0 {
		t.Fatal("stream cancellation left active wait timer")
	}
	clock.advance(10 * time.Second)
	raw, err = rt.CallWithOptions(t.Context(), CallOptions{AllowPooledVM: true}, "late")
	if err != nil || string(raw) != "false" {
		t.Fatalf("late after cancellation: %s err=%v", raw, err)
	}
}
