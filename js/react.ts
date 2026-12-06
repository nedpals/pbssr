import type { ReactNode } from 'react';
import { createRoot, hydrateRoot, type Root, type RootOptions } from 'react-dom/client';
import { mountDocument, type MountDocumentOptions } from './client.js';
import { observeCommit } from './react-commit.js';

export interface MountReactOptions<T> extends Omit<MountDocumentOptions<T, Root>, 'hydrate' | 'render'> {
  reactOptions?: RootOptions;
  /** Runs once after the root commits, including under React StrictMode. */
  onMounted?: (state: { hydrated: boolean }) => void;
}

export type ReactAppInput<T = unknown> = ReactNode | ((bootstrap: T | undefined) => ReactNode);

/** Hydrate SSR markup or render a fresh app after application preparation completes. */
export function mountReact<T = unknown>(app: ReactAppInput<T>, options: MountReactOptions<T> = {}): Promise<Root> {
  const resolveTree = (hydrated: boolean, bootstrap: T | undefined): ReactNode => {
    const node = typeof app === 'function' ? app(bootstrap) : app;
    return observeCommit(node, options.onMounted ? () => options.onMounted?.({ hydrated }) : undefined);
  };
  return mountDocument({
    ...options,
    hydrate: (root, bootstrap) => hydrateRoot(root, resolveTree(true, bootstrap), options.reactOptions),
    render: (element) => {
      const root = createRoot(element, options.reactOptions);
      root.render(resolveTree(false, undefined));
      return root;
    },
  });
}
