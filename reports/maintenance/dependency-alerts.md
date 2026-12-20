# Dependency alert review

Reviewed 2026-12-20 for the Go 0.1.0 release.

## Imaging: GHSA-q7pp-wcgr-pffx

GitHub reports [GHSA-q7pp-wcgr-pffx](https://github.com/advisories/GHSA-q7pp-wcgr-pffx)
for `github.com/disintegration/imaging` through PocketBase in three module
manifests: `pocketbase`, `examples/pocketbase-react`, and
`examples/email-delivery`. It rates the issue low and lists no patched imaging
release. Keep these alerts open until a supported upstream fix and the affected
paths have been reviewed.

`go mod why -m github.com/disintegration/imaging` in the PocketBase workspace
traces the dependency through PocketBase's `apis` and `tools/filesystem`.
PocketBase decodes images and uses imaging to generate thumbnails. The
`golang.org/x/image/tiff` decoder at the pinned `v0.46.0` checks palette indexes
before returning paletted TIFF pixels, addressing the malformed-index path
reported in the advisory for images decoded through that decoder. This is not a
claim that all possible callers or image formats are unaffected: imaging's
scanner itself still indexes the palette without checking, and direct callers
can supply their own `image.Image` values.

An [upstream issue](https://github.com/disintegration/imaging/issues/165)
tracks the problem. A fix exists in an unmerged upstream change, but it is not
available as a tagged imaging release; the repository keeps the upstream
version rather than introducing a fork or `replace` directive. Applications
using PocketBase file uploads should follow PocketBase's security guidance and
restrict untrusted upload formats and image processing as appropriate.

## Babel: GHSA-4x5r-pxfx-6jf8

The SSR fixture's development-only `@babel/core` dependency was updated from
`7.29.0` to `7.29.21`, above the patched `7.29.6` version listed in
[GHSA-4x5r-pxfx-6jf8](https://github.com/advisories/GHSA-4x5r-pxfx-6jf8).
The locked fixture dependencies install and its frontend bundles build with
the update. The npm package has no production dependency on Babel.

## Retracted mimetype version

The clean PocketBase consumer check reported that
`github.com/gabriel-vasile/mimetype` v1.4.15 was retracted because specially
crafted CDF files can cause quadratic processing time. The PocketBase adapter
and its examples now select v1.4.17, which includes the upstream CDF changes;
see the [v1.4.17 release notes](https://github.com/gabriel-vasile/mimetype/releases/tag/v1.4.17).
