package runtime_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dop251/goja"
	"github.com/nedpals/playground/pbssr/runtime"
)

type safeBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *safeBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *safeBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type eventCapture struct {
	mu     sync.Mutex
	events []runtime.DecisionEvent
}

func (c *eventCapture) observe(_ context.Context, ev runtime.DecisionEvent) {
	c.mu.Lock()
	c.events = append(c.events, ev)
	c.mu.Unlock()
}

func (c *eventCapture) snapshot() []runtime.DecisionEvent {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]runtime.DecisionEvent, len(c.events))
	copy(out, c.events)
	return out
}

func (c *eventCapture) has(kind runtime.DecisionEventKind, outcome, reason string) bool {
	for _, ev := range c.snapshot() {
		if ev.Event == kind && ev.Outcome == outcome && (reason == "" || ev.Reason == reason) {
			return true
		}
	}
	return false
}

func TestObserverSlogAndCombine(t *testing.T) {
	if runtime.NewSlogObserver(nil) != nil {
		t.Fatal("NewSlogObserver(nil) must return nil")
	}
	if runtime.NewSlogObserverWithLevel(nil, slog.LevelDebug) != nil {
		t.Fatal("NewSlogObserverWithLevel(nil, ...) must return nil")
	}
	if runtime.CombineObservers(nil, nil) != nil {
		t.Fatal("CombineObservers(nil, nil) must return nil")
	}
	runtime.EmitDecision(context.Background(), nil, runtime.DecisionEvent{Event: runtime.EventLifecycle, Outcome: "closed"})

	if got := runtime.SanitizeHTTPMethod("get"); got != "GET" {
		t.Fatalf("SanitizeHTTPMethod(get) = %q, want GET", got)
	}
	if got := runtime.SanitizeHTTPMethod("SENTINEL_METHOD_TOKEN"); got != "OTHER" {
		t.Fatalf("SanitizeHTTPMethod(custom) = %q, want OTHER", got)
	}
	if got := runtime.SanitizeHTTPMethod(""); got != "" {
		t.Fatalf("SanitizeHTTPMethod('') = %q, want ''", got)
	}

	var buf safeBuffer
	logger := slog.New(slog.NewJSONHandler(&buf, nil))
	var first, second eventCapture
	mutator := func(ctx context.Context, ev runtime.DecisionEvent) {
		first.observe(ctx, ev)
		if len(ev.Reasons) > 0 {
			ev.Reasons[0] = "MUTATED"
		}
	}
	combined := runtime.CombineObservers(nil, mutator, second.observe, runtime.NewSlogObserver(logger))
	runtime.EmitDecision(context.Background(), combined, runtime.DecisionEvent{
		Event:      runtime.EventFetchDecision,
		Outcome:    "denied",
		Reason:     "policy_denied",
		Reasons:    []string{"policy_denied"},
		Revision:   3,
		StatusCode: 403,
		Method:     "SENTINEL_METHOD_LEAK",
		TargetKind: "outbound",
	})

	secEvents := second.snapshot()
	if len(secEvents) != 1 || len(secEvents[0].Reasons) != 1 || secEvents[0].Reasons[0] != "policy_denied" {
		t.Fatalf("slice mutation leaked across observers: %+v", secEvents)
	}
	if secEvents[0].Method != "OTHER" {
		t.Fatalf("untrusted method was not sanitized: %q", secEvents[0].Method)
	}

	raw := buf.String()
	if strings.Contains(raw, "SENTINEL_METHOD_LEAK") {
		t.Fatalf("slog output leaked custom HTTP method: %s", raw)
	}
	var record map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(raw)), &record); err != nil {
		t.Fatalf("unmarshal slog JSON: %v (%q)", err, raw)
	}
	if record["event"] != "fetch_decision" || record["outcome"] != "denied" || record["reason"] != "policy_denied" ||
		record["target_kind"] != "outbound" || record["method"] != "OTHER" || record["revision"] != float64(3) ||
		record["status_code"] != float64(403) {
		t.Fatalf("unexpected slog JSON record: %+v", record)
	}

	// Level filtering: Debug observer on Info-only handler emits nothing.
	var debugBuf safeBuffer
	debugObs := runtime.NewSlogObserverWithLevel(slog.New(slog.NewJSONHandler(&debugBuf, nil)), slog.LevelDebug)
	runtime.EmitDecision(context.Background(), debugObs, runtime.DecisionEvent{Event: runtime.EventLifecycle, Outcome: "vm_created"})
	if debugBuf.String() != "" {
		t.Fatalf("expected Debug observer to be filtered by Info handler, got %q", debugBuf.String())
	}
}

