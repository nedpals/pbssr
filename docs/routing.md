# Add routing and per-route data to a multi-page site

Use this recipe to add server-loaded routes, document titles, a 404 status, and client navigation to a React 19 + Vite app hosted by `pbssr.NewSite`. The runnable project is [examples/routing](../examples/routing/README.md).

| URL | Data source | Document title |
| --- | --- | --- |
| `/` | `GET /api/todos` | `Todos` |
| `/todos/{id}` | `GET /api/todos/{id}` | todo title |
| missing todo or unmatched path | API 404 or route match | `Not found` |

PBSSR does not provide a router. Route matching, loaders, status codes, and browser history stay in your application. This recipe uses a small route table in one module shared by the server and client entries.

## 1. Define routes and loaders once

Create `web/src/routes.ts` with path matching, loaders, the route data shape, and the bootstrap parser. Both entries import this file, so server rendering and client navigation use the same paths, API requests, and result types.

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

The loaders call root-relative `/api/...` URLs. During SSR, `pbssr` sends those requests to the Go handler in the same process. In the browser, they are normal same-origin HTTP requests.

## 2. Render each route on the server

`web/src/entry-server.tsx` runs `loadRoute` for the request pathname, renders React, and returns the route data as bootstrap state. The response status comes from the matched page.

```tsx
// web/src/entry-server.tsx
import { defineReactServer } from 'pbssr/react-server';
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

`defineReactServer` delegates to `createRequestHandler` and `renderReactPage` / `renderReactPageStream`. It only serializes bootstrap JSON when `bootstrap` is supplied. The React tree includes `<title>{route.title}</title>`; React 19's hoisted head tags are moved into the template's head slot, so each route sends its own title in the HTML.


## 3. Hydrate and navigate on the client

`web/src/main.tsx` passes the shared parser to `mountReact` (the fragment-app counterpart to `defineReactServer`). The initial render uses the server bootstrap data, so hydration does not fetch the route data again. Full-document apps use `mountReactDocument` with an explicit `shouldHydrate()` instead; if the app keeps auth or offline state in a store, create one store per server request and provide it through React context rather than sharing a module singleton.

```tsx
// web/src/main.tsx
import { mountReact } from 'pbssr/react';
import { App } from './App';
import { parseRouteData, type RouteData } from './routes';

mountReact<RouteData>((data) => <App initial={data ?? null} />, {
  parse: parseRouteData,
});
```

`web/src/App.tsx` renders the current route data, updates the browser history on link clicks, and loads the next route through the shared `loadRoute` function. `popstate` handles browser back and forward navigation.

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

Unmodified left clicks stay in the page. Modified clicks and middle clicks keep the browser's normal anchor behavior.

## 4. Expose the data and allow SSR fetches

The Go server owns the todo API and passes only its two `GET` routes to JavaScript `fetch()` through `fetch.AllowRoutes`. `NewSite` hosts the API and the built app in one handler.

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
		Warmup:            1,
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

From `pbssr/examples/routing`:

```sh
make install
make build
make test
make check
make e2e
```

`make test` sends requests to the built site with `httptest` and checks route content, titles, 404 responses, bootstrap data, and private server artifact blocking. `make check` runs `pbssr-check` in Goja for `/`, `/todos/2`, and `/todos/999`, expecting 200, 200, and 404. `make e2e` runs Chromium checks for SSR content with JavaScript disabled, hydration, client navigation, back navigation, and browser console errors.

After `make build`, start the production server with `./routing` and open <http://localhost:8080>. Todo data is held in memory and resets when the process restarts.

## Add another route

1. Add a match branch and loader in `web/src/routes.ts`.
2. Render the new `RouteData` page in `web/src/App.tsx` and link to it with the same navigation handler.
3. Add the Go API handler and grant its method and path in `fetch.AllowRoutes`. Add a response to `fixtures.json` when you want `pbssr-check` coverage.
4. Return `status: 404` when your loader reports a missing resource.

## Related pages

- [JavaScript and Vite integration](../DOCS.md#javascript-and-vite-integration): reference for `pbssr/server`, `pbssr/react-server`, `pbssr/client`, and `pbssr/react`.
- [Set response headers](../DOCS.md#set-response-headers): response status and header ownership in `pbssr.Site`.
- [Fetch routing and security](../DOCS.md#fetch-routing-outbound-transport-and-security): in-process `fetch()` dispatch and route policies.
- [Document assembly](../WEB.md#server-document) and [React hydration](../WEB.md#react-hydration): how template assembly, head handoff, and bootstrap parsing work.
- [TanStack Router integration](../TANSTACK.md): a full-document router recipe for a framework-owned route tree.
- [Compatibility report](../COMPATIBILITY.md#versioned-compatibility-report): PBSSR's non-goal for custom routing.
- [Testing guide](testing.md): Go tests, `pbssr-check`, and browser tests.
