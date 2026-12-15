module github.com/nedpals/playground/pbssr/examples/extensions

go 1.27.0

require (
	github.com/dop251/goja v0.0.0-20261117132507-c18a77e471d9
	github.com/dop251/goja_nodejs v0.0.0-20260212111938-1f56ff5bcf14
	github.com/nedpals/playground/pbssr v0.0.0
	github.com/nedpals/playground/pbssr/nodejs v0.0.0
)

require (
	github.com/dlclark/regexp2/v2 v2.11.0 // indirect
	github.com/dop251/base64dec v0.0.0-20231022112746-c6c9f9a96217 // indirect
	github.com/go-sourcemap/sourcemap v2.1.4+incompatible // indirect
	github.com/google/pprof v0.0.0-20240727154555-813a5fbdbec8 // indirect
	github.com/nationallibraryofnorway/whatwg-url v0.9.1 // indirect
	golang.org/x/net v0.64.0 // indirect
	golang.org/x/text v0.44.0 // indirect
)

replace (
	github.com/nedpals/playground/pbssr => ../..
	github.com/nedpals/playground/pbssr/nodejs => ../../nodejs
)
