package runtime

import (
	"errors"
	"fmt"
	"strings"
)

// CapabilitySupport classifies how a runtime, extension module, or renderer
// supports a declared capability. Partial support never claims full Web or
// Node.js compliance.
type CapabilitySupport string

const (
	CapabilitySupported   CapabilitySupport = "supported"
	CapabilityPartial     CapabilitySupport = "partial"
	CapabilityUnsupported CapabilitySupport = "unsupported"
)

// Capability describes one declared capability and its honest support level.
type Capability struct {
	ID     string            `json:"id"`              // Stable capability identifier.
	Status CapabilitySupport `json:"status"`          // Supported, partial, or unsupported.
	Notes  string            `json:"notes,omitempty"` // Human-readable scope or limitation.
}

// CapabilityProvider is an optional interface implemented by extensions that
// declare narrow capability entries for installed API subsets. runtime.Module
// intentionally remains a single-method interface. Capability metadata is
// descriptive, not authorization: Fetch policy checks and host permissions
// remain separate and are never implied by a declaration.
type CapabilityProvider interface {
	Capabilities() []Capability
}

var (
	// ErrInvalidCapability indicates an empty, malformed, reserved, or
	// unsupported-status capability declaration from an extension module.
	ErrInvalidCapability = errors.New("pbssr: invalid capability declaration")
	// ErrCapabilityConflict indicates two extension modules declared the same
	// capability ID with different status or notes.
	ErrCapabilityConflict = errors.New("pbssr: conflicting capability declaration")
)

// ValidCapabilityID reports whether id is a syntactically valid namespaced
// capability identifier (lowercase ASCII dot-separated segments, such as
// "web.fetch" or "web.streams.readable").
func ValidCapabilityID(id string) bool {
	if len(id) == 0 || len(id) > 128 {
		return false
	}
	parts := strings.Split(id, ".")
	if len(parts) < 2 {
		return false
	}
	for _, part := range parts {
		if len(part) == 0 {
			return false
		}
		for i := 0; i < len(part); i++ {
			c := part[i]
			isLower := c >= 'a' && c <= 'z'
			isDigit := c >= '0' && c <= '9'
			if i == 0 && !isLower {
				return false
			}
			if !isLower && !isDigit && c != '_' && c != '-' {
				return false
			}
		}
	}
	return true
}

// reservedCapabilitySuffix marks an explicit requirement syntax token such as
// "web.crypto.partial" (requires at least partial support). It is reserved so
// an extension cannot declare a capability whose ID is ambiguous with a
// requirement token.
const reservedCapabilitySuffix = ".partial"

// ValidateCapability validates a single extension capability declaration.
func ValidateCapability(cap Capability) error {
	if cap.ID == "" {
		return fmt.Errorf("%w: capability ID must not be empty", ErrInvalidCapability)
	}
	if !ValidCapabilityID(cap.ID) {
		return fmt.Errorf("%w: capability ID %q must be lowercase dot-separated segments", ErrInvalidCapability, cap.ID)
	}
	if strings.HasSuffix(cap.ID, reservedCapabilitySuffix) {
		return fmt.Errorf("%w: capability ID %q uses reserved requirement suffix %q", ErrInvalidCapability, cap.ID, reservedCapabilitySuffix)
	}
	switch cap.Status {
	case CapabilitySupported, CapabilityPartial, CapabilityUnsupported:
	default:
		return fmt.Errorf("%w: capability %q has invalid status %q", ErrInvalidCapability, cap.ID, cap.Status)
	}
	return nil
}

func safeCapabilities(provider CapabilityProvider) (caps []Capability, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			caps = nil
			err = fmt.Errorf("%w: capability provider panicked: %v", ErrInvalidCapability, recovered)
		}
	}()
	return provider.Capabilities(), nil
}

// ModuleCapabilities validates declarations from every non-nil module
// implementing CapabilityProvider and returns a defensive, deterministic slice
// (module order, with duplicate identical declarations deduplicated). It never
// initializes a VM, executes JavaScript, or invokes policy callbacks.
// Invalid declarations wrap ErrInvalidCapability and ErrInvalidConfig;
// conflicting declarations across modules wrap ErrCapabilityConflict and
// ErrInvalidConfig.
func ModuleCapabilities(modules []Module) ([]Capability, error) {
	var out []Capability
	declared := make(map[string]Capability)
	for i, mod := range modules {
		if mod == nil {
			continue
		}
		provider, ok := mod.(CapabilityProvider)
		if !ok {
			continue
		}
		caps, err := safeCapabilities(provider)
		if err != nil {
			return nil, fmt.Errorf("%w: module %d: %w", ErrInvalidConfig, i, err)
		}
		for _, cap := range caps {
			if err := ValidateCapability(cap); err != nil {
				return nil, fmt.Errorf("%w: module %d: %w", ErrInvalidConfig, i, err)
			}
			if previous, exists := declared[cap.ID]; exists {
				if previous.Status == cap.Status && previous.Notes == cap.Notes {
					continue
				}
				return nil, fmt.Errorf("%w: %w: capability %q is declared by multiple modules with different status or notes", ErrInvalidConfig, ErrCapabilityConflict, cap.ID)
			}
			declared[cap.ID] = cap
			out = append(out, cap)
		}
	}
	return out, nil
}
