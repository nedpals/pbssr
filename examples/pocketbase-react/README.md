# PocketBase + React starter

Minimal runnable single-binary starter for `pbssr` inside PocketBase. It seeds a public `posts` collection, renders a list and record detail pages in Goja via `pocketbase.RegisterSite`, emits per-record titles and Open Graph tags, and invalidates cached SSR pages when records change.

## Install

```sh
make -C examples/pocketbase-react install
```

The web app depends on the local PBSSR checkout. The Makefile installs and builds PBSSR before installing the web app's dependencies.

## Development

Run PocketBase on port 8090 and Vite dev server on port 5173 with `/api` proxying to PocketBase:

```sh
make -C examples/pocketbase-react dev
```

Open <http://localhost:5173>. On boot the starter creates the `posts` collection with fields `slug`, `title`, `summary`, `body`, and `published`, adds three sample posts, and sets the public list and view rule to `published = true`.

To run Vite in native Goja watch mode instead, use:

```sh
make -C examples/pocketbase-react dev-native
```

Vite watches the frontend sources and publishes a Goja bundle to `web/dist` while PocketBase serves SSR on <http://127.0.0.1:8090>.

## Build, check, and run a single binary

Typecheck and build the frontend, smoke-check the bundle in Goja against `fixtures.json`, and compile a CGO-free binary with `web/dist` embedded:

```sh
make -C examples/pocketbase-react build
```

Run only the Goja smoke checks:

```sh
make -C examples/pocketbase-react check
```

Copy the binary anywhere and start it with PocketBase's standard `serve` command:

```sh
make -C examples/pocketbase-react build
cp examples/pocketbase-react/pocketbase-react /tmp/pocketbase-react
cd /tmp
./pocketbase-react serve --http=127.0.0.1:8090 --dir ./pb_data
```

Open <http://127.0.0.1:8090>. The binary embeds the built frontend and runs without Node or a `web/dist` directory on disk. Create an admin account with `./pocketbase-react superuser create you@example.com yourpassword --dir ./pb_data` to edit posts in the dashboard.

Public `/api/collections/posts/records` requests are served through PocketBase's own router and collection rules during SSR. No superuser client is used. The production site caches `/` and `/posts/{slug}` and purges that cache after successful `posts` record changes.

## Run the Go integration test

```sh
make -C examples/pocketbase-react test
```
