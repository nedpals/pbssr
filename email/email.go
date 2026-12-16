package email

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/dop251/goja"
	"github.com/nedpals/playground/pbssr/internal/entry"
	"github.com/nedpals/playground/pbssr/internal/manifest"
	"github.com/nedpals/playground/pbssr/runtime"
)

const (
	defaultBundlePath      = "server/email/entry-email.cjs"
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
	// ErrUnsupportedCapability is returned when a target manifest requires a
	// capability that the offline email renderer does not provide.
	ErrUnsupportedCapability = errors.New("pbssr/email: unsupported capability requirement")

	// ErrBundleNotFound is returned when the configured email bundle file does not exist.
	ErrBundleNotFound = runtime.ErrBundleNotFound
	// ErrBusy indicates that all configured email render slots are in use.
	ErrBusy = runtime.ErrBusy
	// ErrClosed is returned when Render, Templates, Validate, or ValidateTemplates is called on a closed Renderer.
	ErrClosed = runtime.ErrClosed
	// ErrInvalidConfig wraps email/runtime configuration validation failures.
	ErrInvalidConfig = runtime.ErrInvalidConfig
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
	// Dir is the build directory containing server/email/pbssr-manifest.json
	// (or the fallback server/email/entry-email.cjs) when FS, BundlePath, and BundleBytes are unset.
	Dir string
	// FS optionally supplies an fs.FS (such as embed.FS) from which the email
	// manifest or BundlePath is read.
	FS fs.FS
	// BundlePath explicitly overrides manifest-driven entry discovery (default
	// "server/email/entry-email.cjs" relative to Dir or FS).
	BundlePath string
	// BundleBytes supplies an in-memory email bundle directly.
	BundleBytes []byte
	// BundleName is the virtual filename used in stack traces when BundleBytes is set (default "entry-email.cjs").
	BundleName string
	// GlobalName is the global object exposed by the IIFE email bundle (default "__PB_EMAIL__").
	GlobalName string
	// Dev checks disk entry bytes on use. Runtime.Bundle controls its own reload policy.
	Dev bool
	// Runtime.Bundle overrides email source fields and keeps its own reload policy.
	// GlobalName here wins over Runtime.GlobalName.
	// Email-tuned defaults when zero: MaxConcurrent=2, PoolSize=2, MaxIdleTime=1m, MaxRendersPerVM=200, RenderTimeout=3s.
	// Runtime follows runtime.Config limit semantics: zero selects defaults,
	// positive values are explicit bounds, and negative values require the
	// documented sentinels (runtime.NoTimeout/Unlimited) or fail validation.
	Runtime runtime.Config
}

// ValidateConfig checks the embedded runtime configuration. It does not load
// the bundle or create VMs. Errors wrap runtime.ErrInvalidConfig (aliased as
// ErrInvalidConfig).
func (cfg Config) ValidateConfig() error {
	return cfg.Runtime.ValidateConfig()
}

// Renderer renders email templates in fresh Goja VMs without HTTP or fetch bindings by default.
// Rendering is offline; delivery is the host application’s responsibility.
type Renderer struct {
	rt      *runtime.Runtime
	initErr error
}

// emailCapabilityStatuses lists capability IDs available to offline email VMs.
// Fetch APIs, browser DOM, and Node runtime modules are intentionally absent.
var emailCapabilityStatuses = map[string]string{
	"web.url":               "supported",
	"web.encoding":          "supported",
	"web.streams":           "supported",
	"web.streams.readable":  "supported",
	"web.streams.writable":  "supported",
	"web.streams.transform": "supported",
	"web.events":            "supported",
	"web.blob":              "supported",
	"web.structured_clone":  "supported",
	"web.crypto.random":     "supported",
	"web.crypto":            "partial",
	"web.crypto.subtle":     "partial",
	"web.intl":              "partial",
	"web.timers":            "partial",
	"web.storage":           "partial",
	"web.performance":       "partial",
	"node.process":          "partial",
}

