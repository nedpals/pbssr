package email

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"
	"time"

	"github.com/dop251/goja"
	"github.com/nedpals/playground/pbssr/internal/entry"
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
	// ErrClosed is returned when Render, Templates, Validate, ValidateTemplates, or Warmup is called on a closed Renderer.
	ErrClosed = runtime.ErrClosed
)

// TemplateNotFoundError reports one or more empty or unregistered email template names.
// It wraps ErrTemplateNotFound for errors.Is checks and preserves any underlying cause in Err.
type TemplateNotFoundError struct {
	// Name is the requested template name for single-template lookups, or the first
	// missing template name when multiple required templates are absent.
	Name string
	// Missing lists the missing or empty template names in first-seen deduplicated order.
	Missing []string
	// Available lists the registered template names reported by the bundle when known
	// (populated by ValidateTemplates).
	Available []string
	// Err holds the underlying runtime or JavaScript error when one caused the lookup failure.
	Err error
}

func (e *TemplateNotFoundError) Error() string {
	missing := e.Missing
	if len(missing) == 0 && e.Name != "" {
		missing = []string{e.Name}
	}
	var b strings.Builder
	b.WriteString(ErrTemplateNotFound.Error())
	switch len(missing) {
	case 0:
		if e.Err != nil {
			fmt.Fprintf(&b, ": %v", e.Err)
		}
		return b.String()
	case 1:
		if strings.TrimSpace(missing[0]) == "" {
			b.WriteString(": empty template name")
		} else {
			fmt.Fprintf(&b, ": %q", missing[0])
		}
	default:
		b.WriteString(": ")
		for i, name := range missing {
			if i > 0 {
				b.WriteString(", ")
			}
			fmt.Fprintf(&b, "%q", name)
		}
	}
	if len(e.Available) > 0 {
		fmt.Fprintf(&b, " (available: %s)", strings.Join(e.Available, ", "))
	}
	if e.Err != nil {
		fmt.Fprintf(&b, ": %v", e.Err)
	}
	return b.String()
}

func (e *TemplateNotFoundError) Unwrap() []error {
	if e.Err != nil {
		return []error{ErrTemplateNotFound, e.Err}
	}
	return []error{ErrTemplateNotFound}
}

// Message represents transport-independent rendered email content (HTML, Text, and optional Subject).
// It is not a complete RFC 5322/MIME message: recipients, sender, subject fallback wording,
// headers, attachments, MIME encoding, and delivery remain the caller's responsibility.
// HTML is always non-empty on a successful render; Subject and Text may be empty depending on the template.
type Message struct {
	HTML    string `json:"html"`
	Text    string `json:"text"`
	Subject string `json:"subject,omitempty"`
}

// Template is a typed descriptor for a named email template rendered through an email.Renderer.
// Go compile-time typing constrains the props passed from Go; it does not validate TypeScript
// runtime props inside the JavaScript bundle.
type Template[P any] struct {
	Name string
}

// NewTemplate returns a typed descriptor for the named email template.
func NewTemplate[P any](name string) Template[P] {
	return Template[P]{Name: name}
}

// Render renders the template using r with typed props in a fresh VM.
// Subject fallback wording and message delivery remain the caller's responsibility.
func (t Template[P]) Render(ctx context.Context, r *Renderer, props P) (Message, error) {
	if r == nil {
		return Message{}, errors.New("pbssr/email: nil renderer")
	}
	return r.Render(ctx, t.Name, props)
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
	// Dev checks disk entry bytes on use. Runtime.Bundle controls its own reload policy.
	Dev bool
	// Runtime.Bundle overrides all legacy sources. GlobalName here wins over Runtime.GlobalName.
	// Email-tuned defaults when zero: MaxConcurrent=2, PoolSize=2, MaxIdleTime=1m, MaxRendersPerVM=200, RenderTimeout=3s.
	Runtime runtime.Config
}

// Renderer renders email templates in fresh Goja VMs without HTTP or fetch bindings by default.
// Rendering is offline; delivery is the host application’s responsibility.
type Renderer struct {
	rt *runtime.Runtime
}

// Preserve the email adapter's legacy selection order, including overrides
// within each source kind. Explicit bundles carry their own name and reload mode.
func (cfg Config) bundle() runtime.Bundle {
	r := cfg.Runtime
	if !r.Bundle.IsZero() {
		return r.Bundle
	}
	data := cfg.BundleBytes
	if len(data) == 0 {
		data = r.BundleBytes
	}
	if len(data) != 0 {
		return runtime.BundleBytes(cmp.Or(cfg.BundleName, r.BundleName, defaultBundleName), data)
	}
	files := cfg.FS
	if files == nil {
		files = r.BundleFS
	}
	if files != nil {
		name := cmp.Or(cfg.BundlePath, r.BundlePath, defaultBundlePath)
		return runtime.BundleFS(files, strings.TrimPrefix(filepath.ToSlash(name), "/"))
	}
	name := cfg.BundlePath
	if cfg.Dir != "" && !filepath.IsAbs(name) {
		name = filepath.Join(cfg.Dir, cmp.Or(name, defaultBundlePath))
	}
	if name == "" {
		// Leave runtime-only legacy paths and BuildDir to the runtime.
		return runtime.Bundle{}
	}
	b := runtime.BundleFile(name)
	if cfg.Dev {
		b = b.WithDevReload()
	}
	return b
}

