import React from 'react';
import {
  createRootRoute,
  createRoute,
  createRouter,
  HeadContent,
  Outlet,
  Scripts,
  redirect,
  notFound,
} from '@tanstack/react-router';
import {
  createRequestHandler,
  defaultRenderHandler,
} from '@tanstack/react-router/ssr/server';

const rootRoute = createRootRoute({
  head: () => ({
    meta: [{ title: 'TanStack Goja Test' }],
  }),
  component: () => (
    <html>
      <head>
        <HeadContent />
      </head>
      <body>
        <div id="app">
          <Outlet />
        </div>
        <Scripts />
      </body>
    </html>
  ),
  notFoundComponent: () => <div>404 Not Found</div>,
});

const indexRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/',
  loader: async () => {
    const res = await fetch('/api/hello');
    if (!res.ok) {
      throw new Error(`API error: ${res.status}`);
    }
    return (await res.json()) as { message: string };
  },
  head: () => ({
    meta: [{ title: 'Home - TanStack Goja' }],
  }),
  component: function Home() {
    const data = indexRoute.useLoaderData();
    return <h1>Home: {data.message}</h1>;
  },
});

const searchRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/search',
  validateSearch: (search: Record<string, unknown>) => ({
    q: typeof search.q === 'string' && search.q !== 'bad' ? search.q : undefined,
  }),
  component: function Search() {
    const { q } = searchRoute.useSearch();
    return <p>Query: {q ?? 'none'}</p>;
  },
});

const redirectRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/old',
  beforeLoad: () => {
    throw redirect({ to: '/' });
  },
});

const missingRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/missing',
  loader: () => {
    throw notFound();
  },
});

const routeTree = rootRoute.addChildren([indexRoute, searchRoute, redirectRoute, missingRoute]);

function createAppRouter() {
  return createRouter({
    routeTree,
    defaultPreload: 'intent',
  });
}

export default {
  async fetch(request: Request): Promise<Response> {
    const handler = createRequestHandler({
      request,
      createRouter: createAppRouter,
    });
    return handler(defaultRenderHandler);
  },
};
