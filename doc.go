// Package pbssr embeds an in-process Goja JavaScript runtime for server-side
// rendering (SSR) over standard net/http types without requiring Node at runtime.
//
// # Ownership & Concurrency
//
// A [Renderer], [Site], or [ResponseCache] owns its underlying [runtime.Runtime],
// VM pool, and any site-owned disk root. Callers must call Close or Shutdown
// when finished. Methods on Renderer, Site, and ResponseCache are safe for
// concurrent use from multiple goroutines. Borrowed accessors such as
// Renderer.Runtime, Site.Renderer, Site.Cache, and Site.StaticFS do not transfer
// ownership and remain valid only until the parent is closed.
//
// # Zero-Value Behavior
//
// Zero-value [Config], [SiteConfig], [CacheConfig], [HandlerOptions], and
// [FetchOptions] select documented production defaults: fresh single-use VMs per
// request ([IsolationFresh]), bounded memory/concurrency/body limits, disabled
// fetch unless explicitly enabled, and private response headers by default.
// Negative numeric limits are rejected by ValidateConfig/Validate/NewSite unless
// they match a documented sentinel such as [NoTimeout] or [Unlimited].
//
// # Failure Semantics
//
// [New] initializes lazily and defers bundle/config errors until Validate,
// Fetch, or ServeFetch; [NewSite] validates configuration and build manifests
// eagerly before serving. Errors preserve sentinel identity for [ErrInvalidConfig],
// [ErrBundleNotFound], [ErrBundleTooLarge], [ErrBusy], [ErrClosed],
// [ErrFetchLimitExceeded], [ErrRequestBodyTooLarge], [ErrResponseBodyTooLarge],
// [ErrRequestHeadersTooLarge], [ErrResponseHeadersTooLarge], and
// [ErrUnsupportedCapability]. [Handler] and [Site] never leak JavaScript stack
// traces in HTTP responses.
package pbssr
