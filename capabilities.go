package pbssr

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/nedpals/playground/pbssr/runtime"
)

// CapabilitySupport classifies how a runtime, extension module, or renderer
// supports a declared capability. Partial support never claims full Web or
// Node.js compliance.
type CapabilitySupport = runtime.CapabilitySupport

const (
	CapabilitySupported   = runtime.CapabilitySupported
	CapabilityPartial     = runtime.CapabilityPartial
	CapabilityUnsupported = runtime.CapabilityUnsupported
)

// ErrUnsupportedCapability indicates that one or more explicit manifest
// capability requirements are not supported by the configured renderer.
var ErrUnsupportedCapability = errors.New("pbssr: unsupported capability requirement")

// ErrInvalidCapability and ErrCapabilityConflict report invalid or conflicting
// extension capability declarations.
var (
	ErrInvalidCapability    = runtime.ErrInvalidCapability
	ErrCapabilityConflict   = runtime.ErrCapabilityConflict
	reservedCapabilityToken = ".partial"
)

// Capability describes one declared capability and its honest support level.
type Capability = runtime.Capability

// CapabilityProvider is implemented by extensions declaring narrow capability
// entries. It is optional; runtime.Module remains a single-method interface.
type CapabilityProvider = runtime.CapabilityProvider

// CapabilityReport is a redacted, immutable snapshot of declared capability
// statuses derived from EffectiveConfig.
type CapabilityReport struct {
	// Capabilities are the declared capability entries for the current config.
	Capabilities []Capability `json:"capabilities"`
}

// Lookup returns the declared capability entry for id, if registered.
func (r CapabilityReport) Lookup(id string) (Capability, bool) {
	for _, c := range r.Capabilities {
		if c.ID == id {
			return c, true
		}
	}
	return Capability{}, false
}

// Probe returns the declared status for id, reporting unregistered IDs as
// unsupported without guessing or inferring bundle dependencies.
func (r CapabilityReport) Probe(id string) Capability {
	if c, ok := r.Lookup(id); ok {
		return c
	}
	return Capability{
		ID:     id,
		Status: CapabilityUnsupported,
		Notes:  "unknown capability",
	}
}

// CapabilityIssue describes a single unsatisfied capability requirement.
type CapabilityIssue struct {
	ID     string            `json:"id"`     // Required capability identifier.
	Status CapabilitySupport `json:"status"` // Declared support level.
	Reason string            `json:"reason"` // Reason the requirement was not satisfied.
}

// CapabilityCheckResult summarizes validation of explicit manifest requires
// against a CapabilityReport.
type CapabilityCheckResult struct {
	Satisfied   []Capability      `json:"satisfied,omitempty"`   // Requirements met at their minimum support level.
	Partial     []Capability      `json:"partial,omitempty"`     // Requirements met only by partial support.
	Unsupported []CapabilityIssue `json:"unsupported,omitempty"` // Requirements that were not satisfied.
}

// OK reports whether every requirement is satisfied at its declared minimum
// support level. Partial capabilities only satisfy requirements that explicitly
// opt in with the ".partial" suffix.
func (r CapabilityCheckResult) OK() bool {
	return len(r.Unsupported) == 0
}

// Err returns a *CapabilityError wrapping ErrUnsupportedCapability when any
// requirement is unsupported, or nil when all requirements are satisfied.
func (r CapabilityCheckResult) Err() error {
	if len(r.Unsupported) == 0 {
		return nil
	}
	return &CapabilityError{Issues: slices.Clone(r.Unsupported)}
}

// CapabilityError reports explicit capability requirements that the configured
// runtime or renderer cannot satisfy.
type CapabilityError struct {
	// Issues contains each unmet requirement.
	Issues []CapabilityIssue
}

func (e *CapabilityError) Error() string {
	if len(e.Issues) == 0 {
		return ErrUnsupportedCapability.Error()
	}
	parts := make([]string, len(e.Issues))
	for i, issue := range e.Issues {
		if issue.Reason != "" {
			parts[i] = fmt.Sprintf("%s (%s: %s)", issue.ID, issue.Status, issue.Reason)
		} else {
			parts[i] = fmt.Sprintf("%s (%s)", issue.ID, issue.Status)
		}
	}
	return fmt.Sprintf("%s: %s", ErrUnsupportedCapability.Error(), strings.Join(parts, "; "))
}

