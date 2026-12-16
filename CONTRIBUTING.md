# Contributing

Bug fixes, runtime compatibility work, examples, and documentation updates are welcome. Please open an issue or pull request in the pbssr repository and describe the affected behavior.

## Local setup

The standalone checkout has Go modules for the core library, PocketBase adapter, Node compatibility adapter, and examples. The repository also contains the `pbssr` npm package.

Requirements: Go 1.27 or later, Node.js 24 or later, and pnpm 11.9.0.

Run the repository check script from the checkout root:

```sh
./scripts/check.sh
```

It runs Go vet and race-enabled tests across Go modules, builds and tests the npm package, and builds and exercises the framework fixtures. For a focused change, run the relevant Go module tests or npm checks described in [maintainer testing](reports/maintenance/testing.md).

## Changes

- Keep optional integrations in their own Go modules or npm subpaths.
- Test JavaScript bundle changes in Goja as well as in frontend tooling when applicable.
- Update GoDoc for exported API contract changes and the relevant guide for user workflows.
- Keep changes focused and describe behavior and validation in the pull request.

Release procedure and standalone package maintenance are documented in [reports/maintenance/releasing.md](reports/maintenance/releasing.md).

## License

By contributing, you agree that your contributions will be licensed under the [MIT License](LICENSE).