// New creates a new email Renderer with lazy bundle loading.
func New(cfg Config) *Renderer {
	r := cfg.Runtime
	r.Bundle = cfg.bundle()
	r.FixedBundle = !cfg.Dev
	r.GlobalName = cmp.Or(cfg.GlobalName, r.GlobalName, defaultGlobalName)
	r.MaxConcurrent = cmp.Or(r.MaxConcurrent, defaultMaxConcurrent)
	r.PoolSize = cmp.Or(r.PoolSize, defaultPoolSize)
	r.MaxIdleTime = cmp.Or(r.MaxIdleTime, defaultMaxIdleTime)
	r.MaxRendersPerVM = cmp.Or(r.MaxRendersPerVM, defaultMaxRendersPerVM)
	return &Renderer{rt: runtime.NewWithEntryCheck(r, checkEmailEntry)}
}

func checkEmailEntry(obj *goja.Object, method string) error {
	if _, _, err := entry.Resolve(obj, "render"); err != nil {
		return err
	}
	if method == "render" {
		// Legacy bundles used only for rendering can omit the catalogue.
		return entry.CheckOptional(obj, "list")
	}
	_, _, err := entry.Resolve(obj, "list")
	return err
}

// Render renders the named email template with the provided props in a fresh VM.
// Empty or unknown template names return a *TemplateNotFoundError wrapping ErrTemplateNotFound.
func (r *Renderer) Render(ctx context.Context, name string, props any) (Message, error) {
	if strings.TrimSpace(name) == "" {
		return Message{}, &TemplateNotFoundError{
			Name:    name,
			Missing: []string{name},
		}
	}
	msg, err := runtime.CallWithOptions[Message](r.rt, ctx, runtime.CallOptions{FreshVM: true}, "render", name, props)
	if err != nil {
		var jsErr *runtime.JSError
		if errors.As(err, &jsErr) && jsErr.Code == "PBSSR_EMAIL_TEMPLATE_NOT_FOUND" {
			return Message{}, &TemplateNotFoundError{
				Name:    name,
				Missing: []string{name},
				Err:     err,
			}
		}
		return Message{}, err
	}
	if msg.HTML == "" {
		return Message{}, fmt.Errorf("%w: template %q returned empty HTML", ErrInvalidResult, name)
	}
	return msg, nil
}

// Templates lists the templates exposed by the email bundle in a fresh VM.
func (r *Renderer) Templates(ctx context.Context) ([]TemplateInfo, error) {
	return runtime.CallWithOptions[[]TemplateInfo](r.rt, ctx, runtime.CallOptions{FreshVM: true}, "list")
}

// Validate checks both email exports in one fresh VM without listing
// templates, rendering a message or warming the pool.
func (r *Renderer) Validate(ctx context.Context) error {
	return r.rt.Validate(ctx)
}

// ValidateTemplates validates the email bundle in a fresh VM and verifies that every
// required template name is registered by the bundle's list export, without rendering
// any templates or consuming pooled VMs.
// When no required names are given, it behaves like Validate and checks both render
// and list exports without invoking list.
// Missing or empty required names return a *TemplateNotFoundError wrapping ErrTemplateNotFound.
func (r *Renderer) ValidateTemplates(ctx context.Context, required ...string) error {
	if len(required) == 0 {
		return r.Validate(ctx)
	}
	templates, err := r.Templates(ctx)
	if err != nil {
		return err
	}
	availableSet := make(map[string]struct{}, len(templates))
	available := make([]string, 0, len(templates))
	for _, tpl := range templates {
		if strings.TrimSpace(tpl.Name) == "" {
			continue
		}
		if _, dup := availableSet[tpl.Name]; dup {
			continue
		}
		availableSet[tpl.Name] = struct{}{}
		available = append(available, tpl.Name)
	}
	seenRequired := make(map[string]struct{}, len(required))
	var missing []string
	for _, name := range required {
		if _, dup := seenRequired[name]; dup {
			continue
		}
		seenRequired[name] = struct{}{}
		if strings.TrimSpace(name) == "" {
			missing = append(missing, name)
			continue
		}
		if _, ok := availableSet[name]; !ok {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		return &TemplateNotFoundError{
			Name:      missing[0],
			Missing:   missing,
			Available: available,
		}
	}
	return nil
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
