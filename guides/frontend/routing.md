# Add multi-page routing

This recipe adds shared route definitions, per-route server loaders, dynamic document titles, HTTP `404` responses, and client navigation to a React 19 + Vite app hosted by `pbssr.NewSite`. The runnable project is in [examples/routing](../../examples/routing/README.md).

**Prerequisites:** Complete [Get started with SSR](../getting-started.md) or have a Go 1.27+, Node 20+, pnpm 11.9.0 project with `@nedpals/pbssr/vite`.

| URL | Data source | Document title |
| --- | --- | --- |
| `/` | `GET /api/todos` | `Todos` |
| `/todos/{id}` | `GET /api/todos/{id}` | Todo title |
| Missing todo or unmatched path | API `404` or route match | `Not found` |

PBSSR does not ship a router. Route matching, loaders, status codes, and browser history stay in your application. Here, a single shared module handles both SSR and client navigation. (If you want a full-featured React router library, see the [TanStack Router guide](tanstack-router.md).)

## 1. Define routes and loaders once

Create `web/src/routes.ts` with path matching, loaders, the `RouteData` union, and a bootstrap parser so server rendering and browser navigation share the same contract:

```ts
// web/src/routes.ts
export interface Todo {
  id: number;
  title: string;
  completed: boolean;
}

export type RouteData =
  | { page: 'list'; path: string; title: string; todos: Todo[] }
  | { page: 'todo'; path: string; title: string; todo: Todo }
  | { page: 'notFound'; path: string; title: string; message: string };

type RouteMatch =
  | { page: 'list' }
  | { page: 'todo'; id: number }
  | { page: 'notFound' };

export function matchRoute(pathname: string): RouteMatch {
  if (pathname === '/') return { page: 'list' };
  const match = /^\/todos\/(\d+)$/.exec(pathname);
  if (match) return { page: 'todo', id: Number(match[1]) };
  return { page: 'notFound' };
}

function notFound(path: string, message: string): RouteData {
  return { page: 'notFound', path, title: 'Not found', message };
}

export async function loadRoute(pathname: string): Promise<RouteData> {
  const matched = matchRoute(pathname);
  if (matched.page === 'notFound') {
    return notFound(pathname, 'That page does not exist.');
  }

  if (matched.page === 'list') {
    const response = await fetch('/api/todos');
    if (!response.ok) {
      throw new Error(`GET /api/todos returned ${response.status}`);
    }
    const todos = (await response.json()) as Todo[];
    return { page: 'list', path: pathname, title: 'Todos', todos };
  }

  const response = await fetch(`/api/todos/${matched.id}`);
  if (response.status === 404) {
    return notFound(pathname, 'That todo does not exist.');
  }
  if (!response.ok) {
    throw new Error(`GET /api/todos/${matched.id} returned ${response.status}`);
  }
  const todo = (await response.json()) as Todo;
  return { page: 'todo', path: pathname, title: todo.title, todo };
}

export function parseRouteData(raw: string): RouteData | undefined {
  const parsed: unknown = JSON.parse(raw);
  if (typeof parsed !== 'object' || parsed === null) return undefined;
  const page = (parsed as { page?: unknown }).page;
  if (page === 'list' || page === 'todo' || page === 'notFound') {
    return parsed as RouteData;
  }
  return undefined;
}
```

The loaders call root-relative `/api/...` URLs. During SSR, PBSSR dispatches those calls in-process to your Go handler; in the browser, they are standard same-origin requests.

## 2. Render each route on the server

`web/src/entry-server.tsx` loads data for `request.url`, renders the React tree, serializes the bootstrap payload, and sets HTTP `404` for unmatched routes or missing records:

```tsx
// web/src/entry-server.tsx
import { defineReactServer } from '@nedpals/pbssr/react-server';
import { App } from './App';
import { loadRoute, type RouteData } from './routes';

export default defineReactServer<unknown, RouteData, RouteData>({
  load: (request) => {
    const { pathname } = new URL(request.url);
    return loadRoute(pathname);
  },
  render: (data) => <App initial={data} />,
  bootstrap: (data) => data,
  response: (data) => ({ status: data.page === 'notFound' ? 404 : 200 }),
});
```

`defineReactServer` only emits `__PB_SSR_DATA__` when `bootstrap` is provided. React 19 hoists `<title>{route.title}</title>` into the document head slot so each route serves its own `<title>` in the SSR HTML.

## 3. Hydrate and navigate on the client

`web/src/main.tsx` passes `parseRouteData` to `mountReact`. Hydration reuses the server bootstrap state without refetching on initial load:

```tsx
// web/src/main.tsx
import { mountReact } from '@nedpals/pbssr/react';
import { App } from './App';
import { parseRouteData, type RouteData } from './routes';

mountReact<RouteData>((data) => <App initial={data ?? null} />, {
  parse: parseRouteData,
});
```

`web/src/App.tsx` renders the route, updates `window.history` on unmodified left-clicks, and listens to `popstate` for browser back/forward navigation:

