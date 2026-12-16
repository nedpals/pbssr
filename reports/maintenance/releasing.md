# Release maintenance

PBSSR is pre-release. This document records the work required for a future release; it does not approve repository creation, Go module publication, an npm release, or a specific version. The `0.1.0` currently present in package metadata is not evidence that the package was published. The release policy and supported-version policy remain unresolved; see [history reconciliation](history-reconciliation.md) and [release verification](release-verification.md).

## Before preparing a release

1. Obtain an explicit release decision and confirm the target repository, Go module paths, package ownership, version, and publication destinations. Do not infer those decisions from package metadata or old checklists.
2. Review the current compatibility scope, security model, open release gates, dependency state, and user-facing claims. Record any accepted limitations and who approved them.
3. Confirm the proposed release's module graph and package contents. Verify that the core module declares `github.com/nedpals/pbssr`, the adapters declare `github.com/nedpals/pbssr/nodejs` and `github.com/nedpals/pbssr/pocketbase`, imports use those paths, and release module files contain no local `replace` directives.
4. Update release notes and compatibility documentation to the exact version and evidence being approved. Do not promise backports, stability, or deprecation periods unless the release decision establishes them.

## Local verification

Run from the standalone `pbssr/` checkout using the toolchain versions listed in the [compatibility guide](../../guides/compatibility.md):

```sh
./scripts/check.sh
./scripts/verify-pack.sh
./scripts/verify-go-module-zip.sh HEAD
```

`check.sh` runs the repository's Go, npm, and built frontend fixture checks. `verify-pack.sh` verifies the npm tarball and a temporary external consumer, exercises the resulting Vite bundle through Goja, and checks the offline email examples. `verify-go-module-zip.sh` inspects a committed Git revision and confirms required embedded assets and license files survive Go module ZIP creation. Run the ZIP check against the exact commit intended for tagging, rather than an uncommitted worktree.

Review hosted CI and platform coverage as well. A local macOS pass does not stand in for Linux, Windows, browser, or scheduled fuzz jobs. The dated [release verification record](release-verification.md) distinguishes completed checks from open gates; carry its current release blockers forward into each review.

## Go module distribution

Before any Go tags are created, confirm the module paths, version, and corresponding nested-module tag names with the release owner. For example, a version selected by the owner might use `v0.x.y` for the core module and `nodejs/v0.x.y` and `pocketbase/v0.x.y` for the submodules. Update module declarations and imports together, remove local `replace` directives, and update cross-module versions. Then run the full checks above and verify the selected Git revision with `verify-go-module-zip.sh`. Publish only after the explicitly approved tags exist and the external module download/build check succeeds.

## npm distribution

Confirm the npm package owner, access, name, version, and release contents before publishing. `verify-pack.sh` exercises `npm pack` output without publishing it. Review the generated tarball, package metadata, README links, and declarations from a clean external consumer. Create a provenance or access configuration only if it is part of the approved release process. Run `npm publish` only after release approval and all required checks are complete.

## Release record

For each approved release, record the exact commit, Go/Node/pnpm versions, Go module tags, npm version, commands and results, hosted CI links, compatibility and security limitations, and any release-owner approvals. Keep this record separate from consumer guidance and do not turn unverified proposals into support guarantees.