func validateEmailRequires(requires []string, exposeWindow bool, modules []runtime.Module) error {
	if len(requires) == 0 {
		return nil
	}
	statuses := make(map[string]runtime.CapabilitySupport, len(emailCapabilityStatuses)+len(modules)+1)
	for id, st := range emailCapabilityStatuses {
		statuses[id] = runtime.CapabilitySupport(st)
	}
	if exposeWindow {
		statuses["web.window"] = runtime.CapabilityPartial
	}
	if len(modules) > 0 {
		modCaps, err := runtime.ModuleCapabilities(modules)
		if err != nil {
			return err
		}
		for _, c := range modCaps {
			if existing, ok := statuses[c.ID]; !ok || existing == runtime.CapabilityUnsupported {
				statuses[c.ID] = c.Status
			}
		}
	}
	seen := make(map[string]struct{}, len(requires))
	var issues []string
	for _, raw := range requires {
		if _, dup := seen[raw]; dup {
			continue
		}
		seen[raw] = struct{}{}
		if raw == "" || raw != strings.TrimSpace(raw) {
			issues = append(issues, fmt.Sprintf("%s (invalid capability ID syntax)", raw))
			continue
		}
		id := raw
		acceptPartial := false
		if strings.HasSuffix(raw, ".partial") {
			id = strings.TrimSuffix(raw, ".partial")
			if strings.HasSuffix(id, ".partial") || !manifest.ValidCapabilityID(id) {
				issues = append(issues, fmt.Sprintf("%s (invalid capability ID syntax)", raw))
				continue
			}
			acceptPartial = true
		} else if !manifest.ValidCapabilityID(raw) {
			issues = append(issues, fmt.Sprintf("%s (invalid capability ID syntax)", raw))
			continue
		}
		status, ok := statuses[id]
		if !ok || status == runtime.CapabilityUnsupported {
			issues = append(issues, fmt.Sprintf("%s (unsupported by offline email renderer)", raw))
			continue
		}
		if status == runtime.CapabilityPartial && !acceptPartial {
			issues = append(issues, fmt.Sprintf("%s (only partial support; require %q to explicitly accept partial support)", id, id+".partial"))
		}
	}
	if len(issues) > 0 {
		return fmt.Errorf("%w: %s", ErrUnsupportedCapability, strings.Join(issues, "; "))
	}
	return nil
}

// Select an explicit Runtime.Bundle, else email Bytes, explicit BundlePath, or
// manifest-driven FS/disk sources. Explicit overrides carry their own name,
// global name, and reload mode and never consult the manifest.
func (cfg Config) bundleFor(targetManifest *manifest.BuildManifest, manifestErr error) runtime.Bundle {
	if !cfg.Runtime.Bundle.IsZero() {
		return cfg.Runtime.Bundle
	}
	if len(cfg.BundleBytes) != 0 {
		return runtime.BundleBytes(cmp.Or(cfg.BundleName, defaultBundleName), cfg.BundleBytes)
	}
	if cfg.BundlePath != "" {
		if cfg.FS != nil {
			return runtime.BundleFS(cfg.FS, strings.TrimPrefix(filepath.ToSlash(cfg.BundlePath), "/"))
		}
		name := cfg.BundlePath
		if cfg.Dir != "" && !filepath.IsAbs(name) {
			name = filepath.Join(cfg.Dir, name)
		}
		b := runtime.BundleFile(name)
		if cfg.Dev {
			b = b.WithDevReload()
		}
		return b
	}
	if manifestErr != nil {
		return runtime.Bundle{}
	}
	entryPath := defaultBundlePath
	if targetManifest != nil {
		entryPath = targetManifest.EffectiveEntry()
	}
	if cfg.FS != nil {
		return runtime.BundleFS(cfg.FS, strings.TrimPrefix(filepath.ToSlash(entryPath), "/"))
	}
	if cfg.Dir != "" {
		b := runtime.BundleFile(filepath.Join(cfg.Dir, filepath.FromSlash(entryPath)))
		if cfg.Dev {
			b = b.WithDevReload()
		}
		return b
	}
	return runtime.Bundle{}
}

func loadManifest(cfg Config) (*manifest.BuildManifest, error) {
	if !cfg.Runtime.Bundle.IsZero() || len(cfg.BundleBytes) != 0 || cfg.BundlePath != "" {
		return nil, nil
	}
	if cfg.FS != nil {
		targetManifest, err := manifest.LoadTargetManifest(cfg.FS, manifest.ManifestKindEmail)
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return targetManifest, err
	}
	if cfg.Dir != "" {
		targetManifest, err := manifest.LoadTargetManifest(os.DirFS(cfg.Dir), manifest.ManifestKindEmail)
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return targetManifest, err
	}
	return nil, nil
}

