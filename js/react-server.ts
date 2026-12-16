import ReactDOMServer, {
  type RenderToReadableStreamOptions,
  type ServerOptions,
} from 'react-dom/server';
import type { ReactNode } from 'react';
import {
  createRequestHandler,
  extractHoistedHeadTags,
  type DocumentPage,
  type RequestHandler,
  type StreamDocumentPage,
} from './server.js';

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

export interface RenderReactStreamOptions extends RenderToReadableStreamOptions {
  status?: number;
  headers?: HeadersInit;
  allReady?: boolean;
}

/** Render React's own head elements and body for the document handler. */
export function renderReactPage<State = unknown>(app: ReactNode, options?: ServerOptions): DocumentPage<State> {
  const { headHtml, bodyHtml } = extractHoistedHeadTags(ReactDOMServer.renderToString(app, options));
  return { html: bodyHtml, headHtml };
}

/** Render a React tree to a StreamDocumentPage for streaming into a document template. */
export async function renderReactPageStream<State = unknown>(
  app: ReactNode,
  options: RenderReactStreamOptions = {},
): Promise<StreamDocumentPage<State>> {
  const { status, headers, allReady, ...reactOptions } = options;
  const stream = await ReactDOMServer.renderToReadableStream(app, reactOptions);
  if (allReady) {
    await stream.allReady;
  }
  return { stream, status, headers };
}

export interface DefineReactServerOptions<Context = unknown, Data = unknown, Bootstrap = unknown> {
  /** Optional request loader. Returning a Response short-circuits rendering (e.g. redirect, 404, 503). */
  load?: (request: Request, context: Context) => Data | Response | Promise<Data | Response>;
  /** Render the React tree from loaded data (or undefined when load is omitted). */
  render: (data: Data, request: Request, context: Context) => ReactNode;
  /**
   * Explicit opt-in projection for browser-visible bootstrap JSON.
   * Safe default: when omitted, NO data/context is serialized into HTML.
   */
  bootstrap?: (data: Data, request: Request, context: Context) => Bootstrap | undefined;
  /** Optional response metadata (status, headers, headHtml, nonce, etc.). */
  response?: (data: Data, request: Request, context: Context) => {
    status?: number;
    headers?: HeadersInit;
    headHtml?: string;
    nonce?: string;
  };
  /** When true, streams via renderReactPageStream; otherwise buffered renderReactPage. */
  stream?: boolean;
  /** Optional root element ID for document rendering (forwarded to `createRequestHandler`). */
  rootId?: string;
  /** Optional bootstrap script element ID (forwarded to `createRequestHandler`). */
  bootstrapId?: string;
  /** Optional React server render options. */
  reactOptions?: ServerOptions | RenderReactStreamOptions;
}

function mergeHeadHtml(rendered: string | undefined, supplied: string | undefined): string | undefined {
  if (!supplied) return rendered;
  if (!rendered) return supplied;
  return `${rendered}\n${supplied}`;
}

/**
 * Define a React SSR request handler: load data, render the React tree, and opt
 * into browser bootstrap JSON explicitly. Returns a framework-compatible
 * `(request, context) => Response` handler backed by `createRequestHandler`.
 */
export function defineReactServer<Context = unknown, Data = unknown, Bootstrap = unknown>(
  options: DefineReactServerOptions<Context, Data, Bootstrap>,
): RequestHandler<Context> {
  const docOptions =
    options.rootId !== undefined || options.bootstrapId !== undefined
      ? {
          ...(options.rootId !== undefined ? { rootId: options.rootId } : {}),
          ...(options.bootstrapId !== undefined ? { bootstrapId: options.bootstrapId } : {}),
        }
      : undefined;
  return createRequestHandler<Context>(async (request, context) => {
    const loaded = options.load ? await options.load(request, context) : undefined;
    if (loaded instanceof Response) return loaded;
    const data = loaded as Data;

    const tree = options.render(data, request, context);
    const meta = options.response?.(data, request, context) ?? {};

    const page = options.stream
      ? await renderReactPageStream(tree, options.reactOptions as RenderReactStreamOptions | undefined)
      : renderReactPage(tree, options.reactOptions as ServerOptions | undefined);

    const headHtml = mergeHeadHtml(page.headHtml, meta.headHtml);
    const status = meta.status ?? page.status;
    const headers = meta.headers ?? page.headers;
    const bootstrap = options.bootstrap
      ? options.bootstrap(data, request, context)
      : undefined;

    return {
      ...page,
      ...(headHtml !== undefined ? { headHtml } : {}),
      ...(bootstrap !== undefined ? { bootstrap } : {}),
      ...(status !== undefined ? { status } : {}),
      ...(headers !== undefined ? { headers } : {}),
      ...(meta.nonce !== undefined ? { nonce: meta.nonce } : {}),
    };
  }, docOptions);
}

/** Render a React tree to a streaming HTML Response using React's Web Streams server renderer. */
export async function renderReactStream(
  app: ReactNode,
  options: RenderReactStreamOptions = {},
): Promise<Response> {
  const { status, headers: initHeaders, allReady, ...reactOptions } = options;
  const stream = await ReactDOMServer.renderToReadableStream(app, reactOptions);
  if (allReady) {
    await stream.allReady;
  }
  const headers = new Headers(initHeaders);
  if (!headers.has('content-type')) {
    headers.set('content-type', 'text/html; charset=utf-8');
  }
  return new Response(stream, { status: status ?? 200, headers });
}
