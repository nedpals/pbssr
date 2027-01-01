# Getting started

Run every command from the repository root. The web app depends on the local `@nedpals/pbssr` package, so build the workspace package before installing `examples/docs-site/web`.

## Install dependencies

```sh title="Terminal"
make -C examples/docs-site install
```

## Build the bundle and exporter

The `build` target typechecks the frontend, runs Vite with `PBSSR_BASE_PATH=/pbssr/`, and compiles the Go export command:

```sh title="Terminal"
make -C examples/docs-site build
```

## Export static files

Generate the exported directory tree in `examples/docs-site/out/`:

```sh title="Terminal"
make -C examples/docs-site export
```

The output contains one `index.html` per route directory plus client assets under `assets/`:

| Route | Output file |
| --- | --- |
| `/` | `out/index.html` |
| `/getting-started/` | `out/getting-started/index.html` |
| `/guides/static-export/` | `out/guides/static-export/index.html` |
| `/guides/authoring/` | `out/guides/authoring/index.html` |

## Verify the export

Run the full CI check — build, export, Go tests, and a local HTTP server mounted solely at `/pbssr/`:

```sh title="Terminal"
make -C examples/docs-site verify
```

> Tip: Override `BASE_URL` on the command line when deploying under a different subpath.
