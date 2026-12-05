import { createElement, Fragment, useEffect, useRef, type ReactNode } from 'react';
import { createRoot, hydrateRoot, type Root, type RootOptions } from 'react-dom/client';
import { mountDocument, type MountDocumentOptions } from './client.js';

export interface MountReactOptions<T> extends Omit<MountDocumentOptions<T, Root>, 'hydrate' | 'render'> {
  reactOptions?: RootOptions;
  /** Runs once after the root commits, including under React StrictMode. */
  onMounted?: (state: { hydrated: boolean }) => void;
}

function Commit({ children, onMounted }: { children: ReactNode; onMounted: () => void }) {
  const notified = useRef(false);
  useEffect(() => {
    if (!notified.current) { notified.current = true; onMounted(); }
  }, [onMounted]);
  return createElement(Fragment, null, children);
}

/** Hydrate SSR markup or render a fresh app after application preparation completes. */
export function mountReact<T>(app: ReactNode, options: MountReactOptions<T>): Promise<Root> {
  const tree = (hydrated: boolean) => createElement(Commit, {
    onMounted: () => options.onMounted?.({ hydrated }),
    children: app,
  });
  return mountDocument({
    ...options,
    hydrate: (root) => hydrateRoot(root, tree(true), options.reactOptions),
    render: (element) => {
      const root = createRoot(element, options.reactOptions);
      root.render(tree(false));
      return root;
    },
  });
}
