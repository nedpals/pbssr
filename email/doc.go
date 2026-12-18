// Package email renders React Email and JavaScript email templates in-process
// with [runtime.Runtime] and returns transport-independent [Message] values
// (HTML, Text, and optional Subject).
//
// # Ownership & Concurrency
//
// A [Renderer] owns its underlying [runtime.Runtime] and must be closed with
// Close or Shutdown when no longer needed. Renderer and [Template.Render] are
// safe for concurrent use from multiple goroutines. [Renderer.Runtime] returns a
// borrowed reference without transferring ownership. By default, every Render, Templates,
// Validate, and ValidateTemplates call runs in a fresh single-use Goja VM
// without Fetch bindings or Node runtime modules.
//
// # Zero-Value Behavior
//
// Zero-value [Config] selects email-tuned runtime defaults (GlobalName "__PB_EMAIL__",
// MaxConcurrent=2, RenderTimeout=3s).
// Set Runtime.Execution to runtime.Pooled() only for stateless templates.
// [Config.Dir] and [Config.FS] discover server/email/pbssr-manifest.json (falling
// back to server/email/entry-email.cjs); setting [Config.Runtime].Bundle overrides
// Dir, FS, and Dev and uses its own bundle name, GlobalName, and reload policy.
//
// # Failure Semantics
//
// [New] defers bundle loading and manifest/capability validation errors until
// Validate, ValidateTemplates, Templates, or Render. Missing or empty template
// names return [TemplateNotFoundError] wrapping [ErrTemplateNotFound]; empty
// rendered HTML returns [ErrInvalidResult]; runtime errors wrap
// [ErrBundleNotFound], [ErrInvalidConfig], [ErrBusy], [ErrClosed], or
// [ErrUnsupportedCapability]. Delivery, recipients, and subject fallback wording
// remain the caller's responsibility.
package email
