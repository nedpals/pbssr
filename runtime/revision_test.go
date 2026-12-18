package runtime_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"

	"github.com/dop251/goja"
	"github.com/nedpals/playground/pbssr/runtime"
)

func TestRejectedRevisionKeepsPool(t *testing.T) {
	failure := errors.New("init failed")
	for _, tt := range []struct{ phase, src, want string }{
		{"module", bundleV2, "init module"},
		{"hook", bundleV2, "init vm hook"},
		{"execute", "throw Error('bad build')", "execute bundle"},
		{"entry", "var other = {}", "global \"__PB_SSR__\" not found"},
	} {
		t.Run(tt.phase, func(t *testing.T) {
			files := fstest.MapFS{"entry": {Data: []byte(bundleV1)}}
			var created atomic.Int32
			var disposed [4]atomic.Int32
			r := runtime.New(runtime.Config{Execution: runtime.Pooled(),
				Bundle: runtime.BundleFS(files, "entry").WithDevReload(),
				Modules: []runtime.Module{runtime.ModuleFunc(func(v *runtime.VM) error {
					id := created.Add(1)
					v.OnDispose(func() { disposed[id].Add(1) })
					if id == 2 && tt.phase == "module" {
						return failure
					}
					return nil
				})},
				OnInitVM: func(*goja.Runtime) error {
					if created.Load() == 2 && tt.phase == "hook" {
						return failure
					}
					return nil
				},
			})
			defer r.Close()
			assertBundleVersion(t, r, 1)
			files["entry"] = &fstest.MapFile{Data: []byte(tt.src)}
			_, err := r.CallWithOptions(t.Context(), runtime.CallOptions{}, "version")
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("reload: %v", err)
			}
			if (tt.phase == "module" || tt.phase == "hook") && !errors.Is(err, failure) {
				t.Fatalf("lost cause: %v", err)
			}
			if st := r.Stats(); st.BundleReloads != 1 || st.IdleVMs != 1 || disposed[1].Load() != 0 || disposed[2].Load() != 1 {
				t.Fatalf("rejection: %+v disposed old=%d rejected=%d", st, disposed[1].Load(), disposed[2].Load())
			}
			files["entry"] = &fstest.MapFile{Data: []byte(bundleV1)}
			assertBundleVersion(t, r, 1)
			if created.Load() != 2 {
				t.Fatal("old VM was not reused")
			}
			files["entry"] = &fstest.MapFile{Data: []byte(bundleV2)}
			assertBundleVersion(t, r, 2)
			if st := r.Stats(); st.BundleReloads != 2 || disposed[1].Load() != 1 || disposed[2].Load() != 1 || disposed[3].Load() != 0 {
				t.Fatalf("replacement: %+v disposed old=%d rejected=%d", st, disposed[1].Load(), disposed[2].Load())
			}
		})
	}
}

func TestFailedFirstInitializationDoesNotPinSource(t *testing.T) {
	files := fstest.MapFS{"entry": {Data: []byte("var other = {}")}}
	r := runtime.New(runtime.Config{Execution: runtime.Pooled(), Bundle: runtime.BundleFS(files, "entry")})
	defer r.Close()
	if err := r.Warmup(t.Context(), 1); err == nil || r.Stats().BundleReloads != 0 {
		t.Fatalf("warmup: %v %+v", err, r.Stats())
	}
	files["entry"] = &fstest.MapFile{Data: []byte(bundleV1)}
	assertBundleVersion(t, r, 1)
	files["entry"] = &fstest.MapFile{Data: []byte(bundleV2)}
	assertBundleVersion(t, r, 1)
}

