package pbssr

import (
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"testing/synctest"
	"time"

	"github.com/dop251/goja"
	"github.com/nedpals/playground/pbssr/runtime"
)

func writeCacheBundle(t *testing.T, path, version string) {
	t.Helper()
	// Different sizes make the rendered bytes easy to distinguish.
	src := fmt.Sprintf(`globalThis.__PB_SSR__ = {fetch(){ return new Response(%q) }}`, version)
	if version == "broken" {
		src = `throw Error("bad candidate")`
	}
	if err := os.WriteFile(path, []byte(src), 0600); err != nil {
		t.Fatal(err)
	}
}

func checkCachePage(t *testing.T, c *ResponseCache, status CacheStatus, body string) {
	t.Helper()
	res, got, err := c.FetchWithStatus(httptest.NewRequest("GET", "/page", nil), FetchOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if b := readBodyString(t, res); got != status || b != body {
		t.Fatalf("got %s %q, want %s %q", got, b, status, body)
	}
}

func TestCacheRevisionLookup(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bundle.js")
	writeCacheBundle(t, path, "one")
	r := New(Config{
		Runtime: runtime.Config{
			Bundle: runtime.BundleFile(path).WithDevReload(),
		},
	})
	defer r.Close()
	c := NewResponseCache(r, CacheConfig{TTL: time.Hour, KeyFunc: func(*http.Request, FetchOptions) (string, bool) { return "constant", true }})
	defer c.Close()
	key, ok := c.Key(httptest.NewRequest("GET", "/page", nil), FetchOptions{})
	if !ok || r.Runtime().Revision() != 0 {
		t.Fatal("key should work before publication")
	}
	checkCachePage(t, c, CacheMiss, "one")
	before := r.Stats()
	checkCachePage(t, c, CacheHit, "one")
	if r.Stats().VMCreations != before.VMCreations {
		t.Fatal("unchanged hit initialized a VM")
	}
	if err := os.Truncate(path, (16<<20)+1); err != nil {
		t.Fatal(err)
	}
	if got := <-startCacheFetch(c, t.Context(), "/page"); !errors.Is(got.err, ErrBundleTooLarge) || got.res != nil || r.Runtime().Revision() != 1 || c.Stats().Entries != 1 {
		t.Fatalf("oversized reload: %+v, %+v", got, c.Stats())
	}
	writeCacheBundle(t, path, "broken")
	if got := <-startCacheFetch(c, t.Context(), "/page"); got.err == nil || !strings.Contains(got.err.Error(), "bad candidate") || got.res != nil || r.Runtime().Revision() != 1 || c.Stats().Entries != 1 {
		t.Fatalf("rejected reload: %+v, %+v", got, c.Stats())
	}
	writeCacheBundle(t, path, "second")
	checkCachePage(t, c, CacheMiss, "second")
	checkCachePage(t, c, CacheHit, "second")
	if err := c.Invalidate(t.Context(), key); err != nil {
		t.Fatal(err)
	}
	checkCachePage(t, c, CacheMiss, "second")
	writeCacheBundle(t, path, "one")
	checkCachePage(t, c, CacheMiss, "one")
	if err := c.InvalidatePrefix(t.Context(), "GET||/pa"); err != nil {
		t.Fatal(err)
	}
	checkCachePage(t, c, CacheMiss, "one")
	if r.Runtime().Revision() != 3 {
		t.Fatal("rollback should publish a new revision")
	}
	r.Close()
	if got := <-startCacheFetch(c, t.Context(), "/page"); !errors.Is(got.err, ErrClosed) || got.res != nil || c.Stats().Entries != 0 {
		t.Fatalf("closed: %+v, %+v", got, c.Stats())
	}
}

type countingBundleFS struct {
	fs.FS
	opens atomic.Int32
}

func (f *countingBundleFS) Open(name string) (fs.File, error) { f.opens.Add(1); return f.FS.Open(name) }

func TestCacheRevisionFixedHit(t *testing.T) {
	dir := t.TempDir()
	writeCacheBundle(t, filepath.Join(dir, "entry"), "fixed")
	files := &countingBundleFS{FS: os.DirFS(dir)}
	r := New(Config{
		Runtime: runtime.Config{
			Bundle: runtime.BundleFS(files, "entry"),
		},
	})
	defer r.Close()
	c := NewResponseCache(r, CacheConfig{})
	defer c.Close()
	checkCachePage(t, c, CacheMiss, "fixed")
	opens, stats := files.opens.Load(), r.Stats()
	checkCachePage(t, c, CacheHit, "fixed")
	if files.opens.Load() != opens || r.Stats().VMCreations != stats.VMCreations {
		t.Fatal("fixed hit touched the source or initialized a VM")
	}
}

func TestCacheRevisionRetiresWork(t *testing.T) {
	for _, phase := range []string{"render", "store", "refresh", "close"} {
		t.Run(phase, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				path := filepath.Join(t.TempDir(), "bundle.js")
				writeCacheBundle(t, path, "old")
				started, release := make(chan struct{}), make(chan struct{})
				var blocked atomic.Bool
				block := func() {
					if blocked.CompareAndSwap(false, true) {
						close(started)
						<-release
					}
				}
				r := New(Config{
					Runtime: runtime.Config{
						Bundle: runtime.BundleFile(path).WithDevReload(),
						OnInitVM: func(vm *goja.Runtime) error {
							if phase == "render" {
								return vm.Set("pause", block)
							}
							return nil
						},
					},
				})
				defer r.Close()
				if phase == "render" {
					if err := os.WriteFile(path, []byte(`globalThis.__PB_SSR__={fetch(){pause();return new Response("old")}}`), 0600); err != nil {
						t.Fatal(err)
					}
				}
				var clock atomic.Int64
				c := NewResponseCache(r, CacheConfig{
					TTL: time.Second, StaleWhileRevalidate: time.Minute,
					Now: func() time.Time { return time.Unix(clock.Load(), 0) },
					CacheableResponse: func(*http.Response) bool {
						if phase != "render" && (phase != "refresh" || clock.Load() > 0) {
							block()
						}
						return true
					},
				})
				defer c.Close()
				unblock := sync.OnceFunc(func() { close(release) })
				defer unblock()
				var first, waiter <-chan cacheResult
				if phase == "refresh" {
					checkCachePage(t, c, CacheMiss, "old")
					clock.Store(1)
					checkCachePage(t, c, CacheStale, "old")
				} else {
					first = startCacheFetch(c, t.Context(), "/page")
				}
				<-started
				if first != nil {
					waiter = startCacheFetch(c, t.Context(), "/page")
					synctest.Wait() // the second request has joined the blocked miss
				}
				if phase == "close" {
					r.Close()
				} else {
					writeCacheBundle(t, path, "replacement")
					if err := r.Runtime().Validate(t.Context()); err != nil {
						t.Fatal(err)
					}
					if phase != "store" {
						// A current miss must not wait for retired work.
						select {
						case got := <-startCacheFetch(c, t.Context(), "/page"):
							if got.err != nil || got.status != CacheMiss || readBodyString(t, got.res) != "replacement" {
								t.Fatalf("replacement: %+v", got)
							}
						case <-time.After(5 * time.Second):
							t.Fatal("joined retired work")
						}
					}
				}
				unblock()
				if first != nil {
					if got := <-first; got.err != nil || got.status != CacheMiss || readBodyString(t, got.res) != "old" {
						t.Fatalf("initiator: %+v", got)
					}
					got := <-waiter
					if phase == "close" {
						if !errors.Is(got.err, ErrClosed) || got.res != nil {
							t.Fatalf("closed waiter: %+v", got)
						}
					} else if got.err != nil || got.status != CacheBypass || readBodyString(t, got.res) != "replacement" {
						t.Fatalf("waiter: %+v", got)
					}
				}
				c.bgWg.Wait()
				switch phase {
				case "close", "store":
					if stats := c.Stats(); stats.Entries != 0 || stats.Bytes != 0 || stats.Coalesced != 0 {
						t.Fatalf("retired publication: %+v", stats)
					}
				default:
					checkCachePage(t, c, CacheHit, "replacement")
				}
			})
		})
	}
}

