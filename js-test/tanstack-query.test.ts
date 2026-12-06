// @vitest-environment jsdom
import { createElement } from 'react';
import { QueryClient } from '@tanstack/react-query';
import {
  createRootRoute,
  createRoute,
  createRouter,
  createMemoryHistory,
  Outlet,
  Scripts,
} from '@tanstack/react-router';
import { createRequestHandler, defaultRenderHandler } from '@tanstack/react-router/ssr/server';
import { hydrate } from '@tanstack/react-router/ssr/client';
import { afterEach, expect, it, vi } from 'vitest';
import { setupTanStackQuerySsr } from '../js/tanstack-query.js';

const policy = {
  shouldDehydrateQuery: (query: { queryKey: readonly unknown[] }) => query.queryKey[0] === 'public',
};
function makeRouter(isServer: boolean, now: number, onHydrate = vi.fn()) {
  const client = new QueryClient({
    defaultOptions: { queries: { staleTime: 60_000, gcTime: Infinity } },
  });
  const root = createRootRoute({
    component: () =>
      createElement(
        'html',
        null,
        createElement('head'),
        createElement('body', null, createElement(Outlet), createElement(Scripts)),
      ),
  });
  const router = createRouter({
    routeTree: root.addChildren([
      createRoute({
        getParentRoute: () => root,
        path: '/',
        component: () => createElement('p', null, 'public page'),
      }),
    ]),
    history: createMemoryHistory({ initialEntries: ['/'] }),
    isServer,
    dehydrate: () => ({ custom: 'preserved' }),
    hydrate: onHydrate,
  });
  setupTanStackQuerySsr({ router, queryClient: client, now, dehydrateOptions: policy });
  return { router, client };
}
afterEach(() => {
  vi.restoreAllMocks();
  delete window.$_TSR;
  document.head.innerHTML = '';
  document.body.innerHTML = '';
});

it.each([-600_000, 0, 600_000])(
  'preserves cache age and custom hooks with a client clock offset of %s',
  async (offset) => {
    const now = 1_800_000_000_000;
    const clock = vi.spyOn(Date, 'now').mockReturnValue(now);
    const server = makeRouter(true, now);
    server.client.setQueryData(['public'], 'reader data', { updatedAt: now - 500 });
    server.client.setQueryData(['private'], 'PRIVATE_SENTINEL');
    const response = await createRequestHandler({
      request: new Request('http://localhost/'),
      createRouter: () => server.router,
    })(defaultRenderHandler);
    const html = await response.text();
    expect(html).not.toContain('PRIVATE_SENTINEL');
    expect(server.client.getQueryCache().getAll()).toHaveLength(0);
    document.documentElement.innerHTML = new DOMParser().parseFromString(
      html,
      'text/html',
    ).documentElement.innerHTML;
    for (const script of document.querySelectorAll('script:not([type])')) {
      const current = vi.spyOn(document, 'currentScript', 'get').mockReturnValue(script);
      window.eval(script.textContent ?? '');
      current.mockRestore();
    }
    clock.mockReturnValue(now + offset);
    const onHydrate = vi.fn();
    const browser = makeRouter(false, now + offset, onHydrate);
    browser.client.setQueryData(['local'], 'existing', { updatedAt: now + offset - 100 });
    await hydrate(browser.router);
    window.$_TSR?.h();
    expect(browser.client.getQueryData(['public'])).toBe('reader data');
    expect(browser.client.getQueryState(['public'])?.dataUpdatedAt).toBe(now + offset - 500);
    expect(browser.client.getQueryState(['local'])?.dataUpdatedAt).toBe(now + offset - 100);
    expect(onHydrate).toHaveBeenCalledWith(expect.objectContaining({ custom: 'preserved' }));
    browser.client.clear();
  },
);

it('requires an explicit query policy and rejects repeated setup', () => {
  const { router, client } = makeRouter(false, Date.now());
  expect(() =>
    setupTanStackQuerySsr({ router, queryClient: client, dehydrateOptions: policy }),
  ).toThrow('already installed');
  const fresh = createRouter({ routeTree: createRootRoute(), isServer: false });
  // Runtime callers must also provide a policy.
  // @ts-expect-error deliberately omitted policy
  expect(() =>
    setupTanStackQuerySsr({ router: fresh, queryClient: client, dehydrateOptions: {} }),
  ).toThrow('explicit');
  expect(() =>
    setupTanStackQuerySsr({
      router: fresh,
      queryClient: client,
      now: NaN,
      dehydrateOptions: policy,
    }),
  ).toThrow('finite');
  client.clear();
});
