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