// Change the file after the source check, while deciding whether to use the
// entry. Either another owner publishes first or the expired miss does it.
func TestCacheRevisionChangesDuringLookup(t *testing.T) {
	for _, publish := range []bool{false, true} {
		t.Run(fmt.Sprintf("publish=%t", publish), func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "entry")
			writeCacheBundle(t, path, "old")
			r := New(Config{
				Runtime: runtime.Config{
					Bundle: runtime.BundleFile(path).WithDevReload(),
				},
			})
			defer r.Close()
			var change atomic.Bool
			var clock atomic.Int64
			c := NewResponseCache(r, CacheConfig{TTL: time.Second, Now: func() time.Time {
				if change.Swap(false) {
					writeCacheBundle(t, path, "replacement")
					if publish {
						if err := r.Runtime().Validate(t.Context()); err != nil {
							t.Error(err)
						}
					} else {
						clock.Store(2)
					}
				}
				return time.Unix(clock.Load(), 0)
			}})
			defer c.Close()
			checkCachePage(t, c, CacheMiss, "old")
			change.Store(true)
			status := CacheMiss
			if publish {
				status = CacheBypass
			}
			checkCachePage(t, c, status, "replacement")
			if c.Stats().Entries != 0 {
				t.Fatal("cross-revision response published")
			}
			checkCachePage(t, c, CacheMiss, "replacement")
			checkCachePage(t, c, CacheHit, "replacement")
		})
	}
}

