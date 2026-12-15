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

// This is dist/polyfill.js from web-streams-polyfill@4.3.0, embedded so Go
// consumers get the same stream constructors without a JavaScript build step.
// Go module ZIPs omit directories named vendor.
//
//go:embed shims/third_party/web-streams-polyfill/polyfill.js
var webStreamsPolyfillJS string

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

// The text encoding and Blob shims use the upstream stream constructors.
// intl.js runs after Go's installIntlAPI and supplies a fallback.
var compiledWebAPIShims = []compiledShim{
	{name: "shims/events.js", prog: goja.MustCompile("pbssr-shims/events.js", shimEventsJS, false)},
	{name: "shims/clone.js", prog: goja.MustCompile("pbssr-shims/clone.js", shimCloneJS, false)},
	{name: "web-streams-polyfill", prog: goja.MustCompile("web-streams-polyfill/polyfill.js", webStreamsPolyfillJS, false)},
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