func TestSupersededCandidate(t *testing.T) {
	files := fstest.MapFS{"entry": {Data: []byte(bundleV1)}}
	entered, release := make(chan struct{}), make(chan struct{})
	var created, disposed atomic.Int32
	mod := runtime.ModuleFunc(func(v *runtime.VM) error {
		if created.Add(1) == 2 {
			v.OnDispose(func() { disposed.Add(1) })
			close(entered)
			<-release
		}
		return nil
	})
	r := runtime.New(runtime.Config{Bundle: runtime.BundleFS(files, "entry").WithDevReload(), Modules: []runtime.Module{mod}})
	defer r.Close()
	assertBundleVersion(t, r, 1)
	files["entry"] = &fstest.MapFile{Data: []byte(bundleV2)}
	done := make(chan error, 1)
	go func() {
		done <- r.Run(t.Context(), runtime.RunOptions{}, func(context.Context, *runtime.VM) error {
			t.Error("ran superseded candidate")
			return nil
		})
	}()
	<-entered
	files["entry"] = &fstest.MapFile{Data: []byte(bundleV1)}
	assertBundleVersion(t, r, 1)
	close(release)
	if err := <-done; err == nil || disposed.Load() != 1 || r.Stats().BundleReloads != 1 {
		t.Fatalf("run=%v disposed=%d stats=%+v", err, disposed.Load(), r.Stats())
	}
}

// Nested loads take loadMu. Stats and Close take mu. Neither initialization
// nor disposal may hold either lock, even while another owner is validating.
func TestCandidateHooksCanReloadAndClose(t *testing.T) {
	files := fstest.MapFS{"entry": {Data: []byte(bundleV1)}}
	entered, release := make(chan struct{}), make(chan struct{})
	var created, disposed atomic.Int32
	failure := errors.New("reject candidate")
	var r *runtime.Runtime
	mod := runtime.ModuleFunc(func(v *runtime.VM) error {
		id := created.Add(1)
		v.OnDispose(func() {
			r.Stats()
			disposed.Add(1)
			if id == 3 {
				if err := r.Warmup(t.Context(), 1); !errors.Is(err, runtime.ErrClosed) {
					t.Errorf("nested warmup: %v", err)
				}
			}
		})
		switch id {
		case 2:
			close(entered)
			<-release
		case 3:
			return failure
		case 4:
			return r.Close()
		}
		return nil
	})
	r = runtime.New(runtime.Config{Execution: runtime.Pooled(), Bundle: runtime.BundleFS(files, "entry").WithDevReload(), Modules: []runtime.Module{mod}})
	defer r.Close()
	assertBundleVersion(t, r, 1)
	files["entry"] = &fstest.MapFile{Data: []byte(bundleV2)}
	done := make(chan error, 1)
	go func() { done <- r.Warmup(t.Context(), 1) }()
	<-entered
	err := r.Warmup(t.Context(), 1)
	close(release)
	if !errors.Is(err, failure) {
		t.Fatalf("rejection: %v", err)
	}
	if err := <-done; !errors.Is(err, runtime.ErrClosed) {
		t.Fatalf("blocked warmup: %v", err)
	}
	if err := r.Shutdown(t.Context()); err != nil {
		t.Fatal(err)
	}
	if st := r.Stats(); st.BundleReloads != 1 || st.IdleVMs != 0 || disposed.Load() != 4 {
		t.Fatalf("closed: %+v disposed=%d", st, disposed.Load())
	}
}

func TestRevisionUsesContentDigest(t *testing.T) {
	files := fstest.MapFS{"entry": {Data: []byte(bundleV1)}}
	r := runtime.New(runtime.Config{Execution: runtime.Pooled(),
		Bundle: runtime.BundleFS(files, "entry").WithDevReload(),
	})
	defer r.Close()
	assertBundleVersion(t, r, 1)
	files["entry"] = &fstest.MapFile{Data: []byte(bundleV2)}
	assertBundleVersion(t, r, 2) // same size and mtime still reloads on changed bytes
	files["entry"] = &fstest.MapFile{Data: []byte("throw Error('bad build')")}
	if err := r.Warmup(t.Context(), 1); err == nil || !strings.Contains(err.Error(), "bad build") {
		t.Fatalf("bad reload: %v", err)
	}
	delete(files, "entry")
	if _, err := r.Call(t.Context(), "version"); !errors.Is(err, runtime.ErrBundleNotFound) {
		t.Fatalf("missing bundle: %v", err)
	}
	if st := r.Stats(); st.IdleVMs != 1 || st.BundleReloads != 2 {
		t.Fatalf("lost old state: %+v", st)
	}
	files["entry"] = &fstest.MapFile{Data: []byte(bundleV2 + " ")}
	assertBundleVersion(t, r, 2)
}