func TestLifecycleObserverEvents(t *testing.T) {
	dir := t.TempDir()
	bundlePath := filepath.Join(dir, "entry.cjs")

	var cap eventCapture
	var logBuf safeBuffer
	obs := runtime.CombineObservers(cap.observe, runtime.NewSlogObserver(slog.New(slog.NewJSONHandler(&logBuf, nil))))

	checkEntry := func(obj *goja.Object, _ string) error {
		if _, ok := goja.AssertFunction(obj.Get("render")); !ok {
			return errors.New("missing render")
		}
		return nil
	}

	rt := runtime.NewWithEntryCheck(runtime.Config{
		Bundle:          runtime.BundleFile(bundlePath).WithDevReload(),
		PoolSize:        2,
		MaxRendersPerVM: 2,
		MaxIdleTime:     40 * time.Millisecond,
		Observer:        obs,
	}, checkEntry)

	// 1. Missing bundle -> revision_rejected (bundle_not_found)
	if err := rt.Validate(context.Background()); !errors.Is(err, runtime.ErrBundleNotFound) {
		t.Fatalf("expected ErrBundleNotFound, got %v", err)
	}
	if !cap.has(runtime.EventLifecycle, "revision_rejected", "bundle_not_found") {
		t.Fatalf("missing bundle_not_found event: %+v", cap.snapshot())
	}

	// 2. Syntax error -> revision_rejected (compile_error)
	if err := os.WriteFile(bundlePath, []byte(`const x = await 1;`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := rt.Validate(context.Background()); err == nil {
		t.Fatal("expected compile error")
	}
	if !cap.has(runtime.EventLifecycle, "revision_rejected", "compile_error") {
		t.Fatalf("missing compile_error event: %+v", cap.snapshot())
	}

	// 3. Missing global -> revision_rejected (missing_global)
	if err := os.WriteFile(bundlePath, []byte(`const ok = 1;`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := rt.Validate(context.Background()); err == nil {
		t.Fatal("expected missing global error")
	}
	if !cap.has(runtime.EventLifecycle, "revision_rejected", "missing_global") {
		t.Fatalf("missing missing_global event: %+v", cap.snapshot())
	}

	// 4. Invalid entry -> revision_rejected (entry_invalid)
	if err := os.WriteFile(bundlePath, []byte(`globalThis.__PB_SSR__ = {};`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := rt.Validate(context.Background()); err == nil {
		t.Fatal("expected entry check error")
	}
	if !cap.has(runtime.EventLifecycle, "revision_rejected", "entry_invalid") {
		t.Fatalf("missing entry_invalid event: %+v", cap.snapshot())
	}

	// 5. Valid initial bundle -> vm_created, revision_published(initial, rev=1), vm_retired(validation_complete)
	if err := os.WriteFile(bundlePath, []byte(`globalThis.__PB_SSR__ = { render(x) { return "v1:" + x; } };`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := rt.Validate(context.Background()); err != nil {
		t.Fatalf("Validate v1 failed: %v", err)
	}
	if !cap.has(runtime.EventLifecycle, "vm_created", "validation") {
		t.Fatalf("missing vm_created/validation: %+v", cap.snapshot())
	}
	if !cap.has(runtime.EventLifecycle, "revision_published", "initial") {
		t.Fatalf("missing revision_published/initial: %+v", cap.snapshot())
	}
	if !cap.has(runtime.EventLifecycle, "vm_retired", "validation_complete") {
		t.Fatalf("missing vm_retired/validation_complete: %+v", cap.snapshot())
	}

	// 6. Fresh VM run -> vm_created(fresh_vm) + vm_retired(fresh_vm)
	if _, err := rt.CallWithOptions(context.Background(), runtime.CallOptions{}, "render", "a"); err != nil {
		t.Fatal(err)
	}
	if !cap.has(runtime.EventLifecycle, "vm_created", "fresh_vm") || !cap.has(runtime.EventLifecycle, "vm_retired", "fresh_vm") {
		t.Fatalf("missing fresh_vm lifecycle events: %+v", cap.snapshot())
	}

	// 7. Pooled runs hitting MaxRendersPerVM=2 -> vm_retired(max_renders)
	for range 2 {
		if _, err := rt.CallWithOptions(context.Background(), runtime.CallOptions{AllowPooledVM: true}, "render", "pooled"); err != nil {
			t.Fatal(err)
		}
	}
	if !cap.has(runtime.EventLifecycle, "vm_retired", "max_renders") {
		t.Fatalf("missing vm_retired/max_renders: %+v", cap.snapshot())
	}

	// 8. Warmup + idle expiration -> vm_created(warmup) + vm_retired(idle_expired)
	if err := rt.Warmup(context.Background(), 1); err != nil {
		t.Fatal(err)
	}
	if !cap.has(runtime.EventLifecycle, "vm_created", "warmup") {
		t.Fatalf("missing vm_created/warmup: %+v", cap.snapshot())
	}
	time.Sleep(60 * time.Millisecond)
	if _, err := rt.CallWithOptions(context.Background(), runtime.CallOptions{AllowPooledVM: true}, "render", "after-idle"); err != nil {
		t.Fatal(err)
	}
	if !cap.has(runtime.EventLifecycle, "vm_retired", "idle_expired") {
		t.Fatalf("missing vm_retired/idle_expired: %+v", cap.snapshot())
	}

	// 9. Reload -> revision_published(reloaded, rev=2) + vm_retired(revision_superseded)
	if err := os.WriteFile(bundlePath, []byte(`globalThis.__PB_SSR__ = { render(x) { return "v2:" + x; } };`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := rt.CallWithOptions(context.Background(), runtime.CallOptions{AllowPooledVM: true}, "render", "v2"); err != nil {
		t.Fatal(err)
	}
	if !cap.has(runtime.EventLifecycle, "revision_published", "reloaded") {
		t.Fatalf("missing revision_published/reloaded: %+v", cap.snapshot())
	}
	if !cap.has(runtime.EventLifecycle, "vm_retired", "revision_superseded") {
		t.Fatalf("missing vm_retired/revision_superseded: %+v", cap.snapshot())
	}

	// 10. Shutdown -> closed + vm_retired(closed)
	if err := rt.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	// Second Close is idempotent and must not duplicate closed event.
	if err := rt.Close(); err != nil {
		t.Fatal(err)
	}
	closedCount := 0
	for _, ev := range cap.snapshot() {
		if ev.Event == runtime.EventLifecycle && ev.Outcome == "closed" {
			closedCount++
		}
	}
	if closedCount != 1 {
		t.Fatalf("expected exactly 1 closed event, got %d", closedCount)
	}
	if !cap.has(runtime.EventLifecycle, "vm_retired", "closed") {
		t.Fatalf("missing vm_retired/closed: %+v", cap.snapshot())
	}

	// Verify slog JSON output also captured lifecycle events.
	logs := logBuf.String()
	for _, want := range []string{`"event":"lifecycle"`, `"outcome":"revision_published"`, `"outcome":"revision_rejected"`, `"outcome":"vm_created"`, `"outcome":"vm_retired"`, `"outcome":"closed"`} {
		if !strings.Contains(logs, want) {
			t.Fatalf("slog output missing %s:\n%s", want, logs)
		}
	}
}

func TestLifecycleObserverReentrantAndRedaction(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "SENTINEL_SECRET_DIR")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	bundlePath := filepath.Join(dir, "SENTINEL_BUNDLE_NAME.cjs")
	source := `globalThis.__PB_SSR__ = {
		run(arg) {
			if (arg && arg.fail) {
				const err = new Error("SENTINEL_JS_ERR:" + arg.secret);
				err.stack = "SENTINEL_JS_STACK";
				throw err;
			}
			return "SENTINEL_SOURCE_OUTPUT:" + (arg && arg.secret);
		}
	};`
	if err := os.WriteFile(bundlePath, []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}

	var cap eventCapture
	var logBuf safeBuffer
	var rt *runtime.Runtime
	obs := runtime.CombineObservers(
		func(ctx context.Context, ev runtime.DecisionEvent) {
			cap.observe(ctx, ev)
			// Re-entrant inspection must never deadlock.
			if rt != nil {
				_ = rt.Stats()
				_ = rt.Revision()
			}
		},
		runtime.NewSlogObserver(slog.New(slog.NewJSONHandler(&logBuf, nil))),
	)

	rt = runtime.New(runtime.Config{
		Bundle:   runtime.BundleFile(bundlePath).WithDevReload(),
		PoolSize: 2,
		Observer: obs,
	})

	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			if idx%2 == 0 {
				_, _ = rt.CallWithOptions(context.Background(), runtime.CallOptions{}, "run", map[string]any{
					"secret": "SENTINEL_JS_ARG",
					"fail":   true,
				})
			} else {
				_, _ = rt.Call(context.Background(), "run", map[string]any{
					"secret": "SENTINEL_JS_ARG",
				})
			}
		}(i)
	}
	wg.Wait()
	if err := rt.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}

	eventsJSON, err := json.Marshal(cap.snapshot())
	if err != nil {
		t.Fatal(err)
	}
	combined := string(eventsJSON) + "\n" + logBuf.String()
	for _, sentinel := range []string{
		"SENTINEL_SECRET_DIR",
		"SENTINEL_BUNDLE_NAME",
		"SENTINEL_JS_ERR",
		"SENTINEL_JS_STACK",
		"SENTINEL_JS_ARG",
		"SENTINEL_SOURCE_OUTPUT",
	} {
		if strings.Contains(combined, sentinel) {
			t.Fatalf("lifecycle observer or slog leaked %q:\n%s", sentinel, combined)
		}
	}
}

type observerTraceKey struct{}
type observerSecretKey struct{}

type traceSlogHandler struct {
	mu          sync.Mutex
	enabledSeen []string
	lines       []string
}

func (h *traceSlogHandler) Enabled(ctx context.Context, _ slog.Level) bool {
	trace, _ := ctx.Value(observerTraceKey{}).(string)
	h.mu.Lock()
	h.enabledSeen = append(h.enabledSeen, trace)
	h.mu.Unlock()
	return true
}

func (h *traceSlogHandler) Handle(ctx context.Context, record slog.Record) error {
	trace, _ := ctx.Value(observerTraceKey{}).(string)
	var parts []string
	record.Attrs(func(attr slog.Attr) bool {
		parts = append(parts, attr.Key+"="+attr.Value.String())
		return true
	})
	h.mu.Lock()
	h.lines = append(h.lines, fmt.Sprintf("trace=%s msg=%s %s", trace, record.Message, strings.Join(parts, " ")))
	h.mu.Unlock()
	return nil
}

func (h *traceSlogHandler) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *traceSlogHandler) WithGroup(string) slog.Handler      { return h }

func (h *traceSlogHandler) snapshot() ([]string, []string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.enabledSeen...), append([]string(nil), h.lines...)
}

func TestObserverContextPropagationAndSlogHandler(t *testing.T) {
	base := context.WithValue(context.Background(), observerTraceKey{}, "TRACE-RUNTIME-SAFE")
	base = context.WithValue(base, observerSecretKey{}, "SENTINEL_OBSERVER_CONTEXT_SECRET")

	var mu sync.Mutex
	var contexts []context.Context
	var events []runtime.DecisionEvent
	handler := &traceSlogHandler{}
	obs := runtime.CombineObservers(
		func(ctx context.Context, ev runtime.DecisionEvent) {
			mu.Lock()
			contexts = append(contexts, ctx)
			events = append(events, ev)
			mu.Unlock()
		},
		runtime.NewSlogObserverWithLevel(slog.New(handler), slog.LevelInfo),
	)
	rt := runtime.New(runtime.Config{
		Bundle:   runtime.BundleBytes("context.cjs", []byte(`globalThis.__PB_SSR__ = { run() { return "ok"; } };`)),
		Observer: obs,
	})
	if err := rt.Validate(base); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if _, err := runtime.CallWithOptions[string](rt, base, runtime.CallOptions{}, "run"); err != nil {
		t.Fatalf("Call: %v", err)
	}
	if err := rt.Shutdown(base); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(events) == 0 {
		t.Fatal("expected decision events")
	}
	for i, ctx := range contexts {
		if ctx == nil {
			t.Fatalf("event %d received nil context", i)
		}
		trace, _ := ctx.Value(observerTraceKey{}).(string)
		if events[i].Outcome == "closed" && events[i].Event == runtime.EventLifecycle {
			// Close has no caller context; it intentionally uses the documented
			// background lifecycle context.
			continue
		}
		if trace != "TRACE-RUNTIME-SAFE" {
			t.Fatalf("event %d lost safe trace context: %q", i, trace)
		}
	}
	enabled, lines := handler.snapshot()
	if len(enabled) == 0 || len(lines) == 0 {
		t.Fatalf("custom slog handler did not receive calls: enabled=%v lines=%v", enabled, lines)
	}
	for _, trace := range enabled {
		if trace != "TRACE-RUNTIME-SAFE" && trace != "" {
			t.Fatalf("Enabled received trace %q", trace)
		}
	}
	for _, line := range lines {
		if !strings.Contains(line, "msg=pbssr decision") {
			t.Fatalf("slog line missing decision message: %q", line)
		}
		if !strings.Contains(line, "trace=TRACE-RUNTIME-SAFE") && !strings.Contains(line, "outcome=closed") {
			t.Fatalf("slog line missing safe context correlation: %q", line)
		}
		if strings.Contains(line, "SENTINEL_OBSERVER_CONTEXT_SECRET") {
			t.Fatalf("slog line leaked arbitrary context value: %q", line)
		}
	}
	eventJSON, err := json.Marshal(events)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(eventJSON), "SENTINEL_OBSERVER_CONTEXT_SECRET") || strings.Contains(strings.Join(lines, "\n"), "SENTINEL_OBSERVER_CONTEXT_SECRET") {
		t.Fatalf("observer output leaked arbitrary context value")
	}
}

func TestObserverContextCancellationAndNilNormalization(t *testing.T) {
	entered := make(chan struct{})
	var mu sync.Mutex
	var cancelledContexts int
	obs := func(ctx context.Context, ev runtime.DecisionEvent) {
		if ctx == nil {
			t.Errorf("nil context for %+v", ev)
			return
		}
		if errors.Is(ctx.Err(), context.Canceled) {
			mu.Lock()
			cancelledContexts++
			mu.Unlock()
		}
	}
	rt := newTestRuntime(t, `globalThis.__PB_SSR__ = {};`, func(c *runtime.Config) {
		c.Observer = obs
	})
	ctx, cancel := context.WithCancel(context.WithValue(context.Background(), observerTraceKey{}, "TRACE-CANCEL"))
	done := make(chan error, 1)
	go func() {
		done <- rt.Run(ctx, runtime.RunOptions{}, func(runCtx context.Context, _ *runtime.VM) error {
			close(entered)
			<-runCtx.Done()
			return runCtx.Err()
		})
	}()
	<-entered
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("Run = %v, want context.Canceled", err)
	}
	mu.Lock()
	gotCancelled := cancelledContexts
	mu.Unlock()
	if gotCancelled == 0 {
		t.Fatal("cancellation context did not propagate to lifecycle observer")
	}
	if err := rt.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}

	var got context.Context
	runtime.EmitDecision(nil, func(ctx context.Context, _ runtime.DecisionEvent) {
		got = ctx
	}, runtime.DecisionEvent{Event: runtime.EventLifecycle, Outcome: "closed"})
	if got == nil {
		t.Fatal("EmitDecision normalized nil ctx to nil")
	}
}

func TestPanickingObserverDoesNotInterruptShutdown(t *testing.T) {
	disposed := make(chan struct{})
	r := newTestRuntime(t, `globalThis.__PB_SSR__ = {};`, func(c *runtime.Config) {
		c.PoolSize = 1
		c.Modules = []runtime.Module{
			runtime.ModuleFunc(func(v *runtime.VM) error {
				v.OnDispose(func() { close(disposed) })
				return nil
			}),
		}
		c.Observer = func(_ context.Context, ev runtime.DecisionEvent) {
			if ev.Outcome == "closed" || ev.Outcome == "vm_retired" {
				panic("observer failed")
			}
		}
	})
	if err := r.Warmup(t.Context(), 1); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if err := r.Shutdown(ctx); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	select {
	case <-disposed:
	default:
		t.Fatal("shutdown skipped idle VM cleanup")
	}
}
