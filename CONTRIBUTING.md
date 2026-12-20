# Contributing

Bug fixes, runtime compatibility work, examples, and documentation updates are welcome. Please open an issue or pull request in the pbssr repository and describe the affected behavior.

## Local setup

The standalone checkout has Go modules for the core library, Node compatibility adapter, PocketBase adapter, Redis cache adapter, and examples. The `@nedpals/pbssr` npm package and its tests live in [`js/`](js/README.md); the root pnpm workspace runs repository checks.

Requirements: Go 1.27 or later, Node.js 24 or later, and pnpm 11.9.0. Redis integration tests use `redis-server` from `PATH`. Redis is optional for ordinary local checks, where the tests skip if `redis-server` is missing, and required for release-candidate checks.

Run the repository check script from the checkout root:

```sh
./scripts/check.sh
```

It runs Go vet and race-enabled tests across Go modules, builds and exercises the framework fixtures, checks the npm package, and runs CGO-free builds for the core, Node, PocketBase, and Redis modules. The `cache/redis` tests run uncached (`go test -race -count=1 ./...`); with `PBSSR_REQUIRE_REDIS=1`, a missing `redis-server` fails the tests instead of skipping them.

For a release-candidate check, install `redis-server` with your package manager (for example, `brew install redis` or `apt-get install redis-server`), confirm `command -v redis-server` resolves on `PATH`, and run:

```sh
PBSSR_REQUIRE_REDIS=1 ./scripts/check.sh
```

CI runs the same CGO-free build matrix for the core and optional modules and requires real Redis. For a focused change, run the relevant Go module tests or npm checks described in [maintainer testing](reports/maintenance/testing.md).

## Changes

- Keep optional integrations in their own Go modules or npm subpaths.
- Test JavaScript bundle changes in Goja as well as in frontend tooling when applicable.
- Update GoDoc for exported API contract changes and the relevant guide for user workflows.
- Keep changes focused and describe behavior and validation in the pull request.

Release procedure and standalone package maintenance are documented in [reports/maintenance/releasing.md](reports/maintenance/releasing.md).

## License

By contributing, you agree that your contributions will be licensed under the [MIT License](LICENSE).
