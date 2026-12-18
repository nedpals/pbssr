package email_test

import (
	"context"
	"testing"
	"time"

	"github.com/nedpals/playground/pbssr/email"
	"github.com/nedpals/playground/pbssr/runtime"
)

type benchWelcomeProps struct {
	Name string `json:"name"`
}

var benchWelcomeTemplate = email.NewTemplate[benchWelcomeProps]("welcome")

func newBenchEmailRenderer(b *testing.B, poolSize int, execution runtime.Execution) *email.Renderer {
	b.Helper()
	r := email.New(email.Config{
		Runtime: runtime.Config{
			Bundle:         runtime.BundleFS(embeddedEmailFS, "testdata/bundle/server/entry-email.cjs"),
			MaxConcurrent:  poolSize,
			Execution:      execution,
			AcquireTimeout: 5 * time.Second,
		},
	})
	b.Cleanup(func() {
		_ = r.Close()
	})
	return r
}

// BenchmarkEmailRenderFresh measures the default fresh-VM email.Renderer.Render path
// on the compiled testdata/bundle/server/entry-email.cjs fixture.
func BenchmarkEmailRenderFresh(b *testing.B) {
	ctx := context.Background()
	r := newBenchEmailRenderer(b, 2, runtime.Fresh())
	if err := r.Validate(ctx); err != nil {
		b.Fatal(err)
	}
	props := benchWelcomeProps{Name: "Ada"}

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		msg, err := r.Render(ctx, "welcome", props)
		if err != nil {
			b.Fatal(err)
		}
		if msg.HTML != "<h1>Hello Ada</h1>" {
			b.Fatalf("unexpected html: %q", msg.HTML)
		}
	}
}

// BenchmarkEmailTemplateRenderFresh verifies typed Template[P].Render adds negligible
// overhead over untyped email.Renderer.Render on the fresh-VM path.
func BenchmarkEmailTemplateRenderFresh(b *testing.B) {
	ctx := context.Background()
	r := newBenchEmailRenderer(b, 2, runtime.Pooled())
	if err := r.ValidateTemplates(ctx, benchWelcomeTemplate.Name); err != nil {
		b.Fatal(err)
	}
	props := benchWelcomeProps{Name: "Ada"}

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		msg, err := benchWelcomeTemplate.Render(ctx, r, props)
		if err != nil {
			b.Fatal(err)
		}
		if msg.HTML != "<h1>Hello Ada</h1>" {
			b.Fatalf("unexpected html: %q", msg.HTML)
		}
	}
}

// BenchmarkEmailRawPooledCall measures raw pooled runtime.Call reuse against the same
// fixture bundle as a baseline comparison for audited pooling. email.Renderer itself
// intentionally remains fresh-VM-only without a reuse opt-in.
func BenchmarkEmailRawPooledCall(b *testing.B) {
	ctx := context.Background()
	r := newBenchEmailRenderer(b, 2, runtime.Pooled())
	if err := r.Runtime().Warmup(ctx, 2); err != nil {
		b.Fatal(err)
	}
	props := benchWelcomeProps{Name: "Ada"}

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		msg, err := runtime.CallWithOptions[email.Message](r.Runtime(), ctx, runtime.CallOptions{}, "render", "welcome", props)
		if err != nil {
			b.Fatal(err)
		}
		if msg.HTML != "<h1>Hello Ada</h1>" {
			b.Fatalf("unexpected html: %q", msg.HTML)
		}
	}
}

// BenchmarkEmailRenderFreshParallel compares concurrent fresh-VM typed email rendering
// against BenchmarkEmailRawPooledCallParallel.
func BenchmarkEmailRenderFreshParallel(b *testing.B) {
	ctx := context.Background()
	r := newBenchEmailRenderer(b, 4, runtime.Pooled())
	if err := r.ValidateTemplates(ctx, benchWelcomeTemplate.Name); err != nil {
		b.Fatal(err)
	}
	props := benchWelcomeProps{Name: "Ada"}

	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			msg, err := benchWelcomeTemplate.Render(ctx, r, props)
			if err != nil {
				b.Fatal(err)
			}
			if msg.HTML != "<h1>Hello Ada</h1>" {
				b.Fatalf("unexpected html: %q", msg.HTML)
			}
		}
	})
}

// BenchmarkEmailRawPooledCallParallel measures concurrent raw pooled runtime.Call
// reuse on the same warmed fixture bundle.
func BenchmarkEmailRawPooledCallParallel(b *testing.B) {
	ctx := context.Background()
	r := newBenchEmailRenderer(b, 4, runtime.Pooled())
	if err := r.Runtime().Warmup(ctx, 4); err != nil {
		b.Fatal(err)
	}
	props := benchWelcomeProps{Name: "Ada"}

	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			msg, err := runtime.CallWithOptions[email.Message](r.Runtime(), ctx, runtime.CallOptions{}, "render", "welcome", props)
			if err != nil {
				b.Fatal(err)
			}
			if msg.HTML != "<h1>Hello Ada</h1>" {
				b.Fatalf("unexpected html: %q", msg.HTML)
			}
		}
	})
}
