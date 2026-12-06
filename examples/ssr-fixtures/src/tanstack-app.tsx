import React from 'react';
import {
  createRootRouteWithContext,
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
import {
  QueryClient,
  QueryClientProvider,
  dehydrate,
  hydrate,
  queryOptions,
  useSuspenseQuery,
  type DehydratedState,
} from '@tanstack/react-query';

const rootRoute = createRootRouteWithContext<{ queryClient: QueryClient }>()({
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

const helloQueryOptions = queryOptions({
  queryKey: ['hello'],
  queryFn: async () => {
    const res = await fetch('/api/hello');
    if (!res.ok) {
      throw new Error(`API error: ${res.status}`);
    }
    return (await res.json()) as { message: string };
  },
});

const indexRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/',
  loader: ({ context }) => context.queryClient.ensureQueryData(helloQueryOptions),
  head: () => ({
    meta: [{ title: 'Home - TanStack Goja' }],
  }),
  component: function Home() {
    const { data } = useSuspenseQuery(helloQueryOptions);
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

export function createAppRouter() {
  const queryClient = new QueryClient({
    defaultOptions: {
      queries: {
        staleTime: 60_000,
      },
    },
  });

  return createRouter({
    routeTree,
    context: { queryClient },
    defaultPreload: 'intent',
    dehydrate: () => ({
      queryClientState: dehydrate(queryClient),
    }),
    hydrate: (dehydrated: { queryClientState: DehydratedState }) => {
      hydrate(queryClient, dehydrated.queryClientState);
    },
    Wrap: ({ children }) => (
      <QueryClientProvider client={queryClient}>{children}</QueryClientProvider>
    ),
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
