package pocketbase

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"time"

	"github.com/nedpals/playground/pbssr/email"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tools/mailer"
)

// MailerConfig configures a PocketBase-integrated email.Renderer adapter.
type MailerConfig struct {
	// PublicDir defaults to "./pb_public" when PublicFS is nil and Email has no explicit Dir/FS/BundlePath/BundleBytes.
	PublicDir string
	// PublicFS optionally supplies an embed.FS or other build filesystem instead of disk.
	PublicFS fs.FS
	// Defaults optionally returns baseline props merged under per-call props (e.g. siteName, origin, logoUrl).
	// Caller-supplied props take precedence over Defaults.
	Defaults func(core.App) map[string]any
	// Email optionally overrides email.Config defaults. Dev defaults to app.IsDev() and Logger forwards error/warn to app.Logger().
	Email email.Config
}

// Mailer renders email templates via pbssr/email and integrates with PocketBase's mailer and app lifecycle.
type Mailer struct {
	app      core.App
	renderer *email.Renderer
	defaults func(core.App) map[string]any
}

// NewMailer creates an eagerly initialized Mailer outside OnServe so hooks and tests work immediately.
func NewMailer(app core.App, cfg MailerConfig) *Mailer {
	ecfg := cfg.Email

	if cfg.PublicFS != nil && ecfg.FS == nil && len(ecfg.BundleBytes) == 0 && ecfg.Runtime.Bundle.IsZero() {
		ecfg.FS = cfg.PublicFS
	} else if ecfg.Dir == "" &&
		ecfg.FS == nil &&
		ecfg.BundlePath == "" &&
		len(ecfg.BundleBytes) == 0 &&
		ecfg.Runtime.Bundle.IsZero() {
		if cfg.PublicDir != "" {
			ecfg.Dir = cfg.PublicDir
		} else {
			ecfg.Dir = "./pb_public"
		}
	}

	if app != nil {
		if cfg.PublicFS == nil && ecfg.FS == nil && len(ecfg.BundleBytes) == 0 && !ecfg.Dev {
			ecfg.Dev = app.IsDev()
		}
		if ecfg.Runtime.Logger == nil {
			ecfg.Runtime.Logger = defaultJSLogger(app, "pbssr/email")
		}
	}

	m := &Mailer{
		app:      app,
		renderer: email.New(ecfg),
		defaults: cfg.Defaults,
	}

	if app != nil {
		app.OnTerminate().BindFunc(func(e *core.TerminateEvent) error {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if err := m.Shutdown(ctx); err != nil && e.App != nil {
				e.App.Logger().Warn("pbssr mailer shutdown", "error", err)
			}
			return e.Next()
		})
	}

	return m
}

// Render merges Defaults(app) under props and renders the named email template.
func (m *Mailer) Render(ctx context.Context, name string, props any) (email.Message, error) {
	merged, err := m.mergeProps(props)
	if err != nil {
		return email.Message{}, err
	}
	return m.renderer.Render(ctx, name, merged)
}

func (m *Mailer) mergeProps(props any) (any, error) {
	if m.defaults == nil {
		return props, nil
	}
	base := m.defaults(m.app)
	if len(base) == 0 {
		return props, nil
	}
	merged := maps.Clone(base)
	if props == nil {
		return merged, nil
	}
	if pm, ok := props.(map[string]any); ok {
		maps.Copy(merged, pm)
		return merged, nil
	}
	raw, err := json.Marshal(props)
	if err != nil {
		return nil, fmt.Errorf("pbssr/pocketbase: encode email props: %w", err)
	}
	var pm map[string]any
	if err := json.Unmarshal(raw, &pm); err != nil {
		return nil, fmt.Errorf("pbssr/pocketbase: decode email props object: %w", err)
	}
	maps.Copy(merged, pm)
	return merged, nil
}

// Populate renders the named template and writes HTML, Text, and non-empty Subject onto msg.
func (m *Mailer) Populate(ctx context.Context, msg *mailer.Message, name string, props any) error {
	if msg == nil {
		return errors.New("pbssr/pocketbase: mailer message is nil")
	}
	res, err := m.Render(ctx, name, props)
	if err != nil {
		return err
	}
	msg.HTML = res.HTML
	msg.Text = res.Text
	if res.Subject != "" {
		msg.Subject = res.Subject
	}
	return nil
}

// Send renders the named template onto msg, populates From from app settings when empty, and sends via app.NewMailClient().
func (m *Mailer) Send(ctx context.Context, msg *mailer.Message, name string, props any) error {
	if m.app == nil {
		return errors.New("pbssr/pocketbase: mailer app is nil")
	}
	if msg == nil {
		return errors.New("pbssr/pocketbase: mailer message is nil")
	}
	if err := m.Populate(ctx, msg, name, props); err != nil {
		return err
	}
	if msg.From.Address == "" && m.app.Settings() != nil {
		msg.From.Address = m.app.Settings().Meta.SenderAddress
		if msg.From.Name == "" {
			msg.From.Name = m.app.Settings().Meta.SenderName
		}
	}
	return m.app.NewMailClient().Send(msg)
}

// Renderer returns the underlying email.Renderer. The reference is borrowed
// from this Mailer; closing or shutting down the Mailer closes it.
func (m *Mailer) Renderer() *email.Renderer {
	return m.renderer
}

// Close closes the underlying email.Renderer.
func (m *Mailer) Close() error {
	return m.renderer.Close()
}

// Shutdown waits for active email renders and idle VM disposal to finish,
// respecting ctx's deadline.
func (m *Mailer) Shutdown(ctx context.Context) error {
	return m.renderer.Shutdown(ctx)
}