// New creates a new email Renderer with lazy bundle loading.
func New(cfg Config) *Renderer {
	r := cfg.Runtime
	targetManifest, manifestErr := loadManifest(cfg)
	r.Bundle = cfg.bundleFor(targetManifest, manifestErr)
	globalName := cfg.GlobalName
	if globalName == "" && targetManifest != nil {
		globalName = targetManifest.EffectiveGlobal()
	}
	r.GlobalName = cmp.Or(globalName, r.GlobalName, defaultGlobalName)
	r.MaxConcurrent = cmp.Or(r.MaxConcurrent, defaultMaxConcurrent)
	r.PoolSize = cmp.Or(r.PoolSize, defaultPoolSize)
	r.MaxIdleTime = cmp.Or(r.MaxIdleTime, defaultMaxIdleTime)
	r.MaxRendersPerVM = cmp.Or(r.MaxRendersPerVM, defaultMaxRendersPerVM)
	renderer := &Renderer{rt: runtime.NewWithEntryCheck(r, checkEmailEntry)}
	if manifestErr != nil {
		renderer.initErr = manifestErr
	} else if targetManifest != nil {
		renderer.initErr = validateEmailRequires(targetManifest.Requires, r.ExposeWindow, r.Modules)
	}
	return renderer
}

func (r *Renderer) preflightError() error {
	if r == nil {
		return errors.New("pbssr/email: nil renderer")
	}
	return r.initErr
}

func checkEmailEntry(obj *goja.Object, _ string) error {
	if _, _, err := entry.Resolve(obj, "render"); err != nil {
		return err
	}
	_, _, err := entry.Resolve(obj, "list")
	return err
}

// Render renders the named email template with the provided props in a fresh VM.
// Empty or unknown template names return a *TemplateNotFoundError wrapping ErrTemplateNotFound.
func (r *Renderer) Render(ctx context.Context, name string, props any) (Message, error) {
	if err := r.preflightError(); err != nil {
		return Message{}, err
	}
	if strings.TrimSpace(name) == "" {
		return Message{}, &TemplateNotFoundError{
			Name:    name,
			Missing: []string{name},
		}
	}
	msg, err := runtime.CallWithOptions[Message](r.rt, ctx, runtime.CallOptions{}, "render", name, props)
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
	if err := r.preflightError(); err != nil {
		return nil, err
	}
	return runtime.CallWithOptions[[]TemplateInfo](r.rt, ctx, runtime.CallOptions{}, "list")
}

// ValidateConfig reports configuration validation errors captured by the
// underlying runtime.
func (r *Renderer) ValidateConfig() error {
	return r.rt.ValidateConfig()
}

// Validate checks both email exports in one fresh VM without listing
// templates, rendering a message, or retaining idle VMs. The compiled program
// is cached per build revision so fresh Render calls amortize compilation.
func (r *Renderer) Validate(ctx context.Context) error {
	if err := r.preflightError(); err != nil {
		return err
	}
	return r.rt.Validate(ctx)
}

// ValidateTemplates validates the email bundle in a fresh VM and verifies that every
// required template name is registered by the bundle's list export, without rendering
// any templates or consuming pooled VMs.
// When no required names are given, it behaves like Validate and checks both render
// and list exports without invoking list.
// Missing or empty required names return a *TemplateNotFoundError wrapping ErrTemplateNotFound.
func (r *Renderer) ValidateTemplates(ctx context.Context, required ...string) error {
	if err := r.preflightError(); err != nil {
		return err
	}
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

// Close closes the underlying runtime and starts draining idle VMs without
// waiting for active work. Close is idempotent and safe under concurrent uses.
func (r *Renderer) Close() error {
	return r.rt.Close()
}

// Shutdown calls Close and waits for active renders, validations, idle
// disposal, and DispatchAsync workers to finish, respecting ctx's deadline.
// On expiry it requests cancellation of active operations and returns ctx.Err();
// call Shutdown again with a fresh context to wait for completion. Shutdown is
// idempotent and safe under concurrent/repeated calls.
func (r *Renderer) Shutdown(ctx context.Context) error {
	return r.rt.Shutdown(ctx)
}

// Stats returns a snapshot of the underlying runtime's counters and pool state.
func (r *Renderer) Stats() runtime.Stats {
	return r.rt.Stats()
}

// Runtime returns the underlying pbssr/runtime.Runtime. The reference is
// borrowed from this Renderer: ownership is not transferred, and closing or
// shutting down the Renderer closes the returned Runtime. Direct runtime calls
// use runtime reuse semantics and do not inherit the fresh email render
// guarantee.
func (r *Renderer) Runtime() *runtime.Runtime {
	return r.rt
}