func TestCacheRejectsInvalidEntryBeforeHit(t *testing.T) {
	const good = `var __PB_SSR__ = {fetch(){return new Response("cached")}}`
	files := fstest.MapFS{"entry": {Data: []byte(good)}}
	r := New(Config{Runtime: runtime.Config{Bundle: runtime.BundleFS(files, "entry").WithDevReload()}})
	defer r.Close()
	c := NewResponseCache(r, CacheConfig{TTL: time.Hour})
	defer c.Close()
	checkCachePage(t, c, CacheMiss, "cached")
	before := r.Stats()
	files["entry"].Data = []byte(`var __PB_SSR__ = {fetch: false}`)
	res, _, err := c.FetchWithStatus(httptest.NewRequest("GET", "/page", nil), FetchOptions{})
	if err == nil || !strings.Contains(err.Error(), "fetch") || res != nil || r.Runtime().Revision() != 1 || c.Stats().Entries != 1 {
		t.Fatalf("rejection: %v, renderer=%+v cache=%+v", err, r.Stats(), c.Stats())
	}
	files["entry"].Data = []byte(good)
	checkCachePage(t, c, CacheHit, "cached")
	if st := r.Stats(); st.VMCreations != before.VMCreations+1 || st.TotalRenders != before.TotalRenders {
		t.Fatalf("unexpected validation or render: before=%+v after=%+v", before, st)
	}
	files["entry"].Data = []byte(`var __PB_SSR__ = () => new Response("fresh")`)
	checkCachePage(t, c, CacheMiss, "fresh")
	checkCachePage(t, c, CacheHit, "fresh")
	if st := r.Stats(); r.Runtime().Revision() != 2 || st.VMCreations != before.VMCreations+3 || st.TotalRenders != before.TotalRenders+1 {
		t.Fatalf("replacement stats: before=%+v after=%+v rev=%d", before, st, r.Runtime().Revision())
	}
}