func (e *CapabilityError) Unwrap() error {
	return ErrUnsupportedCapability
}

// parsedCapabilityRequirement is an explicit minimum-support requirement:
// a plain capability ID requires Status "supported"; appending ".partial"
// explicitly accepts "supported" or "partial" (unsupported never passes).
type parsedCapabilityRequirement struct {
	ID      string
	Minimum CapabilitySupport
	raw     string
}

func parseCapabilityRequirement(raw string) (parsedCapabilityRequirement, bool) {
	if raw == "" || raw != strings.TrimSpace(raw) || !ValidCapabilityID(raw) {
		return parsedCapabilityRequirement{}, false
	}
	req := parsedCapabilityRequirement{ID: raw, Minimum: CapabilitySupported, raw: raw}
	if strings.HasSuffix(raw, reservedCapabilityToken) {
		id := strings.TrimSuffix(raw, reservedCapabilityToken)
		if !ValidCapabilityID(id) || strings.HasSuffix(id, reservedCapabilityToken) {
			return parsedCapabilityRequirement{}, false
		}
		req.ID = id
		req.Minimum = CapabilityPartial
	}
	return req, true
}

// CheckRequires validates explicit capability requirements against the report
// without attempting to auto-infer bundle dependencies. Requirement strings use
// the existing manifest requires array layout:
//
//   - "web.url" requires Status "supported".
//   - "web.crypto.partial" explicitly accepts "supported" or "partial"
//     support while still rejecting "unsupported" and unknown IDs.
//
// A partial capability never satisfies a plain (strict) requirement. Unknown
// IDs, unavailable capabilities, and invalid syntax are reported separately in
// Unsupported with their actual status when known.
func (r CapabilityReport) CheckRequires(requires []string) CapabilityCheckResult {
	var res CapabilityCheckResult
	if len(requires) == 0 {
		return res
	}
	seen := make(map[string]struct{}, len(requires))
	for _, raw := range requires {
		if _, dup := seen[raw]; dup {
			continue
		}
		seen[raw] = struct{}{}
		req, ok := parseCapabilityRequirement(raw)
		if !ok {
			res.Unsupported = append(res.Unsupported, CapabilityIssue{
				ID:     raw,
				Status: CapabilityUnsupported,
				Reason: "invalid capability ID syntax",
			})
			continue
		}
		probed := r.Probe(req.ID)
		switch probed.Status {
		case CapabilitySupported:
			res.Satisfied = append(res.Satisfied, probed)
		case CapabilityPartial:
			if req.Minimum == CapabilityPartial {
				res.Partial = append(res.Partial, probed)
				continue
			}
			reason := fmt.Sprintf("only partial support; require %q to explicitly accept partial support", req.ID+reservedCapabilityToken)
			if probed.Notes != "" {
				reason += " (" + probed.Notes + ")"
			}
			res.Unsupported = append(res.Unsupported, CapabilityIssue{
				ID:     probed.ID,
				Status: CapabilityPartial,
				Reason: reason,
			})
		default:
			reason := probed.Notes
			if reason == "" {
				reason = "not supported by configured runtime"
			}
			res.Unsupported = append(res.Unsupported, CapabilityIssue{
				ID:     probed.ID,
				Status: CapabilityUnsupported,
				Reason: reason,
			})
		}
	}
	return res
}

// mergeCapabilities merges validated extension module capabilities into a
// built-in capability list. A module may refine an unsupported built-in entry
// (for example installing an optional API subset), identical declarations are
// deduplicated, and any conflicting status/notes with an existing supported or
// partial built-in entry is rejected. Module capabilities are appended in
// sorted ID order for deterministic snapshots.
func mergeCapabilities(base []Capability, moduleCaps []Capability) ([]Capability, error) {
	out := append([]Capability(nil), base...)
	index := make(map[string]int, len(out))
	for i, cap := range out {
		index[cap.ID] = i
	}
	extra := make([]Capability, 0, len(moduleCaps))
	for _, cap := range moduleCaps {
		if i, exists := index[cap.ID]; exists {
			existing := out[i]
			switch {
			case existing.Status == CapabilityUnsupported:
				out[i] = cap
			case existing.Status == cap.Status && existing.Notes == cap.Notes:
				// Identical declaration: deduplicate.
			default:
				return nil, fmt.Errorf("%w: capability %q conflicts with built-in declaration", runtime.ErrCapabilityConflict, cap.ID)
			}
			continue
		}
		extra = append(extra, cap)
	}
	slices.SortFunc(extra, func(a, b Capability) int { return strings.Compare(a.ID, b.ID) })
	out = append(out, extra...)
	return out, nil
}

