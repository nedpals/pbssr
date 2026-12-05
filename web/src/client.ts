export interface MountDocumentOptions<T, Result> {
  rootId?: string;
  bootstrapId?: string;
  document?: Document;
  /** Return undefined when the bootstrap cannot be used for hydration. */
  parse: (raw: string) => T | undefined;
  /** Restore application state and await loaders before mounting. Undefined means client rendering. */
  prepare?: (bootstrap: T | undefined) => void | Promise<void>;
  /** Marked server head tags are removed immediately before mounting. False disables removal. */
  headSelector?: string | false;
  hydrate: (root: HTMLElement, bootstrap: T) => Result | Promise<Result>;
  render: (root: HTMLElement) => Result | Promise<Result>;
}

/** Choose hydration only when both server markup and valid bootstrap state exist. */
export async function mountDocument<T, Result>(options: MountDocumentOptions<T, Result>): Promise<Result> {
  const document = options.document ?? globalThis.document;
  const root = document.getElementById(options.rootId ?? 'root');
  if (!root) throw new Error('pbssr: document root was not found');
  const raw = document.getElementById(options.bootstrapId ?? '__PB_SSR_DATA__')?.textContent;
  let bootstrap: T | undefined;
  if (root.hasChildNodes() && raw) {
    try { bootstrap = options.parse(raw); } catch { /* Invalid bootstrap falls back to a client render. */ }
  }
  await options.prepare?.(bootstrap);
  if (options.headSelector !== false) {
    document.head.querySelectorAll(options.headSelector ?? '[data-pbssr-head]').forEach((element) => element.remove());
  }
  return bootstrap === undefined ? options.render(root) : options.hydrate(root, bootstrap);
}
