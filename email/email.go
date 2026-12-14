package email

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"time"

	"github.com/nedpals/playground/pbssr/runtime"
)

const (
	defaultBundlePath      = "server/entry-email.cjs"
	defaultBundleName      = "entry-email.cjs"
	defaultGlobalName      = "__PB_EMAIL__"
	defaultMaxConcurrent   = 2
	defaultPoolSize        = 2
	defaultMaxIdleTime     = time.Minute
	defaultMaxRendersPerVM = 200
	defaultRenderTimeout   = 3 * time.Second
)

var (
	// ErrTemplateNotFound is returned when the requested email template name is empty or unknown.
	ErrTemplateNotFound = errors.New("pbssr/email: template not found")
	// ErrInvalidResult is returned when a template render returns an invalid payload (such as empty HTML).
	ErrInvalidResult = errors.New("pbssr/email: invalid render result")

	// ErrBundleNotFound is returned when the configured email bundle file does not exist.
	ErrBundleNotFound = runtime.ErrBundleNotFound
	// ErrBusy indicates that all configured email render slots are in use.
	ErrBusy = runtime.ErrBusy
	// ErrClosed is returned when Render, Templates, Validate, or Warmup is called on a closed Renderer.
	ErrClosed = runtime.ErrClosed
)

// Message represents the rendered output of an email template.
type Message struct {
	HTML    string `json:"html"`
	Text    string `json:"text"`
	Subject string `json:"subject,omitempty"`
}

// TemplateInfo describes a registered email template in the bundle.
type TemplateInfo struct {
	Name         string          `json:"name"`
	PreviewProps json.RawMessage `json:"previewProps,omitempty"`
}

// Config configures a React Email / JS email Renderer backed by pbssr/runtime.
type Config struct {
	// Dir is the build directory containing server/entry-email.cjs (used when FS, BundlePath, and BundleBytes are unset).
	Dir string
	// FS optionally supplies an fs.FS (such as embed.FS) from which BundlePath is read.
	FS fs.FS
	// BundlePath overrides the bundle path (default "server/entry-email.cjs" relative to Dir or FS).
	BundlePath string
	// BundleBytes supplies an in-memory email bundle directly.
	BundleBytes []byte
	// BundleName is the virtual filename used in stack traces when BundleBytes is set (default "entry-email.cjs").
	BundleName string
	// GlobalName is the global object exposed by the IIFE email bundle (default "__PB_EMAIL__").
	GlobalName string
	// Dev reloads the bundle from disk when mtime/size changes (ignored when FS != nil or len(BundleBytes) > 0).
	Dev bool
	// Runtime optionally overrides bounded defaults for the underlying pbssr/runtime.Runtime.
	// Email-tuned defaults when zero: MaxConcurrent=2, PoolSize=2, MaxIdleTime=1m, MaxRendersPerVM=200, RenderTimeout=3s.
	Runtime runtime.Config
}

// Renderer renders email templates in fresh Goja VMs without HTTP or fetch bindings by default.
// Rendering is offline; delivery is the host application’s responsibility.
type Renderer struct {
	rt *runtime.Runtime
}