// CapabilitiesForConfig derives a redacted, immutable CapabilityReport from an
// EffectiveConfig snapshot and optional installed extension modules. Modules
// implementing runtime.CapabilityProvider contribute their declared capability
// entries without executing JavaScript, creating VMs, or calling policy
// callbacks. Invalid/conflicting declarations are rejected by
// Config.ValidateConfig and runtime.ModuleCapabilities; inspection keeps the
// built-in snapshot if validation was skipped.
func CapabilitiesForConfig(cfg EffectiveConfig, modules ...runtime.Module) CapabilityReport {
	fc := cfg.Capabilities

	inProcessFetch := Capability{
		ID:     "web.fetch.inprocess",
		Status: CapabilityUnsupported,
		Notes:  "requires Fetch.AllowFetch policy and a handler",
	}
	switch {
	case fc.InProcessFetchPolicy && fc.DefaultFetchHandler:
		inProcessFetch.Status = CapabilitySupported
		inProcessFetch.Notes = "in-process fetch policy and default handler configured (each subrequest still checked by policy)"
	case fc.InProcessFetchPolicy:
		inProcessFetch.Status = CapabilityPartial
		inProcessFetch.Notes = "in-process fetch policy configured without a default handler; requires per-call FetchOptions.Handler"
	}

	outboundFetch := Capability{
		ID:     "web.fetch.outbound",
		Status: CapabilityUnsupported,
		Notes:  "requires Fetch.AllowOutboundFetch without DisableOutboundFetch",
	}
	if fc.OutboundFetchPolicyActive {
		outboundFetch.Status = CapabilitySupported
		outboundFetch.Notes = "outbound fetch policy active (each hop checked by policy)"
	}

	jsCredentials := Capability{
		ID:     "web.fetch.js_credentials",
		Status: CapabilityUnsupported,
		Notes:  "requires Fetch.AllowJSCredentials",
	}
	if fc.JSFetchCredentials {
		jsCredentials.Status = CapabilitySupported
		jsCredentials.Notes = "JS-supplied credentials allowed on permitted in-process subrequests"
	}

	windowCap := Capability{
		ID:     "web.window",
		Status: CapabilityUnsupported,
		Notes:  "globalThis.window is not exposed; set Runtime.ExposeWindow for browser-assumed bundles",
	}
	if cfg.Runtime.ExposeWindow {
		windowCap.Status = CapabilityPartial
		windowCap.Notes = "globalThis.window alias enabled; not a browser DOM"
	}

	base := []Capability{
		// Core Web Platform capabilities provided by pbssr/runtime.
		{ID: "web.url", Status: CapabilitySupported, Notes: "WHATWG URL, URLSearchParams, URL.canParse, URL.parse"},
		{ID: "web.encoding", Status: CapabilitySupported, Notes: "TextEncoder, TextDecoder, TextEncoderStream, TextDecoderStream, atob, btoa"},
		{ID: "web.streams", Status: CapabilitySupported, Notes: "ReadableStream, WritableStream, TransformStream"},
		{ID: "web.streams.readable", Status: CapabilitySupported, Notes: "ReadableStream including from, tee, pipeTo, pipeThrough, and async iteration"},
		{ID: "web.streams.writable", Status: CapabilitySupported, Notes: "WritableStream"},
		{ID: "web.streams.transform", Status: CapabilitySupported, Notes: "TransformStream, TextEncoderStream, TextDecoderStream"},
		{ID: "web.events", Status: CapabilitySupported, Notes: "Event, CustomEvent, EventTarget, AbortController, AbortSignal, DOMException, MessageChannel"},
		{ID: "web.blob", Status: CapabilitySupported, Notes: "Blob, File, FormData (URL-encoded and multipart)"},
		{ID: "web.structured_clone", Status: CapabilitySupported, Notes: "structuredClone"},
		{ID: "web.crypto.random", Status: CapabilitySupported, Notes: "crypto.getRandomValues and crypto.randomUUID backed by Go crypto/rand"},

		// Partial Web Platform capabilities (never reported as full specification compliance).
		{ID: "web.crypto", Status: CapabilityPartial, Notes: "crypto.getRandomValues, crypto.randomUUID, and subtle SHA-1/256/384/512 digest + raw HMAC importKey/sign/verify only; not full Web Crypto"},
		{ID: "web.crypto.subtle", Status: CapabilityPartial, Notes: "SHA-1/256/384/512 digest and raw HMAC importKey/sign/verify only; not full Web Crypto"},
		{ID: "web.intl", Status: CapabilityPartial, Notes: "Go-backed Intl with Gregorian/Latin formatting and IANA timezones; not full ECMA-402/CLDR parity"},
		{ID: "web.timers", Status: CapabilityPartial, Notes: "execution-scoped setTimeout/setInterval/setImmediate and MessageChannel with bounded positive delays, clearing, and cumulative tick limits; no persistent event loop or Node timer handles"},
		{ID: "web.storage", Status: CapabilityPartial, Notes: "per-request in-memory localStorage and sessionStorage cleared between pooled runs; not persistent browser storage"},
		{ID: "web.performance", Status: CapabilityPartial, Notes: "performance.now, timeOrigin, and bounded User Timing marks/measures only; not full Performance API"},

		// Renderer Web Fetch module and config-dependent grants.
		{ID: "web.fetch", Status: CapabilitySupported, Notes: "Web Fetch API (fetch, Request, Response, Headers); subrequest dispatch requires explicit policy"},
		inProcessFetch,
		outboundFetch,
		jsCredentials,
		windowCap,

		// Explicitly unsupported browser DOM and Node.js capabilities.
		{ID: "web.dom", Status: CapabilityUnsupported, Notes: "browser DOM APIs (document, HTMLElement, MutationObserver) are not provided in Goja SSR"},
		{ID: "web.websocket", Status: CapabilityUnsupported, Notes: "WebSocket is not provided in Goja SSR"},
		{ID: "node.process", Status: CapabilityPartial, Notes: "sandboxed process.env (NODE_ENV only by default); not full Node.js process"},
		{ID: "node.fs", Status: CapabilityUnsupported, Notes: "Node.js filesystem APIs are not available in Goja SSR"},
		{ID: "node.net", Status: CapabilityUnsupported, Notes: "Node.js networking APIs are not available in Goja SSR"},
		{ID: "node.stream", Status: CapabilityUnsupported, Notes: "Node.js streams are not provided; use web.streams or stub in Vite"},
		{ID: "node.async_hooks", Status: CapabilityUnsupported, Notes: "full Node.js async_hooks is not built in; opt in to minimal AsyncLocalStorage (run/getStore) via pbssr/asynccontext or nodejs.Options{EnableAsyncLocalStorage: true}"},
		{ID: "node.child_process", Status: CapabilityUnsupported, Notes: "Node.js child_process is not available in Goja SSR"},
		{ID: "node.compat", Status: CapabilityUnsupported, Notes: "full Node.js runtime compatibility is not provided by Goja; use Web APIs or optional pbssr/nodejs"},
	}
	if len(modules) > 0 {
		moduleCaps, err := runtime.ModuleCapabilities(modules)
		if err == nil {
			if merged, mergeErr := mergeCapabilities(base, moduleCaps); mergeErr == nil {
				base = merged
			}
		}
	}
	return CapabilityReport{Capabilities: base}
}

// Capabilities returns a redacted, immutable snapshot of declared capability
// statuses for this Renderer, including capabilities declared by installed
// extension modules implementing runtime.CapabilityProvider. It does not load
// the bundle, initialize a VM, execute JavaScript, or run any policy callbacks.
func (r *Renderer) Capabilities() CapabilityReport {
	return CapabilitiesForConfig(r.EffectiveConfig(), r.cfg.Runtime.Modules...)
}

// ValidateCapabilities checks explicit manifest capability requirements against
// what this Renderer provides.
func (r *Renderer) ValidateCapabilities(requires []string) error {
	return r.Capabilities().CheckRequires(requires).Err()
}

// Capabilities returns a redacted, immutable snapshot of declared capability
// statuses for this Site's underlying Renderer.
func (s *Site) Capabilities() CapabilityReport {
	return s.renderer.Capabilities()
}
