package runtime

import (
	_ "embed"
	"fmt"

	"github.com/dop251/goja"
)

//go:embed shims/events.js
var shimEventsJS string

//go:embed shims/clone.js
var shimCloneJS string

//go:embed shims/streams.js
var shimStreamsJS string

//go:embed shims/blob.js
var shimBlobJS string

//go:embed shims/intl.js
var shimIntlJS string

type compiledShim struct {
	name string
	prog *goja.Program
}

// Execution order is significant: later shims (e.g. blob.js, clone.js) depend
// on globals installed by earlier ones (events.js, streams.js). intl.js must
// run after Go's installIntlAPI so it only acts as a fallback if Intl is still
// undefined.
var compiledWebAPIShims = []compiledShim{
	{name: "shims/events.js", prog: goja.MustCompile("pbssr-shims/events.js", shimEventsJS, false)},
	{name: "shims/clone.js", prog: goja.MustCompile("pbssr-shims/clone.js", shimCloneJS, false)},
	{name: "shims/streams.js", prog: goja.MustCompile("pbssr-shims/streams.js", shimStreamsJS, false)},
	{name: "shims/blob.js", prog: goja.MustCompile("pbssr-shims/blob.js", shimBlobJS, false)},
	{name: "shims/intl.js", prog: goja.MustCompile("pbssr-shims/intl.js", shimIntlJS, false)},
}

func runWebAPIShims(vm *goja.Runtime) error {
	for _, s := range compiledWebAPIShims {
		if _, err := vm.RunProgram(s.prog); err != nil {
			return fmt.Errorf("%s: %w", s.name, err)
		}
	}
	return nil
}
