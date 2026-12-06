import { cloneElement, createElement, Fragment, isValidElement, StrictMode, useEffect, useRef, type ReactNode } from 'react';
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
export function mountReact<T = unknown>(app: ReactNode, options: MountReactOptions<T> = {}): Promise<Root> {
  const tree = (hydrated: boolean) => {
    if (!options.onMounted) return app;
    const onMounted = () => options.onMounted?.({ hydrated });
    // Keep StrictMode at the root: moving it below our effect observer changes
    // React's initial effect replay semantics. Single-child wrappers preserve useId.
    if (isValidElement<{ children?: ReactNode }>(app) && app.type === StrictMode) {
      return cloneElement(app, undefined, createElement(Commit, { onMounted, children: app.props.children }));
    }
    return createElement(Commit, { onMounted, children: app });
  };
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