func TestCacheDevReloadSameSizeSameMtime(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bundle.cjs")
	const src1 = `globalThis.__PB_SSR__ = {fetch(){ return new Response("gen-1") }}`
	const src2 = `globalThis.__PB_SSR__ = {fetch(){ return new Response("gen-2") }}`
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

	r := New(Config{
		Runtime: runtime.Config{
			Execution: runtime.Pooled(),
			Bundle:    runtime.BundleFile(path).WithDevReload(),
		},
	})
	defer r.Close()
	c := NewResponseCache(r, CacheConfig{TTL: time.Hour})
	defer c.Close()

	checkCachePage(t, c, CacheMiss, "gen-1")
	beforeHit := r.Stats()
	checkCachePage(t, c, CacheHit, "gen-1")
	if afterHit := r.Stats(); afterHit.TotalRenders != beforeHit.TotalRenders || afterHit.VMCreations != beforeHit.VMCreations {
		t.Fatalf("cache hit changed runtime stats: before=%+v after=%+v", beforeHit, afterHit)
	}

	if err := os.WriteFile(path, []byte(src2), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, mtime, mtime); err != nil {
		t.Fatal(err)
	}

	checkCachePage(t, c, CacheMiss, "gen-2")
	if r.Runtime().Revision() != 2 {
		t.Fatalf("revision = %d, want 2", r.Runtime().Revision())
	}
	beforeHit2 := r.Stats()
	checkCachePage(t, c, CacheHit, "gen-2")
	if afterHit2 := r.Stats(); afterHit2.TotalRenders != beforeHit2.TotalRenders || afterHit2.VMCreations != beforeHit2.VMCreations {
		t.Fatalf("second-gen cache hit changed runtime stats: before=%+v after=%+v", beforeHit2, afterHit2)
	}
}

func TestCacheConcurrentDevReloadAndCheckedRevisionRace(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "bundle.cjs")
	writeAtomic := func(body string) error {
		tmp := filepath.Join(dir, fmt.Sprintf("bundle-%d.tmp", time.Now().UnixNano()))
		src := fmt.Sprintf(`globalThis.__PB_SSR__ = {fetch(){ return new Response(%q) }}`, body)
		if err := os.WriteFile(tmp, []byte(src), 0600); err != nil {
			return err
		}
		return os.Rename(tmp, path)
	}
	if err := writeAtomic("gen-1"); err != nil {
		t.Fatal(err)
	}

	r := New(Config{
		Runtime: runtime.Config{
			Execution:     runtime.Pooled(),
			MaxConcurrent: 4,
			Bundle:        runtime.BundleFile(path).WithDevReload(),
		},
	})
	defer r.Close()
	c := NewResponseCache(r, CacheConfig{TTL: time.Hour})
	defer c.Close()

	var stop atomic.Bool
	var wg sync.WaitGroup
	errCh := make(chan error, 16)

	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; !stop.Load(); i++ {
			gen := "gen-1"
			if i%2 == 1 {
				gen = "gen-2"
			}
			if err := writeAtomic(gen); err != nil {
				select {
				case errCh <- err:
				default:
				}
				return
			}
			time.Sleep(time.Millisecond)
		}
	}()

	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for !stop.Load() {
				if _, err := r.Runtime().CheckedRevision(t.Context()); err != nil && !strings.Contains(err.Error(), "superseded") {
					select {
					case errCh <- err:
					default:
					}
					return
				}
			}
		}()
	}

	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for !stop.Load() {
				res, _, err := c.FetchWithStatus(httptest.NewRequest(http.MethodGet, "/page", nil), FetchOptions{})
				if err != nil {
					if strings.Contains(err.Error(), "superseded") {
						continue
					}
					select {
					case errCh <- err:
					default:
					}
					return
				}
				body := readBodyString(t, res)
				if body != "gen-1" && body != "gen-2" {
					select {
					case errCh <- fmt.Errorf("unexpected body %q", body):
					default:
					}
					return
				}
			}
		}()
	}

	time.Sleep(150 * time.Millisecond)
	stop.Store(true)
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatal(err)
	}

	if err := writeAtomic("gen-final"); err != nil {
		t.Fatal(err)
	}
	checkCachePage(t, c, CacheMiss, "gen-final")
	beforeHit := r.Stats()
	checkCachePage(t, c, CacheHit, "gen-final")
	if afterHit := r.Stats(); afterHit.TotalRenders != beforeHit.TotalRenders || afterHit.VMCreations != beforeHit.VMCreations {
		t.Fatalf("final cache hit changed runtime stats: before=%+v after=%+v", beforeHit, afterHit)
	}
}
