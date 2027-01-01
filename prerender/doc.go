// Package prerender generates selected SSR pages and safe public client assets
// from a pbssr.Site. Use [Generate] to stream entries to a callback or [Export]
// to publish a standalone static directory.
//
// # Caller responsibilities
//
// The caller owns the *pbssr.Site passed to [Generate] or [Export] and must
// configure it with caching and streaming disabled
// (SiteConfig.Cache == nil and SiteConfig.Stream == false). A closed site
// fails on the first render.
//
// For each canonical, slash-terminated route under BaseURL (including the site
// mount path), both functions build a fresh anonymous GET request, run the
// optional per-request options callback, and reject injected credentials, unsafe
// responses, and non-identity Content-Encoding headers. Routes map "/" to
// "index.html" and "/x/" to "x/index.html". Case-insensitive path collisions
// across routes and static assets are rejected on all platforms.
//
// Regular public files from site.StaticFS() are emitted after rendered pages.
// Both functions skip the root shell "index.html", private paths reported by
// site.IsPrivatePath, and non-regular entries such as symlinks.
//
// # Streaming generation
//
// [Generate] creates and modifies no output filesystem paths and adds no
// publication metadata such as ".pbssr-prerender". If the caller's routes or
// public files already use that name, Generate treats it as ordinary input.
// After preflighting inputs, mount matching, routes, static entries, and
// collisions, it calls emit synchronously one file at a time with canonical
// slash-separated relative names. Pages follow Routes order, then assets
// follow in lexical order.
//
// Each body io.Reader passed to emit is borrowed and valid only until emit
// returns. Generate passes one buffered page at a time and streams regular
// files from site.StaticFS().
//
// See [Generate] for cancellation and partial results.
//
// # Directory export and ownership
//
// [Export] is the filesystem adapter over the same generation pipeline. It
// converts slash-separated relative names with [filepath.Localize] to match
// target OS path rules and reserves the root marker file ".pbssr-prerender",
// rejecting case-insensitive collisions across routes, static files, and static
// directories.
//
// Every exported directory contains a regular file named ".pbssr-prerender"
// with the exact contents "pbssr-prerender-v1\n". [Export] writes into
// Destination only when the path does not exist, is an empty directory, or is a
// non-empty directory containing that exact marker file. Without deleting or
// modifying them, it rejects symlinks, regular files, non-empty unowned
// directories, filesystem roots, the current working directory or its
// ancestors, the user home directory or its ancestors, os.TempDir() itself, and
// paths equal to or inside site.StaticFS().
//
// Because pbssr.Site does not expose its raw PublicDir path, [Export] checks
// Destination and its ancestors against the site.StaticFS() root using
// os.SameFile. Callers must still avoid pointing Destination at a directory
// that overlaps their build output across paths where os.SameFile cannot match.
//
// # Staging and concurrent publication
//
// [Export] writes all pages, assets, and the marker file into a sibling
// temporary directory on the same filesystem as Destination. Before
// publication, it changes the staging directory mode to 0o755 so the published
// root is readable and traversable by other users instead of keeping
// os.MkdirTemp's 0o700 mode. Any error before publication removes the staging
// directory (joining any cleanup error onto the returned error) and leaves any
// prior export untouched. A successful replacement swaps the entire directory
// tree, dropping stale pages and stale static assets.
//
// [Export] uses a sibling lock file to serialize publication, including across
// processes. It waits up to five seconds for the lock or until ctx is canceled,
// then checks destination ownership again while holding the lock. If the
// publishing process dies while holding it, remove the stale
// ".pbssr-prerender-<hash>.lock" file before retrying. Export reports any error
// removing the lock.
//
// When Destination already exists, Export moves it to a sibling backup, then
// renames the staging directory into place. The destination is absent in the
// brief interval between those operations. If the second rename fails,
// [Export] restores the backup and reports both errors if restoration also
// fails. If backup removal fails after publication, the new export stays in
// place and Export returns the removal error.
package prerender