func TestValidateRevision(t *testing.T) {
	files := fstest.MapFS{}
	var disposed atomic.Int32
	mod := runtime.ModuleFunc(func(v *runtime.VM) error {
		v.OnDispose(func() { disposed.Add(1) })
		v.OnRunStart(func(context.Context) error { t.Error("unexpected run"); return nil })
		return nil
	})
	r := runtime.New(runtime.Config{Bundle: runtime.BundleFS(files, "entry").WithDevReload(), GlobalName: "App", Modules: []runtime.Module{mod}})
	defer r.Close()
	if r.Revision() != 0 {
		t.Fatal("published during construction")
	}
	files["entry"] = &fstest.MapFile{Data: []byte(bundleV1)}
	if err := r.Validate(t.Context()); err == nil || !strings.Contains(err.Error(), `global "App" not found`) || r.Revision() != 0 {
		t.Fatalf("wrong global: %v revision=%d", err, r.Revision())
	}
	const first = "var App = function() { throw Error('do not invoke') }"
	for i, tc := range []struct {
		src      string
		revision int64
		fails    bool
	}{
		{first, 1, false},
		{first, 1, false},
		{"var App = null", 1, true},
		{"var App = {}", 2, false},
		{first, 3, false},
	} {
		files["entry"] = &fstest.MapFile{Data: []byte(tc.src)}
		err := r.Validate(t.Context())
		if (err != nil) != tc.fails || r.Revision() != tc.revision || disposed.Load() != int32(i+2) {
			t.Fatalf("Validate(%q)=%v revision=%d disposed=%d", tc.src, err, r.Revision(), disposed.Load())
		}
		if st := r.Stats(); st.IdleVMs != 0 || st.TotalRenders != 0 || st.BundleReloads != tc.revision {
			t.Fatalf("Validate stats: %+v", st)
		}
	}
	if err := r.Shutdown(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := r.Validate(t.Context()); err != runtime.ErrClosed || r.Revision() != 0 {
		t.Fatalf("closed: %v revision=%d", err, r.Revision())
	}
}

func TestValidateCancellationPreservesRevision(t *testing.T) {
	files := fstest.MapFS{"entry": {Data: []byte(bundleV1)}}
	started := make(chan struct{})
	var disposed atomic.Int32
	mod := runtime.ModuleFunc(func(v *runtime.VM) error {
		v.OnDispose(func() { disposed.Add(1) })
		return v.Goja().Set("started", func() { close(started) })
	})
	r := runtime.New(runtime.Config{Execution: runtime.Pooled(), Bundle: runtime.BundleFS(files, "entry").WithDevReload(), Modules: []runtime.Module{mod}})
	defer r.Close()
	assertBundleVersion(t, r, 1)
	files["entry"] = &fstest.MapFile{Data: []byte("started(); for (;;) {}")}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- r.Validate(ctx) }()
	select {
	case <-started:
	case err := <-done:
		t.Fatalf("before cancellation: %v", err)
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) || disposed.Load() != 1 || r.Revision() != 1 || r.Stats().IdleVMs != 1 {
		t.Fatalf("validation=%v disposed=%d stats=%+v", err, disposed.Load(), r.Stats())
	}
	files["entry"] = &fstest.MapFile{Data: []byte(bundleV1)}
	assertBundleVersion(t, r, 1)
}

