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
