package fetch

import (
	_ "embed"

	"github.com/dop251/goja"
)

//go:embed shims/headers.js
var shimHeadersJS string

//go:embed shims/formdata.js
var shimFormDataJS string

//go:embed shims/fetch_types.js
var shimFetchTypesJS string

//go:embed shims/fetch_wrapper.js
var shimFetchWrapperJS string

var (
	compiledHeaders      = goja.MustCompile("pbssr-fetch-shims/headers.js", shimHeadersJS, false)
	compiledFormData     = goja.MustCompile("pbssr-fetch-shims/formdata.js", shimFormDataJS, false)
	compiledFetchTypes   = goja.MustCompile("pbssr-fetch-shims/fetch_types.js", shimFetchTypesJS, false)
	compiledFetchWrapper = goja.MustCompile("pbssr-fetch-shims/fetch_wrapper.js", shimFetchWrapperJS, false)
)