func TestCheckedRevision(t *testing.T) {
	files := fstest.MapFS{}
	r := runtime.New(runtime.Config{Bundle: runtime.BundleFS(files, "entry").WithDevReload()})
	defer r.Close()
	for _, tc := range []struct {
		src                   string
		want, active, created int64
	}{
		{"var other = {}", 0, 0, 0},
		{bundleV1, 1, 1, 1},
		{bundleV1, 1, 1, 1},
		{"throw Error('broken')", 0, 1, 1},
		{bundleV1, 1, 1, 1},
		{bundleV2, 2, 2, 2},
	} {
		files["entry"] = &fstest.MapFile{Data: []byte(tc.src)}
		rev, err := r.CheckedRevision(t.Context())
		if rev != tc.want || (err != nil) != (tc.want == 0) || r.Revision() != tc.active || r.Stats().VMCreations != tc.created {
			t.Fatalf("check %q: revision=%d err=%v stats=%+v", tc.src, rev, err, r.Stats())
		}
	}
	r.Close()
	if rev, err := r.CheckedRevision(t.Context()); rev != 0 || !errors.Is(err, runtime.ErrClosed) {
		t.Fatalf("closed: %d %v", rev, err)
	}
}

func TestValidateEntryBeforePublication(t *testing.T) {
	files := fstest.MapFS{"entry": {Data: []byte(bundleV1)}}
	var disposed int
	r := runtime.New(runtime.Config{Execution: runtime.Pooled(),
		Bundle: runtime.BundleFS(files, "entry").WithDevReload(),
		Modules: []runtime.Module{runtime.ModuleFunc(func(v *runtime.VM) error {
			v.OnDispose(func() { disposed++ })
			return nil
		})},
	})
	defer r.Close()
	assertBundleVersion(t, r, 1)
	for i, src := range []string{
		"var __PB_SSR__ = { version() {}, other: false }",
		"var __PB_SSR__ = { version() {}, get other() { throw Error('bad getter') } }",
	} {
		files["entry"] = &fstest.MapFile{Data: []byte(src)}
		if err := r.ValidateEntry(t.Context(), []string{"version"}, []string{"other"}); err == nil {
			t.Fatal("accepted invalid entry")
		}
		if st := r.Stats(); st.IdleVMs != 1 || st.BundleReloads != 1 || disposed != i+1 {
			t.Fatalf("rejected entry: %+v disposed=%d", st, disposed)
		}
	}
	files["entry"] = &fstest.MapFile{Data: []byte(bundleV1)}
	assertBundleVersion(t, r, 1)
	if err := r.ValidateEntry(t.Context(), []string{"missing"}); err == nil {
		t.Fatal("skipped check on published revision")
	}
	if err := r.ValidateEntry(t.Context(), []string{"", "version"}); err != nil {
		t.Fatal(err)
	}
}

func TestValidateEntryConcurrentRequirements(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	var initialized atomic.Int32
	r := runtime.New(runtime.Config{
		Bundle: runtime.BundleBytes("entry.js", []byte(bundleV1)),
		OnInitVM: func(*goja.Runtime) error {
			if initialized.Add(1) == 1 {
				close(entered)
				<-release
			}
			return nil
		},
	})
	defer r.Close()
	done := make(chan error, 1)
	go func() { done <- r.ValidateEntry(t.Context(), []string{"missing"}) }()
	select {
	case <-entered:
	case err := <-done:
		t.Fatalf("validation ended before initialization: %v", err)
	}
	// The other owner can publish the same candidate under its own contract.
	err := r.ValidateEntry(t.Context(), []string{"version"})
	close(release)
	firstErr := <-done
	if err != nil || firstErr == nil || !strings.Contains(firstErr.Error(), "missing") || r.Revision() != 1 {
		t.Fatalf("version=%v missing=%v revision=%d", err, firstErr, r.Revision())
	}
}

