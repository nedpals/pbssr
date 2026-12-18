// Package pbssr embeds an in-process Goja JavaScript runtime for server-side
// rendering (SSR) over standard net/http types without requiring Node at runtime.
//
// # Ownership & Concurrency
//
// A [Renderer] owns its [runtime.Runtime] and VM pool. A [Site] owns the renderer
// and optional cache it creates, plus any site-owned disk root. A standalone
// [ResponseCache] borrows its Renderer and owns its cache state and background
// work; close both according to their separate lifetimes. Call Close or Shutdown
// when finished. Methods on Renderer, Site, and ResponseCache are safe for
// concurrent use from multiple goroutines. Borrowed accessors such as
// Renderer.Runtime, Site.Renderer, Site.Cache, and Site.StaticFS do not transfer
// ownership and remain valid only until the parent is closed.
//
// # Zero-Value Behavior
//
// Zero-value [Config], [SiteConfig], [CacheConfig], [HandlerOptions], and
// [FetchOptions] select documented production defaults: fresh single-use VMs per
// request ([Fresh]), bounded concurrency and request/response I/O,
// disabled fetch unless explicitly enabled, and private response headers by
// default. [Pooled] applies even to authenticated requests. [Auto] selects a
// branch per request. Execution settings never authorize shared caching.
// [NewResponseCache] opts in directly. Site catch-all routes require
// [CacheConfig.Allow]. [Site.ServeCachedPage] opts in after a host visibility check.
// These limits do not impose a Go heap quota.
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
