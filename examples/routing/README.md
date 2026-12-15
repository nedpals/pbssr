# Multi-page routing example

Two-page Vite + React 19 app with shared route definitions, per-route server
loaders, document titles, a 404 status, and client navigation. The Go server
exposes `/api/todos` and `/api/todos/{id}` and hosts the built app with
`pbssr.NewSite`. See [docs/routing.md](../../docs/routing.md) for the recipe.

## Routes

| URL | Behavior |
| --- | --- |
| `/` | Render the todo list from `GET /api/todos` |
| `/todos/{id}` | Render one todo from `GET /api/todos/{id}` and use its title |
| `/todos/999` | Return HTTP 404 with the not-found page |
| `/missing` | Return HTTP 404 with the not-found page |

## Install and build

```sh
make install
make build
```

`make build` typechecks the frontend, builds `web/dist`, and builds `./routing`.

## Check SSR in Goja

```sh
make check
```

This runs `pbssr-check` against `fixtures.json` for `/`, `/todos/2`, and
`/todos/999`, including the 404 status.

## Run the Go integration test

```sh
make test
```

## Run the browser checks

```sh
make e2e
```

The Playwright checks cover SSR content, titles, and 404 responses with
JavaScript disabled, then hydration, client navigation, back navigation, and
console errors with JavaScript enabled.

Start the production server on `http://127.0.0.1:8080`:

```sh
./routing
```