func TestGenericRuntimeAndNewWithEntryCheck(t *testing.T) {
	t.Run("standalone runtime allows plain global object", func(t *testing.T) {
		files := fstest.MapFS{"entry": {Data: []byte(`var __PB_SSR__ = {}`)}}
		r := runtime.New(runtime.Config{Execution: runtime.Pooled(), Bundle: runtime.BundleFS(files, "entry").WithDevReload()})
		defer r.Close()
		ctx := t.Context()
		if err := r.Warmup(ctx, 1); err != nil {
			t.Fatalf("Warmup: %v", err)
		}
		if rev, err := r.CheckedRevision(ctx); err != nil || rev != 1 {
			t.Fatalf("CheckedRevision: %d %v", rev, err)
		}
		if err := r.Run(ctx, runtime.RunOptions{}, func(_ context.Context, v *runtime.VM) error {
			if v.Entry() == nil {
				t.Fatal("nil entry")
			}
			return nil
		}); err != nil {
			t.Fatalf("Run: %v", err)
		}
		if st := r.Stats(); st.VMCreations != 1 || st.IdleVMs != 1 {
			t.Fatalf("expected single VM without duplicate validation: %+v", st)
		}
	})

	t.Run("entry check runs outside locks without duplicate VM", func(t *testing.T) {
		files := fstest.MapFS{"entry": {Data: []byte(`var __PB_SSR__ = { work() { return "ok"; } }`)}}
		var r *runtime.Runtime
		var methods []string
		var disposed atomic.Int32
		check := func(obj *goja.Object, method string) error {
			// Stats and Revision acquire mu; calling them here verifies check runs unlocked.
			_ = r.Stats()
			_ = r.Revision()
			methods = append(methods, method)
			if _, ok := goja.AssertFunction(obj.Get("work")); !ok {
				return errors.New("missing work")
			}
			return nil
		}
		r = runtime.NewWithEntryCheck(runtime.Config{Execution: runtime.Pooled(),
			Bundle: runtime.BundleFS(files, "entry").WithDevReload(),
			Modules: []runtime.Module{runtime.ModuleFunc(func(v *runtime.VM) error {
				v.OnDispose(func() {
					_ = r.Stats()
					disposed.Add(1)
				})
				return nil
			})},
		}, check)
		defer r.Close()
		ctx := t.Context()

		if err := r.Warmup(ctx, 1); err != nil {
			t.Fatalf("Warmup: %v", err)
		}
		if st := r.Stats(); st.VMCreations != 1 || st.IdleVMs != 1 || st.BundleReloads != 1 || disposed.Load() != 0 {
			t.Fatalf("warmup stats: %+v disposed=%d", st, disposed.Load())
		}

		// Invalid reload via Call passes method name and preserves standby pool.
		files["entry"] = &fstest.MapFile{Data: []byte(`var __PB_SSR__ = { work: false }`)}
		if _, err := r.Call(ctx, "work"); err == nil || !strings.Contains(err.Error(), "missing work") {
			t.Fatalf("expected rejection, got %v", err)
		}
		if st := r.Stats(); st.VMCreations != 2 || st.IdleVMs != 1 || st.BundleReloads != 1 || disposed.Load() != 1 {
			t.Fatalf("rejection stats: %+v disposed=%d", st, disposed.Load())
		}
		if len(methods) != 2 || methods[0] != "" || methods[1] != "work" {
			t.Fatalf("unexpected methods: %v", methods)
		}

		// Valid reload via Call publishes in one VM without duplicate validation.
		files["entry"] = &fstest.MapFile{Data: []byte(`var __PB_SSR__ = { work() { return "v2"; } }`)}
		got, err := runtime.CallWithOptions[string](r, ctx, runtime.CallOptions{}, "work")
		if err != nil || got != "v2" {
			t.Fatalf("reload Call: %q %v", got, err)
		}
		if st := r.Stats(); st.VMCreations != 3 || st.IdleVMs != 1 || st.BundleReloads != 2 || disposed.Load() != 2 {
			t.Fatalf("reload stats: %+v disposed=%d", st, disposed.Load())
		}
	})
}

