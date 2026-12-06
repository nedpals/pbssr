export interface MountDocumentOptions<T, Result> {
  rootId?: string;
  bootstrapId?: string;
  document?: Document;
  /** Return undefined when the bootstrap cannot be used for hydration. */
  parse?: (raw: string) => T | undefined;
  /** Called when SSR bootstrap data is invalid or rejected before falling back or throwing. */
  onBootstrapError?: (error: unknown, raw: string) => void;
  /** Auto uses markup alone for stateless apps, or validated state when parse is supplied. */
  mode?: 'auto' | 'hydrate' | 'render';
  /** Restore application state and await loaders before mounting. Undefined means no accepted PBSSR bootstrap. */
  prepare?: (bootstrap: T | undefined) => void | Promise<void>;
  /** Marked server head tags are removed immediately before mounting. False disables removal. */
  headSelector?: string | false;
  hydrate: (root: HTMLElement, bootstrap: T | undefined) => Result | Promise<Result>;
  render: (root: HTMLElement) => Result | Promise<Result>;
}

function hasRenderedMarkup(root: HTMLElement): boolean {
  for (let child = root.firstChild; child !== null; child = child.nextSibling) {
    if (child.nodeType === 1) return true;
    if (child.nodeType === 3 && (child.textContent ?? '').trim().length > 0) return true;
  }
  return false;
}

/** Use native hydration for server markup, with optional application state validation. */
export async function mountDocument<T, Result>(options: MountDocumentOptions<T, Result>): Promise<Result> {
  const document = options.document ?? globalThis.document;
  const root = document.getElementById(options.rootId ?? 'root');
  if (!root) throw new Error('pbssr: document root was not found');
  const raw = document.getElementById(options.bootstrapId ?? '__PB_SSR_DATA__')?.textContent;
  let bootstrap: T | undefined;
  let accepted = false;
  let bootstrapError: unknown;
  const hasMarkup = hasRenderedMarkup(root);
  const mode = options.mode ?? 'auto';
  if (mode !== 'render' && hasMarkup && raw) {
    try {
      bootstrap = options.parse ? options.parse(raw) : JSON.parse(raw) as T;
      accepted = bootstrap !== undefined;
      if (!accepted) {
        bootstrapError = new Error('pbssr: bootstrap parser returned undefined');
      }
    } catch (error) {
      bootstrapError = error;
    }
  }
  if (mode === 'hydrate' && (!hasMarkup || (options.parse && !accepted) || (raw && !accepted))) {
    if (hasMarkup && raw && !accepted) {
      options.onBootstrapError?.(bootstrapError, raw);
    }
    throw new Error('pbssr: explicit hydration requires server markup and usable bootstrap when requested');
  }
  const hydrating = mode !== 'render' && hasMarkup && (options.parse ? accepted : !raw || accepted);
  if (mode === 'auto' && hasMarkup && raw && !accepted) {
    if (options.onBootstrapError) {
      options.onBootstrapError(bootstrapError, raw);
    } else {
      console.warn('pbssr: invalid or rejected SSR bootstrap data; falling back to client render', bootstrapError);
    }
  }
  await options.prepare?.(bootstrap);
  if (options.headSelector !== false) {
    document.head.querySelectorAll(options.headSelector ?? '[data-pbssr-head]').forEach((element) => element.remove());
  }
  return hydrating ? options.hydrate(root, bootstrap) : options.render(root);
}
