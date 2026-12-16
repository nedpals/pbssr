# Security for application developers

PBSSR runs trusted application bundles and extensions in your Go process. A
fresh VM separates JavaScript state for one execution. Go state, native
resources, and application services remain shared. Run user-submitted code in
a separately isolated execution environment.

## Start with three questions

1. **Do I trust the bundle and its extensions?** Review the code you run.
   Treat requests and external data as untrusted.
2. **What access does it need?** Start without Fetch grants. Grant specific
   routes or outbound destinations and select credentials separately. Your Go
   handlers and data layer still authorize each caller.
3. **Could this be private?** Use HTTP `Auto` or `Private` and send the browser
   only what the visitor may see. A signed-out visitor can still be looking at
   an invitation, a reset link, or a personalized page.

HTTP rendering, email rendering and template listing, and direct runtime calls
use fresh VMs by default. Keep sensitive executions fresh.

| If you're building… | Start with… |
| --- | --- |
| A dashboard, invitation, or password-reset page | Private rendering and host authorization. Keep tokens and personalized values out of shared output. |
| A public marketing or newsletter page | Fresh rendering. Enable public caching only after checking the response and its variants. |
| A personal email | The email renderer. Fetch requires configuration, and the application owns delivery. |
| A direct JavaScript transformation of a customer document | A fresh runtime call. Give native modules only the inputs and privileges the operation requires. |

## Grant a specific capability

This renderer can dispatch two GET routes through a host handler. Use a
handler that applies the same authorization you require for other callers. A
route grant checks method and path. Add a query predicate if the query
constrains what the bundle may request.

```go
func newRenderer(assets fs.FS, api http.Handler) (*pbssr.Renderer, error) {
    allow, err := fetch.AllowRoutes("GET /api/posts", "GET /api/posts/{id}")
    if err != nil {
        return nil, err
    }
    return pbssr.New(pbssr.Config{
        Runtime: runtime.Config{Bundle: runtime.BundleFS(assets, "entry.cjs")},
        Fetch:   fetch.Config{Handler: api, AllowFetch: allow},
    }), nil
}
```

The caller closes the renderer. Its built-in Fetch policy governs requests
made through that API. Native modules and custom transports execute as trusted
Go code and can have their own I/O paths. Review their privileges and keep
authorization in the host. For composed configuration, put the handler,
transport, and grants together in `fetch.Config`. See the [Fetch options](../DOCS.md#fetch-routing-outbound-transport-and-security) and [extension guide](extensions.md).

Use the [effective configuration and capability probes](../DOCS.md#effective-configuration)
to inspect PBSSR settings. The host documents what custom extensions and
permission predicates can access.

## When you need more performance

**Pool only if the workload can safely reuse JavaScript state.** A pooled VM
can retain values in closures and objects. For HTTP, set
`FetchOptions.Policy.Isolation = pbssr.IsolationAllowPooled` only for a
`Public` workload after reviewing the bundle and extensions for retained
request data. Direct runtime callers can opt in with `AllowPooledVM: true` in
`CallOptions` or `RunOptions` when they have made the same review; the zero
value is a fresh VM.

**Cache only if the output is safe to share.** A public cache hit can serve a
response without executing JavaScript. If output varies with application context, assert
that the context is public and supply a partition that captures the relevant
variants. `FetchOptions.Policy.Visibility = pbssr.Public` with the default
`IsolationFresh` and `CachePolicyAuto` remains cache eligible: a hit skips VM creation
and a miss renders in a fresh VM. Set `Policy.Cache = pbssr.CachePolicyBypass` to skip
the response cache while preserving the applicable VM isolation choice; cache
bypass never grants pooling. Host privacy signals always override Public and
force private fresh execution, `Cache-Control: private, no-store`, and cache
bypass.

PBSSR also rechecks the response before sharing it. Late response headers can
prevent sharing, so classify private routes before rendering to protect VM
selection and cache lookup as well. See [request privacy](../DOCS.md#request-privacy)
and [caching](../DOCS.md#caching-and-singleflight).

## Plan for deployment

Set the application's canonical origin. Configure trusted proxies explicitly,
keep private bundles and source maps out of the public tree, and restrict dev
servers and email previews to trusted development environments. Apply CSP and
minimize data sent to the browser or email templates. Check the deployed
proxy and cache settings with both public and private responses.

PBSSR applies deadlines and I/O budgets within its supported APIs. Set host
HTTP deadlines and process resource limits for the application as a whole.
Native Go work needs to cooperate with cancellation. Byte budgets are not hard
Go heap quotas; see [SSR HTTP I/O limits and host deadlines](../DOCS.md#ssr-http-io-limits)
and the [measured defaults](../PERFORMANCE-BASELINE.md#consumer-resource-limits).
Keep production logging redacted, including any access logs or callbacks you install.

- [Runtime limits and effective configuration](../DOCS.md#effective-configuration)
- [Threat model, policy precedence, and verification evidence](security-model.md)
- [Invariant-to-evidence traceability matrix](security-traceability.md)
- [Security reporting and supported versions](../SECURITY.md)