func TestDevReloadSameSizeSameMtime(t *testing.T) {
	path := filepath.Join(t.TempDir(), "entry.cjs")
	const src1 = `var __PB_SSR__ = { version() { return 1; } };`
	const src2 = `var __PB_SSR__ = { version() { return 2; } };`
	if len(src1) != len(src2) {
		t.Fatalf("test setup error: len(src1)=%d != len(src2)=%d", len(src1), len(src2))
	}
	if err := os.WriteFile(path, []byte(src1), 0600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	mtime := info.ModTime()

	r := runtime.New(runtime.Config{
		Execution: runtime.Pooled(),
		Bundle:    runtime.BundleFile(path).WithDevReload(),
	})
	defer r.Close()

	assertBundleVersion(t, r, 1)
	if rev, err := r.CheckedRevision(t.Context()); err != nil || rev != 1 {
		t.Fatalf("unchanged CheckedRevision: rev=%d err=%v", rev, err)
	}

	if err := os.WriteFile(path, []byte(src2), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, mtime, mtime); err != nil {
		t.Fatal(err)
	}

	rev, err := r.CheckedRevision(t.Context())
	if err != nil || rev != 2 {
		t.Fatalf("same-size same-mtime CheckedRevision: rev=%d err=%v", rev, err)
	}
	assertBundleVersion(t, r, 2)
}

func TestDevReloadEmptyAndOversizedKeepPublishedState(t *testing.T) {
	path := filepath.Join(t.TempDir(), "entry.cjs")
	if err := os.WriteFile(path, []byte(bundleV1), 0600); err != nil {
		t.Fatal(err)
	}
	r := runtime.New(runtime.Config{
		Execution: runtime.Pooled(),
		Bundle:    runtime.BundleFile(path).WithDevReload(),
	})
	defer r.Close()

	assertBundleVersion(t, r, 1)
	before := r.Stats()

	if err := os.Truncate(path, 0); err != nil {
		t.Fatal(err)
	}
	if rev, err := r.CheckedRevision(t.Context()); rev != 0 || err == nil || !strings.Contains(err.Error(), "empty bundle") {
		t.Fatalf("empty bundle CheckedRevision: rev=%d err=%v", rev, err)
	}
	if st := r.Stats(); r.Revision() != 1 || st.IdleVMs != 1 || st.VMCreations != before.VMCreations {
		t.Fatalf("empty bundle corrupted published state: rev=%d stats=%+v", r.Revision(), st)
	}

	if err := os.Truncate(path, bundleLimit+1); err != nil {
		t.Fatal(err)
	}
	if rev, err := r.CheckedRevision(t.Context()); rev != 0 || !errors.Is(err, runtime.ErrBundleTooLarge) {
		t.Fatalf("oversized bundle CheckedRevision: rev=%d err=%v", rev, err)
	}
	if st := r.Stats(); r.Revision() != 1 || st.IdleVMs != 1 || st.VMCreations != before.VMCreations {
		t.Fatalf("oversized bundle corrupted published state: rev=%d stats=%+v", r.Revision(), st)
	}

	if err := os.WriteFile(path, []byte(bundleV1), 0600); err != nil {
		t.Fatal(err)
	}
	if rev, err := r.CheckedRevision(t.Context()); err != nil || rev != 1 {
		t.Fatalf("restored bundle CheckedRevision: rev=%d err=%v", rev, err)
	}
	if st := r.Stats(); st.VMCreations != before.VMCreations {
		t.Fatalf("restored original bytes created extra VM: before=%+v after=%+v", before, st)
	}
}
