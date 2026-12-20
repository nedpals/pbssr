# Plain JavaScript + Go starter

From the repository root:

```sh
go run -C examples/vanilla . -dev
```

Open <http://localhost:8080>. Edit `web/server/ssr/entry-server.js`, `web/client/index.html`, or
`web/client/assets/style.css`, then refresh. Requests execute the current JavaScript in
Goja; no Node process, frontend dependencies, or build step is needed. Go changes
require restarting the command. A malformed JavaScript edit produces a logged SSR
error; fix it and refresh again.

The native form works without client JavaScript. It posts to the SSR fetch handler,
which calls the Go API in process and returns a 303 redirect. Messages live in a
bounded in-memory list and reset on restart. This demonstration has no accounts or
persistence; use your application's authorization and CSRF policy for real actions.

Build an executable with embedded server code, HTML, and CSS:

```sh
go build -C examples/vanilla -o /tmp/pbssr-vanilla .
/tmp/pbssr-vanilla
```

The binary can run outside this directory. Only `/assets/` is exposed as static
files; the server entry and HTML template remain private. Use `-http` to change the
listen address and `-origin` to set the canonical public origin.

`main.go` demonstrates bounded rendering, startup warmup, selected request headers,
a subrequest allowlist, HTTP timeouts, and shutdown. `web/server/ssr/entry-server.js` implements
the framework-neutral `fetch(Request, context) -> Response` contract.

For dependencies or component frameworks, bundle your server entry with the Vite
plugin instead. This example deliberately renders HTML only and has no hydration
step. The local `replace` in `go.mod` lets it run from a checkout of this repository.