// New creates a new email Renderer with lazy bundle loading.
func New(cfg Config) *Renderer {
	rcfg := cfg.Runtime

	switch {
	case len(cfg.BundleBytes) > 0 || len(rcfg.BundleBytes) > 0:
		if len(cfg.BundleBytes) > 0 {
			rcfg.BundleBytes = cfg.BundleBytes
		}
		rcfg.FixedBundle = true
	case cfg.FS != nil || rcfg.BundleFS != nil:
		if cfg.FS != nil {
			rcfg.BundleFS = cfg.FS
		}
		if cfg.BundlePath != "" {
			rcfg.BundlePath = cfg.BundlePath
		}
		if rcfg.BundlePath == "" {
			rcfg.BundlePath = defaultBundlePath
		}
		rcfg.FixedBundle = true
	default:
		if cfg.BundlePath != "" {
			if !filepath.IsAbs(cfg.BundlePath) && cfg.Dir != "" {
				rcfg.BundlePath = filepath.Join(cfg.Dir, cfg.BundlePath)
			} else {
				rcfg.BundlePath = cfg.BundlePath
			}
		} else if cfg.Dir != "" {
			rcfg.BundlePath = filepath.Join(cfg.Dir, "server", "entry-email.cjs")
		}
		rcfg.FixedBundle = !cfg.Dev
	}

	if cfg.GlobalName != "" {
		rcfg.GlobalName = cfg.GlobalName
	} else if rcfg.GlobalName == "" {
		rcfg.GlobalName = defaultGlobalName
	}

	if cfg.BundleName != "" {
		rcfg.BundleName = cfg.BundleName
	} else if rcfg.BundleName == "" {
		rcfg.BundleName = defaultBundleName
	}

	if rcfg.MaxConcurrent == 0 {
		rcfg.MaxConcurrent = defaultMaxConcurrent
	}
	if rcfg.PoolSize == 0 {
		rcfg.PoolSize = defaultPoolSize
	}
	if rcfg.MaxIdleTime == 0 {
		rcfg.MaxIdleTime = defaultMaxIdleTime
	}
	if rcfg.MaxRendersPerVM == 0 {
		rcfg.MaxRendersPerVM = defaultMaxRendersPerVM
	}
	if rcfg.RenderTimeout == 0 {
		rcfg.RenderTimeout = defaultRenderTimeout
	}

	return &Renderer{rt: runtime.New(rcfg)}
}

// Render renders the named email template with the provided props.
func (r *Renderer) Render(ctx context.Context, name string, props any) (Message, error) {
	if name == "" {
		return Message{}, fmt.Errorf("%w: empty template name", ErrTemplateNotFound)
	}
	msg, err := runtime.CallWithOptions[Message](r.rt, ctx, runtime.CallOptions{FreshVM: true}, "render", name, props)
	if err != nil {
		var jsErr *runtime.JSError
		if errors.As(err, &jsErr) && jsErr.Code == "PBSSR_EMAIL_TEMPLATE_NOT_FOUND" {
			return Message{}, fmt.Errorf("%w: %w", ErrTemplateNotFound, err)
		}
		return Message{}, err
	}
	if msg.HTML == "" {
		return Message{}, fmt.Errorf("%w: template %q returned empty HTML", ErrInvalidResult, name)
	}
	return msg, nil
}

// Templates lists the templates exposed by the email bundle.
func (r *Renderer) Templates(ctx context.Context) ([]TemplateInfo, error) {
	return runtime.CallWithOptions[[]TemplateInfo](r.rt, ctx, runtime.CallOptions{FreshVM: true}, "list")
}

// Validate checks both email exports in one fresh VM without listing
// templates, rendering a message or warming the pool.
func (r *Renderer) Validate(ctx context.Context) error {
	return r.rt.ValidateEntry(ctx, []string{"render"}, []string{"list"})
}

// Warmup pre-initializes up to min(n, poolSize) VMs in the underlying runtime.
// Render and Templates use fresh VMs and do not consume these pooled VMs.
func (r *Renderer) Warmup(ctx context.Context, n int) error {
	return r.rt.Warmup(ctx, n)
}

// Close closes the underlying runtime and drains idle VMs.
func (r *Renderer) Close() error {
	return r.rt.Close()
}

// Stats returns a snapshot of the underlying runtime's counters and pool state.
func (r *Renderer) Stats() runtime.Stats {
	return r.rt.Stats()
}

// Runtime returns the underlying pbssr/runtime.Runtime. Direct runtime calls use
// runtime reuse semantics and do not inherit the fresh email render guarantee.
func (r *Renderer) Runtime() *runtime.Runtime {
	return r.rt
}
