package runtime

import (
	"errors"
	"fmt"
	"strings"

	"github.com/dop251/goja"
)

// GlobalOverrideProvider is an optional interface implemented by modules that
// intentionally replace core Web Platform globals (for example enabling a
// configured nodejs global URL or console replacement). Module registrations
// otherwise fail fast on accidental duplicate or conflicting globals instead of
// depending on slice order. Declarations must name existing core globals.
type GlobalOverrideProvider interface {
	GlobalOverrides() []string
}

var (
	// ErrInvalidGlobalOverride indicates an empty or unknown core global name
	// in a module's GlobalOverrides declaration.
	ErrInvalidGlobalOverride = errors.New("pbssr: invalid global override declaration")
	// ErrGlobalConflict indicates a module accidentally overwrote or removed a
	// core global or another module's global without an explicit override.
	ErrGlobalConflict = errors.New("pbssr: conflicting global registration")
)

func snapshotGlobalValues(vm *goja.Runtime) map[string]goja.Value {
	global := vm.GlobalObject()
	keys := global.Keys()
	out := make(map[string]goja.Value, len(keys))
	for _, key := range keys {
		out[key] = global.Get(key)
	}
	return out
}

func sameGlobalValue(a, b goja.Value) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.SameAs(b)
}

func moduleGlobalOverrides(mod Module, core map[string]goja.Value, index int) (map[string]bool, error) {
	provider, ok := mod.(GlobalOverrideProvider)
	if !ok {
		return nil, nil
	}
	var allowed map[string]bool
	for _, name := range provider.GlobalOverrides() {
		if name == "" || name != strings.TrimSpace(name) {
			return nil, fmt.Errorf("%w: module %d declares empty or padded global override %q", ErrInvalidGlobalOverride, index, name)
		}
		if _, isCore := core[name]; !isCore {
			return nil, fmt.Errorf("%w: module %d declares override for unknown core global %q", ErrInvalidGlobalOverride, index, name)
		}
		if allowed == nil {
			allowed = make(map[string]bool)
		}
		allowed[name] = true
	}
	return allowed, nil
}

func checkGlobalRegistrations(index int, before, after, core map[string]goja.Value, owners map[string]int, overrides map[string]bool) error {
	for name, previous := range before {
		next, exists := after[name]
		if !exists {
			if _, isCore := core[name]; isCore {
				if overrides[name] {
					continue
				}
				return fmt.Errorf("%w: module %d removed core global %q without an explicit GlobalOverrides declaration", ErrGlobalConflict, index, name)
			}
			if owner, owned := owners[name]; owned {
				return fmt.Errorf("%w: module %d removed global %q registered by module %d", ErrGlobalConflict, index, name, owner)
			}
			return fmt.Errorf("%w: module %d removed global %q", ErrGlobalConflict, index, name)
		}
		if sameGlobalValue(previous, next) {
			continue
		}
		if _, isCore := core[name]; isCore {
			if overrides[name] {
				continue
			}
			return fmt.Errorf("%w: module %d overwrote core global %q without an explicit GlobalOverrides declaration", ErrGlobalConflict, index, name)
		}
		if owner, owned := owners[name]; owned && owner != index {
			return fmt.Errorf("%w: module %d overwrote global %q registered by module %d", ErrGlobalConflict, index, name, owner)
		}
		return fmt.Errorf("%w: module %d overwrote global %q", ErrGlobalConflict, index, name)
	}
	for name := range after {
		if _, existed := before[name]; existed {
			continue
		}
		if owner, owned := owners[name]; owned {
			return fmt.Errorf("%w: module %d registered global %q already owned by module %d", ErrGlobalConflict, index, name, owner)
		}
		owners[name] = index
	}
	return nil
}