```tsx
// web/src/App.tsx
import {
  useCallback,
  useEffect,
  useRef,
  useState,
  type MouseEvent,
  type ReactNode,
} from 'react';
import { loadRoute, type RouteData } from './routes';

export function App({ initial }: { initial: RouteData | null }) {
  const [route, setRoute] = useState<RouteData | null>(initial);
  const request = useRef(0);

  const loadPath = useCallback(async (pathname: string) => {
    const id = ++request.current;
    const next = await loadRoute(pathname);
    if (id === request.current) setRoute(next);
  }, []);

  const navigate = useCallback(
    async (href: string) => {
      window.history.pushState(null, '', href);
      await loadPath(href);
    },
    [loadPath],
  );

  useEffect(() => {
    const onPopState = () => {
      void loadPath(window.location.pathname);
    };
    window.addEventListener('popstate', onPopState);
    if (!initial) {
      void loadPath(window.location.pathname);
    }
    return () => window.removeEventListener('popstate', onPopState);
  }, [initial, loadPath]);

  if (!route) {
    return (
      <main>
        <title>Loading</title>
        <p>Loading...</p>
      </main>
    );
  }

  return (
    <main
      style={{
        fontFamily: 'system-ui, sans-serif',
        maxWidth: 640,
        margin: '2rem auto',
        padding: '0 1rem',
      }}
    >
      <title>{route.title}</title>
      {route.page === 'list' ? (
        <>
          <h1>Todos</h1>
          <ul>
            {route.todos.map((todo) => (
              <li key={todo.id}>
                <Link href={`/todos/${todo.id}`} onNavigate={navigate}>
                  {todo.title}
                </Link>
              </li>
            ))}
          </ul>
        </>
      ) : route.page === 'todo' ? (
        <>
          <h1>{route.todo.title}</h1>
          <p>Status: {route.todo.completed ? 'Done' : 'Open'}</p>
          <Link href="/" onNavigate={navigate}>
            All todos
          </Link>
        </>
      ) : (
        <>
          <h1>Not found</h1>
          <p>{route.message}</p>
          <Link href="/" onNavigate={navigate}>
            All todos
          </Link>
        </>
      )}
    </main>
  );
}

function Link({
  href,
  onNavigate,
  children,
}: {
  href: string;
  onNavigate: (href: string) => Promise<void>;
  children: ReactNode;
}) {
  function handleClick(event: MouseEvent<HTMLAnchorElement>) {
    if (
      event.defaultPrevented ||
      event.button !== 0 ||
      event.metaKey ||
      event.ctrlKey ||
      event.shiftKey ||
      event.altKey
    ) {
      return;
    }
    event.preventDefault();
    void onNavigate(href);
  }

  return (
    <a href={href} onClick={handleClick}>
      {children}
    </a>
  );
}
```

## 4. Expose the Go API and allow SSR fetches

Grant only the two `GET` routes to `fetch()` with `fetch.AllowRoutes` and mount both `/api/` and `site` on one mux:

```go
// main.go (newApp)
func newApp(dev bool, origin string) (http.Handler, *pbssr.Site, error) {
	apiMux := http.NewServeMux()
	apiMux.HandleFunc("GET /api/todos", func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(todos)
	})
	apiMux.HandleFunc("GET /api/todos/{id}", func(w http.ResponseWriter, req *http.Request) {
		id, err := strconv.Atoi(req.PathValue("id"))
		if err == nil {
			for _, todo := range todos {
				if todo.ID == id {
					w.Header().Set("Content-Type", "application/json")
					_ = json.NewEncoder(w).Encode(todo)
					return
				}
			}
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": "Todo not found"})
	})

	allow, err := fetch.AllowRoutes("GET /api/todos", "GET /api/todos/{id}")
	if err != nil {
		return nil, nil, err
	}

	site, err := pbssr.NewSite(pbssr.SiteConfig{
		PublicDir:         "web/dist",
		Dev:               dev,
		AllowMissingBuild: dev,
		Origin:            origin,
		Handler:           apiMux,
		Renderer: pbssr.Config{
			Fetch: fetch.Config{AllowFetch: allow, MaxFetchCount: 4},
		},
		OnError: func(req *http.Request, err error) {
			log.Printf("SSR %s: %v", req.URL.Path, err)
		},
	})
	if err != nil {
		return nil, nil, err
	}

	rootMux := http.NewServeMux()
	rootMux.Handle("/api/", apiMux)
	rootMux.Handle("/", site)
	return rootMux, site, nil
}
```

## 5. Build and verify

From the repository root:

```sh
make -C examples/routing install
make -C examples/routing build
make -C examples/routing test
make -C examples/routing check
make -C examples/routing e2e
```

- `make test` exercises the built site with `httptest` (route HTML, titles, 404s, bootstrap state, and private artifact blocking).
- `make check` runs `pbssr-check` in Goja against `/`, `/todos/2`, and `/todos/999` (checking `200`, `200`, and `404`).
- `make e2e` runs Chromium checks with JavaScript disabled (SSR) and enabled (hydration, client navigation, back navigation, and zero console errors).

Start the compiled server with `./examples/routing/routing` and open <http://localhost:8080>. Todo items are held in memory and reset on restart.

## Adding another route

1. Add a match branch and loader to `web/src/routes.ts`.
2. Render the new `RouteData` variant in `web/src/App.tsx` and link to it with the navigation handler.
3. Add the Go API handler, grant its method and path in `fetch.AllowRoutes`, and add a matching response to `fixtures.json` for `pbssr-check`.
4. Return `status: 404` when a loader finds no matching resource.

## Next steps

- [Document rendering, streaming, and hydration](rendering-and-hydration.md) for template assembly, head handoff, streaming, and hydration rules.
- [Use TanStack Router and Query](tanstack-router.md) for a full-document framework router setup.
- [Configure `fetch()` and canonical origins](../hosting/fetch-and-origins.md) for subrequest policies.
- [Test Go applications and fixtures](../testing/go-tests.md) and [frontend/CLI testing](../testing/frontend-and-cli.md).
