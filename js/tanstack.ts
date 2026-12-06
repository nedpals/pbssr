import { createElement, type ReactNode } from 'react';
import { createRoot, hydrateRoot, type Root, type RootOptions } from 'react-dom/client';
import { RouterProvider, type AnyRouter } from '@tanstack/react-router';
import { RouterClient } from '@tanstack/react-router/ssr/client';
import { observeCommit } from './react-commit.js';

export interface TanStackMountState {
  hydrated: boolean;
}
export interface MountTanStackRouterOptions<TRouter extends AnyRouter> {
  router: TRouter;
  mode?: 'auto' | 'hydrate' | 'render';
  /** Runs before React mounts or hydrates. Restore shell storage here. */
  prepare?: (state: TanStackMountState) => void | Promise<void>;
  wrap?: (router: ReactNode, state: TanStackMountState) => ReactNode;
  /** Runs once after commit, including StrictMode replay. */
  onMounted?: (state: TanStackMountState) => void;
  reactOptions?: RootOptions;
}

/** Let React own the full document in both SSR hydration and fresh shell renders. */
export async function mountTanStackRouter<TRouter extends AnyRouter>(
  options: MountTanStackRouterOptions<TRouter>,
): Promise<Root> {
  const doc = globalThis.document;
  const hasState = Boolean(doc.defaultView?.$_TSR);
  const hydrated = options.mode !== 'render' && hasState;
  if (options.mode === 'hydrate' && !hasState)
    throw new Error('pbssr: TanStack hydration requires server router state');
  const state = { hydrated };
  await options.prepare?.(state);
  const routerNode = hydrated
    ? createElement(RouterClient, { router: options.router })
    : createElement(RouterProvider, { router: options.router });
  const app = options.wrap ? options.wrap(routerNode, state) : routerNode;
  const tree = observeCommit(app, options.onMounted ? () => options.onMounted?.(state) : undefined);
  if (hydrated) return hydrateRoot(doc, tree, options.reactOptions);
  const root = createRoot(doc, options.reactOptions);
  root.render(tree);
  return root;
}
