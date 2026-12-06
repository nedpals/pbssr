// @vitest-environment jsdom
import { act, createElement, StrictMode, useEffect } from 'react';
import type { Root } from 'react-dom/client';
import {
  createRootRoute,
  createRoute,
  createRouter,
  createMemoryHistory,
  Outlet,
  Scripts,
} from '@tanstack/react-router';
import { createRequestHandler, defaultRenderHandler } from '@tanstack/react-router/ssr/server';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { mountTanStackRouter } from '../js/tanstack.js';
import { ViteHead, ViteScripts } from '../js/react-assets.js';

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true });
let mounted: Root | undefined;
beforeEach(() => {
  vi.spyOn(window, 'scrollTo').mockImplementation(() => {});
});
afterEach(async () => {
  await act(async () => mounted?.unmount());
  mounted = undefined;
  delete window.$_TSR;
  vi.restoreAllMocks();
  document.head.innerHTML = '';
  document.body.innerHTML = '';
});
function router(isServer = false, loader = vi.fn()) {
  const root = createRootRoute({
    shellComponent: ({ children }) =>
      createElement(
        'html',
        { lang: 'en' },
        createElement(
          'head',
          null,
          createElement(ViteHead, {
            assets: {
              stylesheets: ['/app.css'],
              modulePreloads: ['/dep.js'],
              scripts: [],
              inlineScripts: [],
            },
          }),
        ),
        createElement(
          'body',
          null,
          children,
          createElement(Scripts),
          createElement(ViteScripts, {
            assets: {
              stylesheets: [],
              modulePreloads: [],
              scripts: ['/main.js'],
              inlineScripts: [{ type: 'module', content: '/* dev preamble */' }],
            },
          }),
        ),
      ),
    component: Outlet,
  });
  const page = createRoute({
    getParentRoute: () => root,
    path: '/',
    loader,
    component: () => createElement('p', null, 'ready'),
  });
  return createRouter({
    routeTree: root.addChildren([page]),
    isServer,
    history: createMemoryHistory({ initialEntries: ['/'] }),
  });
}
it('prepares a shell before loaders and commits once under StrictMode', async () => {
  document.head.innerHTML =
    '<meta name="old" content="stale"><link rel="stylesheet" href="/app.css">';
  const oldStyle = document.querySelector('link');
  let ready = false;
  let effects = 0;
  function Wrapper({ children }: { children: React.ReactNode }) {
    useEffect(() => {
      effects++;
    }, []);
    return children;
  }
  const committed = vi.fn();
  const app = router(
    false,
    vi.fn(() => {
      expect(ready).toBe(true);
    }),
  );
  await act(async () => {
    mounted = await mountTanStackRouter({
      router: app,
      prepare: async (state) => {
        expect(state.hydrated).toBe(false);
        ready = true;
      },
      wrap: (children) => createElement(StrictMode, null, createElement(Wrapper, null, children)),
      onMounted: committed,
    });
  });
  expect(document.querySelector('p')?.textContent).toBe('ready');
  expect(document.querySelector('meta[name="old"]')).toBeNull();
  expect(document.querySelector('link[rel="stylesheet"]')).toBe(oldStyle);
  expect(document.querySelector('link[rel="modulepreload"]')?.getAttribute('href')).toBe('/dep.js');
  expect(
    [...document.querySelectorAll('script[type="module"]')].map(
      (el) => el.getAttribute('src') ?? el.textContent,
    ),
  ).toEqual(['/* dev preamble */', '/main.js']);
  expect(effects).toBe(2);
  expect(committed).toHaveBeenCalledExactlyOnceWith({ hydrated: false });
});
it('hydrates a native server document without replacing its content or reloading', async () => {
  const response = await createRequestHandler({
    request: new Request('http://localhost/'),
    createRouter: () => router(true),
  })(defaultRenderHandler);
  const html = await response.text();
  const parsed = new DOMParser().parseFromString(html, 'text/html');
  document.documentElement.innerHTML = parsed.documentElement.innerHTML;
  document.documentElement.lang = parsed.documentElement.lang;
  const consoleError = vi.spyOn(console, 'error');
  for (const script of document.querySelectorAll('script:not([type])')) {
    const current = vi.spyOn(document, 'currentScript', 'get').mockReturnValue(script);
    window.eval(script.textContent ?? '');
    current.mockRestore();
  }
  const original = document.querySelector('p');
  const loader = vi.fn();
  const errors = vi.fn();
  const committed = vi.fn();
  await act(async () => {
    mounted = await mountTanStackRouter({
      router: router(false, loader),
      mode: 'hydrate',
      onMounted: committed,
      reactOptions: { onRecoverableError: errors },
    });
  });
  expect(document.querySelector('p')).toBe(original);
  expect(consoleError).not.toHaveBeenCalled();
  expect(errors).not.toHaveBeenCalled();
  expect(loader).not.toHaveBeenCalled();
  expect(committed).toHaveBeenCalledExactlyOnceWith({ hydrated: true });
});
it('leaves the document intact when preparation fails or hydration state is missing', async () => {
  document.head.innerHTML = '<meta name="untouched">';
  await expect(mountTanStackRouter({ router: router(), mode: 'hydrate' })).rejects.toThrow(
    'requires server router state',
  );
  await expect(
    mountTanStackRouter({
      router: router(),
      prepare: () => {
        throw new Error('restore failed');
      },
    }),
  ).rejects.toThrow('restore failed');
  expect(document.querySelector('meta[name="untouched"]')).not.toBeNull();
});
