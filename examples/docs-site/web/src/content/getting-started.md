# Getting started

Run every command from the repository root. The web app depends on the local `@nedpals/pbssr` package, so build the workspace package before installing `examples/docs-site/web`.

## Install dependencies

```sh title="Terminal"
make -C examples/docs-site install
```

## Build the bundle and exporter

The `build` target typechecks the frontend, runs Vite with `PBSSR_BASE_PATH=/pbssr/`, and compiles the `docs-site` Go binary used by `serve` and `export`:

```sh title="Terminal"
make -C examples/docs-site build
```

## Serve live with PBSSR

Run the same build over `net/http` on loopback (`127.0.0.1:8080` by default) with no export directory required:

```sh title="Terminal"
make -C examples/docs-site serve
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

## Verify live and static modes

Run the full CI check (`install`, `build`, `test`, `export`, live HTTP server checks in an empty working directory, static HTTP checks, and markup/asset parity):

```sh title="Terminal"
make -C examples/docs-site verify
```

> Tip: Override `BASE_URL` on the command line when deploying under a different subpath.
