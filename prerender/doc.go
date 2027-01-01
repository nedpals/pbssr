// Package prerender exports selected SSR pages and safe public client assets
// from a pbssr.Site into a standalone static directory.
//
// # Caller responsibilities
//
// The caller owns the *pbssr.Site passed to [Export] and must configure it with
// caching disabled (SiteConfig.Cache == nil) and streaming disabled
// (SiteConfig.Stream == false). [Export] checks site.Cache() != nil up front
// and relies on Site.RenderPageResponse(nil, ...) to reject streaming or
// closed sites.
//
// [Export] generates a fresh anonymous GET request for each canonical
// slash-terminated route under BaseURL (including the site's mount path),
// applies Options.Options if set, rejects injected credentials, unsafe
// responses, and non-identity Content-Encoding headers, and maps "/x/" to
// "x/index.html" ("/" to "index.html"). Output paths are converted with
// [filepath.Localize] to honor target OS path rules, and case-insensitive
// collisions across routes and static assets are rejected on all platforms.
//
// Regular public files from site.StaticFS() are copied alongside rendered
// pages, skipping the root shell "index.html", private paths reported by
// site.IsPrivatePath, and non-regular entries (such as symlinks).
//
// # Destination ownership
//
// Every exported directory contains a regular marker file named
// ".pbssr-prerender" with the exact contents "pbssr-prerender-v1\n". [Export]
// writes into a destination only when the path does not yet exist, is an empty
// directory, or is a non-empty directory containing that exact marker file.
// Symlinks, regular files, non-empty unowned directories, filesystem roots, the
// current working directory or its ancestors, the user home directory or its
// ancestors, os.TempDir() itself, and paths equal to or inside site.StaticFS()
// are rejected without deleting or modifying them.
//
// Because pbssr.Site does not expose its raw PublicDir path, [Export] detects
// StaticFS overlap using os.SameFile against Destination and its ancestors.
// Callers must still avoid pointing Destination at an empty parent that could
// alias their build directory.
//
// # Staging and concurrent publication
//
// All pages and assets are staged in a sibling temporary directory on the same
// filesystem as Destination. Before publication, the staging directory mode is
// updated to 0o755 so the exported root is readable and traversable by other
// users instead of retaining os.MkdirTemp's 0o700 mode. Any render, validation,
// copy, collision, or cancellation error removes the staging directory (joining
// any cleanup error onto the returned error) and leaves any prior export
// untouched. A successful replacement swaps the entire directory tree, which
// drops stale pages and stale static assets.
//
// Publication swaps are serialized by a single sibling exclusive lock file
// (".pbssr-prerender-<hash>.lock" created with O_CREATE|O_EXCL and removed on
// unlock), covering both in-process and cross-process callers. Lock-removal
// failures are joined onto the returned error. If a process terminates abruptly
// (for example, SIGKILL) during the brief swap window, an operator must remove
// the stale sibling lock file. On POSIX filesystems without a portable stdlib
// directory-exchange syscall, replacing an existing directory uses two
// renames (destination to sibling backup, then staging to destination) with
// automatic rollback if the second rename fails.
package prerender
