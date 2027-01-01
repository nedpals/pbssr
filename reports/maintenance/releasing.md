# Release maintenance

The `@nedpals/pbssr` npm package and four Go modules follow the release process below. Future publication requires maintainer approval after candidate verification and external installation checks.

[SECURITY.md](../../SECURITY.md) owns vulnerability reporting and supported-version security-fix policy. The [security model](../verification/security-model.md) owns security guarantees. The [compatibility guide](../../guides/compatibility.md) distinguishes declared peer ranges, tested combinations and upstream support.

## Version and maintenance policy

- Use coordinated versions across the four Go modules (core, `nodejs`, `pocketbase`, `cache/redis`) and the `@nedpals/pbssr` npm package. Module paths are `github.com/nedpals/pbssr`, `github.com/nedpals/pbssr/nodejs`, `github.com/nedpals/pbssr/pocketbase` and `github.com/nedpals/pbssr/cache/redis`. A release may use tags `v0.x.y`, `nodejs/v0.x.y`, `pocketbase/v0.x.y`, `cache/redis/v0.x.y` and npm `0.x.y`.
- Reserve pre-1.0 minor releases for breaking interface changes and include migration notes. Keep patch releases compatible where possible.
- Follow the supported-version and security-fix policy in [SECURITY.md](../../SECURITY.md).
- Track host artifact schema and generation layout changes separately through the documented [artifact ABI contract](../architecture/architecture.md#artifact-abi-compatibility), not through package semver alone. Builders emit manifest `version: 2`; readers reject unknown versions and mismatched target kinds.
- Make no 1.0 stability or permanent backwards-compatibility promise. Do not promise deprecation windows.

## Candidate verification and publication

The following candidate gates and issue numbers refer to the original private development repository; see the provenance note in the [release verification record](release-verification.md). Candidate verification ends with verification on the exact commit. The candidate gate includes the Redis fix in #288 (#284) and real Redis test runs on the candidate, review of #148/#247/#141 documentation, and the selected performance work #275, #276, #278 and #279 (reports in [maintainer reports](../README.md)). #278 records the matched Goja/Node baseline and before/after comparison on the unchanged implementation before optimization. #275 and #276 are evidence-driven research that merge only reproducible gains and have no fixed numeric targets. A well-evidenced negative prototype result satisfies #275. #277 and #144 remain deferred.

Candidate evidence must include the full consumer suite, live container/staging/reverse-proxy checks, and equivalent CI or local platform coverage. Do not wait on hosted GitHub Actions while the quota is exhausted; record missing hosted evidence and executed local results in #140. The available OrbStack environment may supply container and Redis checks. Candidate acceptance does not establish public-release readiness.

Before public publication (#142), verify all four Go modules and the npm tarball from clean external consumers without local replaces or workspaces. Confirm GitHub private vulnerability reporting remains enabled in the standalone `pbssr` repository and that [SECURITY.md](../../SECURITY.md) still matches it. Run published distribution smoke checks against the published artifacts. Publication requires explicit maintainer approval after those checks.

## Before preparing a release

1. Obtain an explicit release decision and confirm the target repository, Go module paths, package ownership, version, and publication destinations. Do not infer those decisions from package metadata or old checklists.
2. Review the current compatibility scope (including accepted WPT expected failures and the optional Node subset), the [security model contract](../verification/security-model.md), open release gates, dependency state, and user-facing claims. Record any accepted limitations and who approved them. Final claims audit and residual-risk disposition remain #140/#141 work.
3. Confirm the proposed release's module graph and package contents. This repository has four Go modules: core, `nodejs`, `pocketbase` and `cache/redis`. Module declarations, imports and package metadata must use the canonical `github.com/nedpals/pbssr` paths; release module files must contain no local `replace` directives. Keep optional dependencies isolated: core `pbssr` has no PocketBase, Redis or third-party mailer SDK dependency.
4. Confirm GitHub private vulnerability reporting is enabled in the standalone `pbssr` repository and keep [SECURITY.md](../../SECURITY.md) aligned with it. Preserve the triage policy without a response-time SLA. A verified candidate does not replace publication checks.
5. Update release notes, changelog, migration notes and compatibility documentation to the exact version and evidence being approved. Pre-1.0 breaking interface changes belong in minor releases with migration notes; record any artifact ABI changes separately.

## Local verification

Run from the repository root using the toolchain versions listed in the [compatibility guide](../../guides/compatibility.md):

```sh
./scripts/check.sh
./scripts/verify-pack.sh
./scripts/verify-go-module-zip.sh HEAD
```

`check.sh` runs the repository's Go, npm, and built frontend fixture checks. `verify-pack.sh` verifies the npm tarball and a temporary external consumer, exercises the resulting Vite bundle through Goja, and checks the offline email examples. `verify-go-module-zip.sh` inspects a committed Git revision and confirms required embedded assets and license files survive Go module ZIP creation. Run the ZIP check against the exact commit intended for tagging, rather than an uncommitted worktree.

`verify-standalone.sh` stages the four modules in a temporary proxy and tests them from clean consumers. It uses the caller's `GOPROXY` for other dependencies when set, or the default public proxy and direct fallback otherwise; its consumer module cache remains isolated.

Real Redis integration tests use `PBSSR_REQUIRE_REDIS=1` and belong in candidate and release evidence after #288. A skipped Redis test is not evidence. Review hosted CI and platform coverage as well. A local macOS pass does not stand in for Linux, Windows, browser, scheduled fuzz, consumer or live deployment checks. Equivalent CI or local platform evidence, including checks on the available OrbStack environment, is acceptable when executed results and missing hosted evidence are recorded. The dated [release verification record](release-verification.md) distinguishes completed checks from open gates; carry its current release gates into each review.

## Go module distribution

Before any Go tags are created, confirm the module paths, version, and corresponding nested-module tag names with the release owner. A selected release might use `v0.x.y` for the core module and `nodejs/v0.x.y`, `pocketbase/v0.x.y` and `cache/redis/v0.x.y` for the submodules. Update module declarations and imports together, remove local `replace` directives, and update cross-module versions. Then run the full checks above, verify the selected Git revision with `verify-go-module-zip.sh`, and inspect the module ZIP contents and license attribution for all four modules. Publish only after the explicitly approved tags exist and the external module download and build checks succeed.

## npm distribution

The npm package is in `js/`; the root package is a private workspace for repository tooling. Confirm the npm package owner, access, name, version, and release contents before publishing. `verify-pack.sh` exercises `npm pack` output without publishing it. Review the generated tarball, package metadata, README links, and declarations from a clean external consumer. Create a provenance or access configuration only if it is part of the approved release process. Run `npm publish ./js` only after release approval and all required checks are complete.

For an approved unstable preview, use a distinct SemVer prerelease version such as `0.1.0-beta.1` and publish from the repository root with `npm publish ./js --tag next`. npm otherwise assigns `latest`, including to prereleases; `npm install @nedpals/pbssr` follows that tag. Consumers must explicitly opt into `@nedpals/pbssr@next` or a specific preview version. Reserve `latest` for an approved general release; promote a verified version deliberately with `npm dist-tag add @nedpals/pbssr@<version> latest`. Record the tag and exact published version in the release record. Do not reuse a published version.

Dependabot proposes weekly updates for the root npm workspace and GitHub Actions. Review the lockfile and compatibility impact and require CI before merging; check its runs for pnpm compatibility and handle failures manually. Independently locked example projects need separate maintenance.

## Release record

For each approved release, record the exact commit, Go/Node/pnpm versions, Go module tags, npm version, commands and results, hosted CI links, compatibility and security limitations, and any release-owner approvals. Keep this record separate from consumer guidance and do not turn unverified proposals into support guarantees.

### npm 0.1.0 (2026-12-20)

- Published `@nedpals/pbssr@0.1.0` with the `latest` tag from commit `7462a03048369fdaef1096c4ddb59e59319749d5`, after the release owner approved publication. No Go module tags were created.
- On macOS arm64 with Go 1.27.0, Node 24.18.0 and pnpm 11.9.0, the scoped-package candidate passed `LC_ALL=en_US.UTF-8 LANG=en_US.UTF-8 ./scripts/check.sh` and `./scripts/verify-pack.sh`. The TanStack Router frontend also built against the scoped package. The published package was installed into a clean temporary project, where its server and client imports loaded successfully.
- GitHub-hosted PBSSR checks did not run because of the account's Actions spending limit; the local results do not replace missing hosted platform coverage. Go module publication and external Go module downloads remain separate release work.

### Go modules 0.1.0 (2026-12-20)

- Published `v0.1.0`, `nodejs/v0.1.0`, `pocketbase/v0.1.0`, and `cache/redis/v0.1.0` at commit `7ed66d9d96c4e2fd86269316d314b402a5de02be`, after the release owner approved the coordinated tags. The npm package remains at 0.1.0.
- On macOS arm64 with Go 1.27.0, Node 24.18.0, pnpm 11.9.0, and Redis 8.10.1, commit `c2797b1e1f156d1f1b3361ad942b29ba35681e9f` passed `PBSSR_REQUIRE_REDIS=1 LC_ALL=en_US.UTF-8 LANG=en_US.UTF-8 ./scripts/check.sh`. The only subsequent candidate change indexed the dependency-alert report. All four module ZIP checks and `verify-standalone.sh` ran on the tagged commit; the latter tested staged archives from isolated consumers with real Goja and Redis, using the local third-party download cache as a proxy fallback.
- The core module cross-compiled for Linux arm64 and Windows amd64 with CGO disabled; those builds were not executed. Hosted GitHub Actions checks did not execute because of the account's spending limit, so this is not native-platform test coverage. The three low-severity imaging alerts remain open; their scope and current TIFF decoder behavior are recorded in [dependency alert review](dependency-alerts.md).
- After publication, all four `v0.1.0` modules downloaded through `proxy.golang.org` with the Go checksum database enabled. A clean external Go module imported all four and passed `go test ./...`, with the local third-party download cache available as a proxy fallback and no workspace or replacement directives. The core module's proxy metadata initially retained a pre-publication 404; the standard proxy and checksum lookup succeeded after that cache expired.

### Go modules 0.1.1 (2027-01-01)

- Published `v0.1.1`, `nodejs/v0.1.1`, `pocketbase/v0.1.1`, and `cache/redis/v0.1.1` at commit `418c466b930e0dae0a858a83fe710937c1e630a2` after the release owner requested the next release and the candidate verification below completed. This is a compatible patch release: it adds the `pbssr/prerender` static-site export package and docs-site example, fixes `pbssr-check` email validation and help, and updates documentation. No breaking Go interface changes were made. The coordinated npm package version is `0.1.1`; see the npm 0.1.1 record below.
- On macOS arm64 with Go 1.27.0 (clean module consumers auto-selected Go 1.27.5), Node 24.18.0, pnpm 11.9.0, and Redis 8.10.1, commit `418c466` passed `CI=true PBSSR_REQUIRE_REDIS=1 LC_ALL=en_US.UTF-8 LANG=en_US.UTF-8 ./scripts/check.sh` (including the new `prerender` package, 12 JavaScript test files / 177 tests, and real Redis), `CI=true ./scripts/verify-pack.sh` (0.1.1 tarball external consumer, Goja render, and offline email examples), `CI=true make -C examples/docs-site verify` (live SSR and static export parity), `./scripts/verify-go-module-zip.sh HEAD` (all four module ZIPs), and `./scripts/verify-standalone.sh HEAD` (staged archives from clean external Go consumers with real Goja and Redis). `CI=true` was needed because pnpm otherwise aborted recreating an example `node_modules` directory without a TTY.
- Hosted GitHub Actions run `53110243007` on commit `418c466` failed in `Core Go (macos-latest)` (`render capacity exhausted` in `TestBundleGenerationSwapKeepsEntryAndSourceMapPaired`), `Core Go (windows-latest)` (Windows-specific file-locking, source-map, and Fetch abort-contract failures), `vite (5)` and `vite (7)` (timeout waiting for native dev rebuild), and `pack` (the job environment has no `redis-server` on `PATH`); the other 20 jobs passed. The parent commit `86747df` run `53108625690` had the same failure classes except `vite (7)` passed there. These failures are in pre-existing platform/environment test coverage rather than the version bump; local candidate checks above passed.
- After publication, `proxy.golang.org` served `v0.1.1` `.info` metadata for all four modules pointing at commit `418c466` and served their module ZIPs. A clean external consumer with an isolated module cache and the public Go checksum database enabled downloaded all four modules, imported `pbssr`, `prerender`, `nodejs`, `pocketbase`, and `cache/redis`, and passed `CGO_ENABLED=0 go test ./...` with no workspace or replacement directives.

### npm 0.1.1 (2027-01-01)

- Published `@nedpals/pbssr@0.1.1` with the `latest` tag from commit `659f4d42094917286582eaa17bb28aa3b6e4c3b7` after the release owner authenticated the npm web 2FA flow. The published tarball has SHA-1 `8d3b416d7b49ee9375b5faa1faaaa20de4304c1f` and integrity `sha512-PKJ4klOhz15ZpwW7DfLi8Pmr9BQvbc2gYAnmxJp2i1mqWoJGhZV8/IeGT7bCJjyDz74Bv4o8XnBNpkC1lC5LxQ==`; the registry recorded `0.1.1` at `2027-01-01T08:09:44.885Z`.
- The candidate package at commit `418c466` passed `CI=true ./scripts/verify-pack.sh`. After publication, `npm view @nedpals/pbssr version dist-tags` resolved version `0.1.1` with `latest` pointing at `0.1.1`, and a clean temporary project installed `@nedpals/pbssr@0.1.1` from the public registry and loaded both its server and client imports successfully.
