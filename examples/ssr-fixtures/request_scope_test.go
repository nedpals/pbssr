package ssrfixtures_test

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/nedpals/playground/pbssr"
	"github.com/nedpals/playground/pbssr/fetch"
	pbruntime "github.com/nedpals/playground/pbssr/runtime"
)

const items1000RequestScopedBundlePath = "dist/items-1000-app.cjs"

func items1000RequestScopedOptions() pbssr.FetchOptions {
	return pbssr.FetchOptions{

		Context: map[string]any{
			"initial": map[string]string{"locale": "en", "path": "/items"},
		},

		CachePartition: "items-1000-en",
	}
}

func newItems1000RequestScopedRenderer(payloadRaw []byte, isolation pbssr.Execution) *pbssr.Renderer {
	return pbssr.New(pbssr.Config{Execution: isolation,
		Runtime: pbruntime.Config{
			Bundle:        pbruntime.BundleFile(items1000RequestScopedBundlePath).WithDevReload(),
			RenderTimeout: 10 * time.Second,

			MaxConcurrent:  4,
			AcquireTimeout: 5 * time.Second,
		},
		Fetch: fetch.Config{
			AllowFetch: allowFixtureRoutes(items1000Route),
			Handler:    newItems1000Handler(payloadRaw),
		},
	})
}

func TestItems1000RequestScopedFactoryParity(t *testing.T) {
	ensureBuilt(t)
	payloadRaw := mustMarshalProfilePayload(t, buildProfilePayload(items1000Count))
	for _, tc := range []struct {
		name      string
		isolation pbssr.Execution
		warm      bool
	}{
		{name: "fresh", isolation: pbssr.Fresh(), warm: false},
		{name: "pooled", isolation: pbssr.Pooled(), warm: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newItems1000RequestScopedRenderer(payloadRaw, tc.isolation)
			t.Cleanup(func() { _ = r.Close() })
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			if tc.warm {
				if err := r.Warmup(ctx, 4); err != nil {
					t.Fatalf("warmup: %v", err)
				}
			} else if err := r.Validate(ctx); err != nil {
				t.Fatalf("validate: %v", err)
			}
			for i := range 2 {
				res, err := r.Fetch(items1000Request("full"), items1000RequestScopedOptions())
				if err != nil {
					t.Fatalf("fetch %d: %v", i, err)
				}
				body, readErr := io.ReadAll(res.Body)
				closeErr := res.Body.Close()
				if readErr != nil || closeErr != nil || res.StatusCode != http.StatusOK {
					t.Fatalf("fetch %d read: status=%d readErr=%v closeErr=%v", i, res.StatusCode, readErr, closeErr)
				}
				if got := strings.Count(string(body), "data-item-id="); got != items1000Count {
					t.Fatalf("fetch %d items = %d, want %d", i, got, items1000Count)
				}
				// The React app factory stores locale/path/query in request-scoped app objects.
				if !bytes.Contains(body, []byte(`data-route="/:en"`)) || !bytes.Contains(body, []byte(`data-query="1000"`)) || !bytes.Contains(body, []byte(`>en</p>`)) {
					t.Fatalf("fetch %d missing request-scoped app markers", i)
				}
			}
		})
	}
}

func BenchmarkItems1000RequestScopedFresh(b *testing.B) {
	ensureBuilt(b)
	payloadRaw := mustMarshalProfilePayload(b, buildProfilePayload(items1000Count))
	r := newItems1000RequestScopedRenderer(payloadRaw, pbssr.Fresh())
	b.Cleanup(func() { _ = r.Close() })
	if err := r.Validate(context.Background()); err != nil {
		b.Fatalf("validate: %v", err)
	}
	opts := items1000RequestScopedOptions()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		req := items1000Request("full")
		res, err := r.Fetch(req, opts)
		if err != nil {
			b.Fatalf("fetch: %v", err)
		}
		n, readErr := io.Copy(io.Discard, res.Body)
		closeErr := res.Body.Close()
		if readErr != nil || closeErr != nil || res.StatusCode != http.StatusOK || n == 0 {
			b.Fatalf("read: status=%d bytes=%d readErr=%v closeErr=%v", res.StatusCode, n, readErr, closeErr)
		}
	}
}

func BenchmarkItems1000RequestScopedPooled(b *testing.B) {
	ensureBuilt(b)
	payloadRaw := mustMarshalProfilePayload(b, buildProfilePayload(items1000Count))
	r := newItems1000RequestScopedRenderer(payloadRaw, pbssr.Pooled())
	b.Cleanup(func() { _ = r.Close() })
	if err := r.Warmup(context.Background(), 4); err != nil {
		b.Fatalf("warmup: %v", err)
	}
	opts := items1000RequestScopedOptions()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		req := items1000Request("full")
		res, err := r.Fetch(req, opts)
		if err != nil {
			b.Fatalf("fetch: %v", err)
		}
		n, readErr := io.Copy(io.Discard, res.Body)
		closeErr := res.Body.Close()
		if readErr != nil || closeErr != nil || res.StatusCode != http.StatusOK || n == 0 {
			b.Fatalf("read: status=%d bytes=%d readErr=%v closeErr=%v", res.StatusCode, n, readErr, closeErr)
		}
	}
}
