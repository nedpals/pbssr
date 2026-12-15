import { cloneElement, createElement, Fragment, isValidElement, StrictMode, useEffect, useRef, type ReactNode } from 'react';
import { createRoot, hydrateRoot, type Root, type RootOptions } from 'react-dom/client';
import { mountDocument, type MountDocumentOptions } from './client.js';

export {
  DocumentBodyAssets,
  DocumentHeadAssets,
  type DocumentAssetsProps,
} from './react-document.js';
export type {
  TemplateAssets,
  TemplateInlineScript,
  TemplateLinkAsset,
  TemplateScriptAsset,
} from './server.js';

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

export type ReactAppInput<T = unknown> = ReactNode | ((bootstrap: T | undefined) => ReactNode);

/** Hydrate SSR markup or render a fresh app after application preparation completes. */
export function mountReact<T = unknown>(app: ReactAppInput<T>, options: MountReactOptions<T> = {}): Promise<Root> {
  const resolveTree = (hydrated: boolean, bootstrap: T | undefined): ReactNode => {
    const node = typeof app === 'function' ? app(bootstrap) : app;
    if (!options.onMounted) return node;
    const onMounted = () => options.onMounted?.({ hydrated });
    // Keep StrictMode at the root: moving it below our effect observer changes
    // React's initial effect replay semantics. Single-child wrappers preserve useId.
    if (isValidElement<{ children?: ReactNode }>(node) && node.type === StrictMode) {
      return cloneElement(node, undefined, createElement(Commit, { onMounted, children: node.props.children }));
    }
    return createElement(Commit, { onMounted, children: node });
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
