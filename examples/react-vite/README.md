# React + Vite + Go starter

Minimal runnable single-binary starter for `pbssr` with Vite, React 19, and a standalone Go `net/http` server. Production builds embed `web/dist`, so the compiled binary runs from any directory without Node or a `web/dist` folder on disk.

## Install

```sh
make -C examples/react-vite install
```

The web app depends on the local PBSSR checkout. `make -C examples/react-vite install` installs and builds the PBSSR package before installing the web app's dependencies. Use the same order when setting up another app with a local `file:` dependency on PBSSR.

## Development

Run the Go `/api/posts` server and Vite dev server in fast Node SSR mode with `/api` proxying:

```sh
make -C examples/react-vite dev
```

Open <http://localhost:5173>.

To run the Go server in `-dev` mode while Vite watches sources and publishes real Goja bundles (`dev: { mode: 'native' }`), set `PBSSR_DEV_MODE=native` through the Makefile target:

```sh
make -C examples/react-vite dev-native
```

The Go server owns SSR on <http://127.0.0.1:8080> and reloads the published Goja generation from disk on each request.

## Build, check, and run a single binary

Build the client assets and ES2020 Goja server bundle (`web/dist`), smoke-check them in Goja against `fixtures.json`, and compile a CGO-free binary with `web/dist` embedded:

```sh
make -C examples/react-vite build
```

Run only the Goja bundle smoke test:

```sh
make -C examples/react-vite check
```

The compiled binary is self-contained. Copy it anywhere and run it without the checkout, Node, or a `web/dist` directory:

```sh
make -C examples/react-vite build
cp examples/react-vite/react-vite /tmp/react-vite
cd /tmp
./react-vite
```

Open <http://127.0.0.1:8080>. Use `-addr` to change the listen address and `-origin` to set the public origin used by the JavaScript `Request`.

If you build the Go binary before `web/dist` exists, production mode exits with an error telling you to run `cd web && pnpm run build` (or `make build`). Pass `-dev` to develop against on-disk files instead.

## Run the Go integration test

```sh
make -C examples/react-vite test
```

## Run the browser regression checks

Build `web/dist` and run the Playwright checks against the compiled Go server and the Vite dev server:

```sh
make -C examples/react-vite e2e
```

`pnpm run e2e` covers the compiled Goja bundle from an empty working directory; `pnpm run e2e:dev` covers Vite dev assets, the fallback shell, and browser hydration.
