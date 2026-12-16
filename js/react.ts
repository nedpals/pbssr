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

function withCommit(node: ReactNode, onMounted?: () => void): ReactNode {
  if (!onMounted) return node;
  // Keep StrictMode at the root: moving it below our effect observer changes
  // React's initial effect replay semantics. Single-child wrappers preserve useId.
  if (isValidElement<{ children?: ReactNode }>(node) && node.type === StrictMode) {
    return cloneElement(node, undefined, createElement(Commit, { onMounted, children: node.props.children }));
  }
  return createElement(Commit, { onMounted, children: node });
}

export type ReactAppInput<T = unknown> = ReactNode | ((bootstrap: T | undefined) => ReactNode);

/** Hydrate SSR markup or render a fresh app after application preparation completes. */
export function mountReact<T = unknown>(app: ReactAppInput<T>, options: MountReactOptions<T> = {}): Promise<Root> {
  const resolveTree = (hydrated: boolean, bootstrap: T | undefined): ReactNode => {
    const node = typeof app === 'function' ? app(bootstrap) : app;
    return withCommit(node, options.onMounted ? () => options.onMounted?.({ hydrated }) : undefined);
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

export interface MountReactDocumentOptions {
  document?: Document;
  /** Explicit hydration detector supplied by consumer/framework (e.g. () => Boolean(window.$_TSR)). */
  shouldHydrate: () => boolean;
  /** Tree rendered when hydrating an SSR document. */
  hydrate: () => ReactNode;
  /** Tree rendered when mounting an empty/shell document on the client. */
  render: () => ReactNode;
  /** Optional shared wrapper applied around both hydrate and render trees (e.g. StrictMode + App). */
  wrap?: (children: ReactNode) => ReactNode;
  /** Async preparation before hydrateRoot (optional). */
  beforeHydrate?: () => void | Promise<void>;
  /** Async preparation before createRoot().render() on a non-hydrated shell (e.g. startOfflineCache). */
  beforeRender?: () => void | Promise<void>;
  /** Runs once after the root commits (preserving StrictMode effect replay and useId). */
  onMounted?: (state: { hydrated: boolean }) => void;
  reactOptions?: RootOptions;
}

/**
 * Mount a complete React document, choosing hydration or a fresh client render
 * explicitly through `shouldHydrate`. Framework-owned head/body markup, assets,
 * CSP nonces, and hydration payloads are left untouched.
 */
export async function mountReactDocument(
  options: MountReactDocumentOptions,
): Promise<Root> {
  const doc = options.document ?? globalThis.document;
  const hydrated = options.shouldHydrate();
  const resolveTree = (): ReactNode => {
    const node = hydrated ? options.hydrate() : options.render();
    const wrapped = options.wrap ? options.wrap(node) : node;
    return withCommit(wrapped, options.onMounted ? () => options.onMounted?.({ hydrated }) : undefined);
  };

  if (hydrated) {
    await options.beforeHydrate?.();
    return hydrateRoot(doc, resolveTree(), options.reactOptions);
  }

  await options.beforeRender?.();
  const root = createRoot(doc, options.reactOptions);
  root.render(resolveTree());
  return root;
}
