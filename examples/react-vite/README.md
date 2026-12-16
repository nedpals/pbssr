# React + Vite + Go starter

Minimal runnable starter for `pbssr` with Vite, React 19, and a standalone Go `net/http` server.

## Install

```sh
make -C examples/react-vite install
```

The web app depends on the local PBSSR checkout. `make -C examples/react-vite install` installs and
builds the PBSSR package before installing the web app's dependencies. Use the
same order when setting up another app with a local `file:` dependency on PBSSR.

## Development

Run the Go `/api/posts` server and Vite dev server (with live dev SSR and `/api` proxying) together:

```sh
make -C examples/react-vite dev
```

Open <http://localhost:5173>.

## Build and smoke-check in Goja

Build the client assets and ES2020 Goja server bundle (`web/dist`), plus the Go binary:

```sh
make -C examples/react-vite build
```

Smoke-test the built SSR bundle directly in Goja against `fixtures.json` without starting a server:

```sh
make -C examples/react-vite check
```

## Run the Go integration test

```sh
make -C examples/react-vite test
```

## Run the browser regression checks

Build `web/dist` and run the Playwright checks against both the compiled Go server
and the Vite dev server:

```sh
make -C examples/react-vite e2e
```

`pnpm run e2e` covers the compiled Goja bundle; `pnpm run e2e:dev` covers Vite
dev assets, the fallback shell, and browser hydration.

Start the production Go server on `http://127.0.0.1:8080`:

```sh
./examples/react-vite/react-vite
```
